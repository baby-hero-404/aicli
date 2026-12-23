package conversation

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/diag"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

// Config configures a Service.
type Config struct {
	// Routing enables conversations over routes. Runner, Resolver and Profiles are then only needed for
	// conversations with a fixed profile besides.
	Routing *Routing
	// Runner executes the CLI. Required without Routing.
	Runner *run.Runner
	// Store is required, and Resolver without Routing; Authorizer defaults to DenyAll.
	Store      Store
	Authorizer Authorizer
	Resolver   Resolver
	// Profiles is the allowlist of profile names a client may pick. Each must support
	// streaming (see profile.StreamingArgs). Required without Routing.
	Profiles []string
	// Models is the allowlist of model names a client may pick, per profile. The CLI default
	// (no model) is always allowed; a profile with no entry offers only that. Effort levels
	// need no configuration: they are the ones the profile's CLI declares.
	Models map[string][]string
	// Accounts, when set, leases every turn's login from an account pool (see Accounts).
	Accounts *Accounts
	// Logger receives audit and error records. It never receives message text, CLI output or
	// credentials. Defaults to a logger that discards everything.
	Logger *slog.Logger

	// LeaseDuration is how long a running turn is owned without renewal (default 2m); it is
	// renewed four times per lease. Turns whose lease expired are recovered by RecoverStale.
	LeaseDuration time.Duration
	// CancelPoll is how often a running turn checks whether another instance asked to cancel
	// it (default 2s).
	CancelPoll time.Duration
	// EventPoll is how often a subscriber re-reads the store, which is how it sees turns that
	// run on other instances (default 1s).
	EventPoll time.Duration
	// ReauthInterval is how often an open subscription re-checks authorization (default 60s).
	ReauthInterval time.Duration

	// MaxMessageBytes (default 32 KiB), MaxTitleRunes (default 255), MaxActiveTurns per
	// principal on this instance (default 2) and MaxExportEvents (default 100000).
	MaxMessageBytes int
	MaxTitleRunes   int
	MaxActiveTurns  int
	MaxExportEvents int

	// Now and NewID are for tests. NewID must return unpredictable IDs of at least 128 bits.
	Now   func() time.Time
	NewID func() (string, error)
}

// Service runs conversations. Create one with NewService; it is safe for concurrent use.
type Service struct {
	cfg    Config
	log    *slog.Logger
	broker *broker

	routing *Routing     // nil without routed conversations
	routes  RoutingStore // Store, when routing is set

	baseCtx context.Context
	stop    context.CancelCauseFunc
	wg      sync.WaitGroup

	mu        sync.Mutex
	running   map[string]context.CancelCauseFunc // turn ID -> cancel
	perOwner  map[Principal]int
	allowlist map[string]struct{}
	// lastAccount is conversation ID -> the account its last turn used here: a preference only,
	// so losing it (restart, another instance) changes nothing but the choice of account.
	lastAccount map[string]string
	// summaries stops the summary that is being made, by conversation ID.
	summaries map[string]*summaryJob
}

var (
	errUserCancel = errors.New("conversation: cancelled by user")
	errShutdown   = errors.New("conversation: service shutting down")
	errLostClaim  = errors.New("conversation: another instance closed the turn")

	clientMessageIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// NewService validates cfg and returns a Service.
func NewService(cfg Config) (*Service, error) {
	fixed := cfg.Routing == nil || cfg.Runner != nil || cfg.Resolver != nil || len(cfg.Profiles) > 0
	switch {
	case cfg.Store == nil:
		return nil, fmt.Errorf("conversation: Store is required")
	case !fixed:
	case cfg.Runner == nil:
		return nil, fmt.Errorf("conversation: Runner is required")
	case cfg.Resolver == nil:
		return nil, fmt.Errorf("conversation: Resolver is required")
	case len(cfg.Profiles) == 0:
		return nil, fmt.Errorf("conversation: at least one profile must be allowed")
	}
	allow := make(map[string]struct{}, len(cfg.Profiles))
	for _, name := range cfg.Profiles {
		p, ok := profileset.Lookup(name)
		if !ok || len(p.StreamArgs) == 0 {
			return nil, fmt.Errorf("conversation: profile %q does not exist or cannot stream", name)
		}
		allow[name] = struct{}{}
	}
	for name, models := range cfg.Models {
		if _, ok := allow[name]; !ok {
			return nil, fmt.Errorf("conversation: Models names profile %q, which is not in Profiles", name)
		}
		for _, m := range models {
			if m == "" {
				return nil, fmt.Errorf("conversation: Models of %q has an empty name", name)
			}
		}
	}
	if a := cfg.Accounts; a != nil && (a.Pool == nil || a.Subject == nil) {
		return nil, fmt.Errorf("conversation: Accounts needs Pool and Subject")
	}
	if cfg.Authorizer == nil {
		cfg.Authorizer = DenyAll{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	defaultDur(&cfg.LeaseDuration, 2*time.Minute)
	defaultDur(&cfg.CancelPoll, 2*time.Second)
	defaultDur(&cfg.EventPoll, time.Second)
	defaultDur(&cfg.ReauthInterval, time.Minute)
	defaultInt(&cfg.MaxMessageBytes, 32<<10)
	defaultInt(&cfg.MaxTitleRunes, 255)
	defaultInt(&cfg.MaxActiveTurns, 2)
	defaultInt(&cfg.MaxExportEvents, 100000)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewID == nil {
		cfg.NewID = randomID
	}
	var (
		routes  RoutingStore
		routed  *Routing
		problem error
	)
	if cfg.Routing != nil {
		if routed, routes, problem = cfg.Routing.prepare(cfg.Store); problem != nil {
			return nil, problem
		}
	}
	ctx, stop := context.WithCancelCause(context.Background())
	return &Service{
		routing: routed, routes: routes, summaries: map[string]*summaryJob{},
		cfg: cfg, log: cfg.Logger, broker: newBroker(),
		baseCtx: ctx, stop: stop,
		running: map[string]context.CancelCauseFunc{}, perOwner: map[Principal]int{}, allowlist: allow,
		lastAccount: map[string]string{},
	}, nil
}

func defaultDur(d *time.Duration, v time.Duration) {
	if *d <= 0 {
		*d = v
	}
}

func defaultInt(n *int, v int) {
	if *n <= 0 {
		*n = v
	}
}

// randomID returns "c" followed by 128 random bits, URL-safe. The prefix guarantees a letter
// first, which sandbox.SessionDir requires of a directory name: hosts name the per-conversation
// session directory after the ID. An unusable randomness source is an error: a predictable ID is
// never an acceptable fallback.
func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("conversation: generate id: %w", err)
	}
	return "c" + base64.RawURLEncoding.EncodeToString(b), nil
}

// Close stops accepting turns' work: every running turn is interrupted and recorded as such,
// and Close waits for them to finish or for ctx to end.
func (s *Service) Close(ctx context.Context) error {
	s.stop(errShutdown)
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("conversation: close: %w", ctx.Err())
	}
}

// authorize asks the Authorizer. A denial on an existing conversation is reported as
// ErrNotFound so that its existence is not revealed.
func (s *Service) authorize(ctx context.Context, p Principal, a Action, c *Conversation) error {
	err := s.cfg.Authorizer.Authorize(ctx, p, a, c)
	if err == nil {
		return nil
	}
	convID := ""
	if c != nil {
		convID = c.ID
	}
	s.audit(ctx, p, a, convID, "", "denied")
	if c != nil {
		return ErrNotFound
	}
	return ErrForbidden
}

// load fetches a conversation and authorizes the action on it.
func (s *Service) load(ctx context.Context, p Principal, id string, a Action) (Conversation, error) {
	c, err := s.cfg.Store.GetConversation(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			s.audit(ctx, p, a, id, "", "not_found")
			return Conversation{}, ErrNotFound
		}
		return Conversation{}, fmt.Errorf("conversation: load: %w", err)
	}
	if err := s.authorize(ctx, p, a, &c); err != nil {
		return Conversation{}, err
	}
	return c, nil
}

// logger returns the host's logger with the IDs that ctx carries, such as the request's.
func (s *Service) logger(ctx context.Context) *slog.Logger { return diag.Logger(ctx, s.log) }

func (s *Service) audit(ctx context.Context, p Principal, a Action, convID, turnID, outcome string, more ...any) {
	s.logger(ctx).Info("conversation", append([]any{"action", string(a), "principal", string(p),
		"conversation_id", convID, "turn_id", turnID, "outcome", outcome}, more...)...)
}

// Create starts a new, empty conversation with the CLI's default model and effort.
func (s *Service) Create(ctx context.Context, p Principal, profileName, title string) (Conversation, error) {
	return s.CreateWith(ctx, p, CreateInput{Profile: profileName, Title: title})
}

// CreateWith starts a new, empty conversation. The model and effort must be on the allowlist
// (see Config.Models), else ErrOptionNotAllowed.
func (s *Service) CreateWith(ctx context.Context, p Principal, in CreateInput) (Conversation, error) {
	profileName, title := in.Profile, in.Title
	if err := s.authorize(ctx, p, ActionCreate, nil); err != nil {
		return Conversation{}, err
	}
	if _, ok := s.allowlist[profileName]; !ok {
		return Conversation{}, fmt.Errorf("%w: %q", ErrProfileNotAllowed, profileName)
	}
	if err := s.checkOptions(profileName, in.Model, in.Effort); err != nil {
		return Conversation{}, err
	}
	if utf8.RuneCountInString(title) > s.cfg.MaxTitleRunes {
		return Conversation{}, fmt.Errorf("%w: title is longer than %d characters", ErrInvalidArgument, s.cfg.MaxTitleRunes)
	}
	id, err := s.cfg.NewID()
	if err != nil {
		return Conversation{}, err
	}
	now := s.cfg.Now()
	c := Conversation{
		ID: id, Owner: p, Profile: profileName, Title: title, Model: in.Model, Effort: in.Effort,
		Resumable: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.cfg.Store.CreateConversation(ctx, c); err != nil {
		return Conversation{}, fmt.Errorf("conversation: create: %w", err)
	}
	s.audit(ctx, p, ActionCreate, c.ID, "", "ok")
	return c, nil
}

// Get returns a conversation the principal may read.
func (s *Service) Get(ctx context.Context, p Principal, id string) (Conversation, error) {
	return s.load(ctx, p, id, ActionRead)
}

// Turn returns a turn of a conversation the principal may read.
func (s *Service) Turn(ctx context.Context, p Principal, id, turnID string) (Turn, error) {
	if _, err := s.load(ctx, p, id, ActionRead); err != nil {
		return Turn{}, err
	}
	t, err := s.cfg.Store.GetTurn(ctx, turnID)
	if err != nil {
		return Turn{}, err
	}
	if t.ConversationID != id {
		return Turn{}, ErrNotFound // and nothing of a turn that the principal may not read
	}
	return t, nil
}

// List returns the principal's conversations, newest first, and the cursor for the next page.
func (s *Service) List(ctx context.Context, p Principal, cursor string, limit int) ([]Conversation, string, error) {
	if err := s.authorize(ctx, p, ActionList, nil); err != nil {
		return nil, "", err
	}
	if limit < 1 || limit > 100 {
		return nil, "", fmt.Errorf("%w: limit must be between 1 and 100", ErrInvalidArgument)
	}
	return s.cfg.Store.ListConversations(ctx, p, cursor, limit)
}

// Events returns a page of the conversation's history.
func (s *Service) Events(ctx context.Context, p Principal, id string, afterSeq int64, limit int) ([]Event, error) {
	if afterSeq < 0 || limit < 1 || limit > 500 {
		return nil, fmt.Errorf("%w: after must be >= 0 and limit between 1 and 500", ErrInvalidArgument)
	}
	if _, err := s.load(ctx, p, id, ActionRead); err != nil {
		return nil, err
	}
	return s.cfg.Store.ListEvents(ctx, id, afterSeq, limit)
}

// Send starts a turn with the conversation's model and effort: message is the user's text and
// clientMessageID an idempotency key. It returns as soon as the turn is recorded and the CLI run
// is underway. If clientMessageID was already used in this conversation it returns that turn
// with duplicate = true and starts nothing.
func (s *Service) Send(ctx context.Context, p Principal, id, message, clientMessageID string) (t Turn, duplicate bool, err error) {
	return s.SendWith(ctx, p, id, SendInput{Message: message, ClientMessageID: clientMessageID})
}

// SendWith is Send with an optional model and effort for this turn (allowlisted, else
// ErrOptionNotAllowed).
func (s *Service) SendWith(ctx context.Context, p Principal, id string, in SendInput) (t Turn, duplicate bool, err error) {
	message, clientMessageID := in.Message, in.ClientMessageID
	if err := s.checkMessage(message, clientMessageID); err != nil {
		return Turn{}, false, err
	}
	c, err := s.load(ctx, p, id, ActionSend)
	if err != nil {
		return Turn{}, false, err
	}
	if c.Routed() {
		return Turn{}, false, fmt.Errorf("%w: the conversation has no fixed profile", ErrProfileNotAllowed)
	}
	if !c.Resumable {
		return Turn{}, false, ErrNotResumable
	}
	if err := s.checkOptions(c.Profile, in.Model, in.Effort); err != nil {
		return Turn{}, false, err
	}
	model, effort := in.Model, in.Effort
	if model == "" {
		model = c.Model
	}
	if effort == "" {
		effort = c.Effort
	}
	if err := s.reserve(p); err != nil {
		s.audit(ctx, p, ActionSend, id, "", "too_many_turns")
		return Turn{}, false, err
	}
	released := false
	defer func() {
		if !released {
			s.release(p)
		}
	}()

	turnID, err := s.cfg.NewID()
	if err != nil {
		return Turn{}, false, err
	}
	now := s.cfg.Now()
	t, err = s.cfg.Store.ClaimTurn(ctx, Turn{
		ID: turnID, ConversationID: id, ClientMessageID: clientMessageID, Model: model, Effort: effort,
		Status: TurnRunning, LeaseUntil: now.Add(s.cfg.LeaseDuration), StartedAt: now,
	})
	switch {
	case errors.Is(err, ErrDuplicate):
		return t, true, nil
	case errors.Is(err, ErrTurnInProgress):
		s.audit(ctx, p, ActionSend, id, "", "turn_in_progress")
		return Turn{}, false, err
	case err != nil:
		return Turn{}, false, fmt.Errorf("conversation: claim turn: %w", err)
	}

	w := s.accept(ctx, t, message)
	s.wg.Add(1)
	released = true // runTurn releases the reservation
	go s.runTurn(context.WithoutCancel(ctx), p, c, t, w, func(ctx context.Context, usage *turnUsage) outcome {
		return s.execute(ctx, p, c, t, message, w, usage)
	})
	s.audit(ctx, p, ActionSend, id, t.ID, "started")
	return t, false, nil
}

func (s *Service) checkMessage(message, clientMessageID string) error {
	if !clientMessageIDPattern.MatchString(clientMessageID) {
		return fmt.Errorf("%w: clientMessageId must match %s", ErrInvalidArgument, clientMessageIDPattern)
	}
	if message == "" || !utf8.ValidString(message) {
		return fmt.Errorf("%w: message must be non-empty UTF-8", ErrInvalidArgument)
	}
	if len(message) > s.cfg.MaxMessageBytes {
		return fmt.Errorf("%w: %d bytes, limit %d", ErrMessageTooLarge, len(message), s.cfg.MaxMessageBytes)
	}
	return nil
}

// accept starts the history of a claimed turn: the user's message is part of it from the moment the turn
// exists.
func (s *Service) accept(ctx context.Context, t Turn, message string) *writer {
	w := s.newWriter(ctx, t.ConversationID, t.ID)
	said := Event{Kind: stream.KindUserMessage, Text: message}
	if id := diag.Value(ctx, "request_id"); id != "" {
		// Stored now, so that a turn that is only recovered later can still be looked up.
		said.Meta = map[string]string{"request_id": id}
	}
	w.emit(said)
	w.emit(Event{Kind: stream.KindTurnStarted})
	return w
}

func (s *Service) reserve(p Principal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.perOwner[p] >= s.cfg.MaxActiveTurns {
		return ErrTooManyTurns
	}
	s.perOwner[p]++
	return nil
}

func (s *Service) release(p Principal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.perOwner[p]--; s.perOwner[p] <= 0 {
		delete(s.perOwner, p)
	}
}

// Cancel asks for a running turn to stop. It works from any instance: the request is recorded
// in the store and the instance running the turn picks it up within CancelPoll. It is
// idempotent. ErrTurnNotRunning if the turn already finished.
func (s *Service) Cancel(ctx context.Context, p Principal, id, turnID string) error {
	if _, err := s.load(ctx, p, id, ActionCancel); err != nil {
		return err
	}
	t, err := s.cfg.Store.GetTurn(ctx, turnID)
	if err != nil || t.ConversationID != id {
		return ErrNotFound
	}
	if err := s.cfg.Store.RequestCancel(ctx, turnID); err != nil {
		return err
	}
	s.mu.Lock()
	cancel := s.running[turnID]
	s.mu.Unlock()
	if cancel != nil {
		cancel(errUserCancel)
	}
	s.audit(ctx, p, ActionCancel, id, turnID, "requested")
	return nil
}
