package conversation

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/internal/storage"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
)

// Routing makes a Service serve conversations whose turns choose a provider, model and login, instead
// of being tied to one profile. Config.Store must then be a RoutingStore.
type Routing struct {
	// Dispatch plans and starts turns, and Accounts are the logins it uses. Both are required;
	// aicli.NewClient provides them.
	Dispatch Dispatcher
	Accounts account.Store
	// Workspace returns the workspace, image, network mode and timeouts of a turn, from server-side
	// state only. Everything else in the request is ignored. Required.
	Workspace func(ctx context.Context, p Principal, c Conversation) (run.Request, error)
	// StateRoot is the absolute path of the private directory for CLI sessions. It must be new or one
	// that an earlier Service used, and not be reachable from a workspace. Required.
	StateRoot string
	// MoveLogins lets a conversation go on under another login of the same provider when its own has no
	// quota left, is surely broken or was signed in again. It also needs a record that the CLI version
	// can do so (cli.Evidence.ResumeOtherLogin).
	MoveLogins bool
	// Replace names, by provider and raw ID, the model that takes over from one that is no longer
	// offered. It needs a record that the CLI version can resume with another model. One that runs only
	// when named (cli.ModelPolicy.OnlyNamed) does not take over.
	Replace map[string]map[string]string
	// Transfer lets conversations go on with another provider; nil forbids it.
	Transfer *Transfer
}

// Transfer is what may go to another provider when a conversation is switched, and when.
type Transfer struct {
	// Grant says whether a provider may see the conversation and its workspace. It is asked for every
	// request and again before anything is sent. Required.
	Grant func(ctx context.Context, p Principal, c Conversation, provider string) (bool, error)
	// Automatic are the reasons for which a conversation may switch by itself, once every login of its
	// provider has one of them: routing.KindQuotaExhausted, routing.KindAuthFailed. nil means both.
	// It only happens where the AutoSwitch setting is on.
	Automatic []routing.Kind
	// Every is after how many completed turns a summary is made (default 5). MaxTurns and MaxBytes bound
	// what is sent beside the new message (default 5 exchanges and 8000 bytes, summary and framing
	// included).
	Every, MaxTurns, MaxBytes int
	// RecentOnly sends the latest exchanges alone when no summary can be had, instead of failing.
	RecentOnly bool
	// IncludeTools adds tool names and their short results, which can quote files.
	IncludeTools bool
	// Summarize replaces the default, a call without tools to the provider that is left.
	Summarize func(ctx context.Context, r SummaryRequest) (string, error)
}

// SummaryRequest is what a summary is made of. It is already filtered.
type SummaryRequest struct {
	// Provider is the one whose conversation it is.
	Provider string
	// Previous is the summary of everything before Exchanges, if there is one.
	Previous  string
	Exchanges []Exchange
	// MaxBytes is how long the answer should be at most.
	MaxBytes int
}

// Exchange is one completed turn.
type Exchange struct {
	User, Assistant string
	// Tools is empty unless Transfer.IncludeTools is set.
	Tools []string

	last      int64 // Seq of its last event
	afterTool bool  // a tool was used since the last text
}

// Query asks for the routes of one turn.
type Query struct {
	Selection routing.Selection
	// Effort is a default, which does not bind.
	Effort model.Effort
	// Only limits the logins, unless it is empty, and Except leaves some out.
	Only, Except []account.Login
}

// Attempt is what a turn ran on.
type Attempt struct {
	Candidate     routing.Candidate
	Login         account.Login
	ReportedModel string
}

// Dispatcher plans and starts the turns of routed conversations, for whoever ctx belongs to. Its errors
// are *routing.Error.
type Dispatcher interface {
	// Plan returns the routes to a job with an event stream and a session that can be resumed.
	Plan(ctx context.Context, q Query) (routing.Plan, error)
	// Start runs one turn on the first free login of plan. request is called on the lease, right before
	// the CLI starts; Start fills in the invocation and the login. The result can be non-nil beside an
	// error. Nothing is tried again.
	Start(ctx context.Context, plan routing.Plan, request func(routing.Candidate, account.Account) (run.Request, error)) (*run.Result, Attempt, error)
	// Ask answers a prompt without tools on any login of one provider, and never on another provider.
	Ask(ctx context.Context, provider, prompt string) (string, error)
	// Providers are the ones the caller may use, in order. AutoSwitch says whether
	// the caller's settings and permissions let a conversation change its provider unasked.
	Providers(ctx context.Context) ([]string, error)
	AutoSwitch(ctx context.Context) (bool, error)
	// Evidence is what is recorded about jobs on a provider's CLI, and Adapter its adapter.
	Evidence(provider, version string) cli.Evidence
	Adapter(provider string) cli.Adapter
}

const (
	defaultEvery        = 5
	defaultMaxTurns     = 5
	defaultMaxBytes     = 8000
	maxClaimAttempts    = 5
	summaryTimeout      = 3 * time.Minute
	maxSummaryInput     = 64 << 10
	sessionFormat       = 1
	defaultSessionBytes = 256 << 20
)

// prepare checks the configuration and opens the session directory.
func (r *Routing) prepare(store Store) (*Routing, RoutingStore, error) {
	rs, ok := store.(RoutingStore)
	if !ok {
		return nil, nil, fmt.Errorf("conversation: Routing needs a Store with the routing extension (RoutingStore)")
	}
	if r.Dispatch == nil || r.Accounts == nil || r.Workspace == nil || r.StateRoot == "" {
		return nil, nil, fmt.Errorf("conversation: Routing needs Dispatch, Accounts, Workspace and StateRoot")
	}
	out := *r
	if err := storage.Open(r.StateRoot, storage.Format{Kind: "sessions", Version: sessionFormat}); err != nil {
		return nil, nil, fmt.Errorf("conversation: StateRoot: %w", err)
	}
	if t := r.Transfer; t != nil {
		c := *t
		if c.Grant == nil {
			return nil, nil, fmt.Errorf("conversation: Transfer needs Grant")
		}
		if c.Automatic == nil {
			c.Automatic = []routing.Kind{routing.KindQuotaExhausted, routing.KindAuthFailed}
		}
		for _, k := range c.Automatic {
			if k != routing.KindQuotaExhausted && k != routing.KindAuthFailed {
				return nil, nil, fmt.Errorf("conversation: a switch cannot happen by itself for %q", k)
			}
		}
		defaultInt(&c.Every, defaultEvery)
		defaultInt(&c.MaxTurns, defaultMaxTurns)
		defaultInt(&c.MaxBytes, defaultMaxBytes)
		out.Transfer = &c
	}
	return &out, rs, nil
}

// RoutedInput is a new routed conversation.
type RoutedInput struct {
	// Task is the host's key for what the conversation works on (see Conversation.Task).
	Title, Task string
	// Selection binds the conversation: its provider, and its model and effort unless a turn names
	// others. Locks are the ones that a turn may not override: FieldModel, which covers the tier, and
	// FieldEffort.
	Selection routing.Selection
	Locks     []routing.Field
}

// CreateRouted starts a new conversation on the best route there is now. No login is held or fixed until
// the first message.
func (s *Service) CreateRouted(ctx context.Context, p Principal, in RoutedInput) (Conversation, error) {
	if s.routing == nil {
		return Conversation{}, routing.Fail(routing.KindUnsupportedCapability, "routed conversations are not enabled")
	}
	if err := s.authorize(ctx, p, ActionCreate, nil); err != nil {
		return Conversation{}, err
	}
	if utf8.RuneCountInString(in.Title) > s.cfg.MaxTitleRunes || !utf8.ValidString(in.Title) {
		return Conversation{}, fmt.Errorf("%w: title is not UTF-8 or longer than %d characters", ErrInvalidArgument, s.cfg.MaxTitleRunes)
	}
	for _, f := range in.Locks {
		if f != routing.FieldModel && f != routing.FieldEffort {
			return Conversation{}, fmt.Errorf("%w: only the model and the effort can be locked", ErrInvalidArgument)
		}
	}
	plan, err := s.routing.Dispatch.Plan(ctx, Query{Selection: in.Selection})
	if err != nil {
		return Conversation{}, err
	}
	id, err := s.cfg.NewID()
	if err != nil {
		return Conversation{}, err
	}
	now := s.cfg.Now()
	c := Conversation{ID: id, Owner: p, Title: in.Title, Task: in.Task, Resumable: true, CreatedAt: now, UpdatedAt: now}
	if _, err := s.workspace(ctx, p, c); err != nil {
		return Conversation{}, err
	}
	b := bindingOf(plan.Candidates[0], in.Selection)
	b.Revision = 1
	r := RouteState{Selection: in.Selection, Locks: slices.Clone(in.Locks), Binding: b}
	if err := s.routes.CreateRouted(ctx, c, r); err != nil {
		return Conversation{}, fmt.Errorf("conversation: create: %w", err)
	}
	s.audit(ctx, p, ActionCreate, c.ID, "", "ok")
	return c, nil
}

func bindingOf(c routing.Candidate, sel routing.Selection) Binding {
	return Binding{Provider: c.Provider, Model: c.Canonical, RawModel: c.Model, Tier: c.Tier, Effort: c.Effort, RawEffort: sel.RawEffort}
}

// workspace asks the host where the conversation works, and keeps nothing else of the answer.
func (s *Service) workspace(ctx context.Context, p Principal, c Conversation) (run.Request, error) {
	in, err := s.routing.Workspace(ctx, p, c)
	if err != nil {
		var known *routing.Error
		if errors.As(err, &known) {
			return run.Request{}, err
		}
		return run.Request{}, &routing.Error{Kind: routing.KindInternal, Detail: "the workspace is not known", Err: err}
	}
	out := run.Request{
		Workspace: in.Workspace, WorkDir: in.WorkDir, Image: in.Image, NetworkMode: in.NetworkMode, Timeout: in.Timeout,
		IdleTimeout: in.IdleTimeout, ReadOnlyMounts: in.ReadOnlyMounts, TaskID: in.TaskID, Env: in.Env, ToolVersions: in.ToolVersions,
	}
	// Sessions quote everything that was said, so a workspace must not lead to them.
	for _, dir := range append([]string{in.Workspace}, mapValues(in.ReadOnlyMounts)...) {
		if err := apart(dir, s.routing.StateRoot); err != nil {
			return run.Request{}, &routing.Error{Kind: routing.KindInternal, Detail: "the workspace overlaps the private session directory", Err: err}
		}
	}
	return out, nil
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// apart fails when one directory is inside the other, symbolic links resolved.
func apart(a, b string) error {
	real := func(dir string) (string, error) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(abs)
	}
	x, err := real(a)
	if err != nil {
		return err
	}
	y, err := real(b)
	if err != nil {
		return err
	}
	for _, pair := range [][2]string{{x, y}, {y, x}} {
		if rel, err := filepath.Rel(pair[0], pair[1]); err != nil || filepath.IsLocal(rel) {
			return errors.New("one directory contains the other")
		}
	}
	return nil
}

// loadRouted is load for a routed conversation. An owner who lost the permission is told so: they know
// that the conversation exists.
func (s *Service) loadRouted(ctx context.Context, p Principal, id string, a Action) (Conversation, error) {
	if s.routing == nil {
		return Conversation{}, ErrNotFound
	}
	c, err := s.load(ctx, p, id, a)
	if errors.Is(err, ErrNotFound) && p != "" {
		if c, gerr := s.cfg.Store.GetConversation(ctx, id); gerr == nil && c.Owner == p {
			return Conversation{}, ErrForbidden
		}
	}
	if err == nil && !c.Routed() {
		return Conversation{}, ErrNotFound
	}
	return c, err
}

// RouteView is what a client may know about a conversation's route.
type RouteView struct {
	// Now is what a message that names nothing uses.
	Now TurnRoute
	// SwitchTo is the provider that the next message goes to, if a switch was asked for.
	SwitchTo string
	Locks    []routing.Field
}

// Route returns where a routed conversation is.
func (s *Service) Route(ctx context.Context, p Principal, id string) (RouteView, error) {
	if _, err := s.loadRouted(ctx, p, id, ActionRead); err != nil {
		return RouteView{}, err
	}
	r, err := s.routes.LoadRoute(ctx, id)
	if err != nil {
		return RouteView{}, fmt.Errorf("conversation: load route: %w", err)
	}
	b := r.Binding
	v := RouteView{Locks: r.Locks, Now: TurnRoute{Provider: b.Provider, Model: b.Model, RawModel: b.RawModel, Tier: b.Tier, Effort: b.Effort, RawEffort: b.RawEffort}}
	if r.Switch != nil {
		v.SwitchTo = r.Switch.Selection.Provider
	}
	return v, nil
}

// RoutedMessage is one message to a routed conversation.
type RoutedMessage struct {
	Text, ClientMessageID string
	// Choose returns what the message names for its own turn; nil means nothing. It is only called for a
	// message that is new.
	Choose func(ctx context.Context) (routing.Selection, error)
}

// SendRouted starts a turn. The checks come in this order: who may send, whether the message was sent
// before (then its turn is returned with duplicate true), what it names, whether there is a route.
// Only then does a turn exist, and what goes wrong later is reported by the turn.
func (s *Service) SendRouted(ctx context.Context, p Principal, id string, in RoutedMessage) (t Turn, duplicate bool, err error) {
	if err := s.checkMessage(in.Text, in.ClientMessageID); err != nil {
		return Turn{}, false, err
	}
	c, err := s.loadRouted(ctx, p, id, ActionSend)
	if err != nil {
		return Turn{}, false, err
	}
	switch old, err := s.routes.FindTurn(ctx, id, in.ClientMessageID); {
	case err == nil:
		return old, true, nil
	case !errors.Is(err, ErrNotFound):
		return Turn{}, false, fmt.Errorf("conversation: find turn: %w", err)
	}
	var sel routing.Selection
	if in.Choose != nil {
		if sel, err = in.Choose(ctx); err != nil {
			return Turn{}, false, err
		}
	}
	if err := s.reserve(p); err != nil {
		s.audit(ctx, p, ActionSend, id, "", "too_many_turns")
		return Turn{}, false, err
	}
	started := false
	defer func() {
		if !started {
			s.release(p)
		}
	}()
	turnID, err := s.cfg.NewID()
	if err != nil {
		return Turn{}, false, err
	}
	for try := 0; ; try++ {
		r, err := s.routes.LoadRoute(ctx, id)
		if err != nil {
			return Turn{}, false, fmt.Errorf("conversation: load route: %w", err)
		}
		if r.Pending != nil {
			// An active turn has one, or a lost turn that RecoverStale has yet to clear: then this fails with
			// ErrTurnInProgress. Without an active turn it is left from one that ended while the store
			// failed, and nobody else would clear it.
			r.abandon()
			if r, err = s.routes.SaveRoute(ctx, id, "", r); err != nil {
				if errors.Is(err, ErrRouteChanged) && try < maxClaimAttempts {
					continue
				}
				if errors.Is(err, ErrTurnInProgress) || errors.Is(err, ErrRouteChanged) {
					return Turn{}, false, err
				}
				return Turn{}, false, fmt.Errorf("conversation: clear an abandoned change: %w", err)
			}
		}
		next, err := s.decide(ctx, p, c, &r, sel)
		if err != nil {
			return Turn{}, false, err
		}
		now := s.cfg.Now()
		t, err = s.routes.ClaimRoutedTurn(ctx, Turn{
			ID: turnID, ConversationID: id, ClientMessageID: in.ClientMessageID,
			Status: TurnRunning, LeaseUntil: now.Add(s.cfg.LeaseDuration), StartedAt: now,
		}, r.Revision)
		switch {
		case errors.Is(err, ErrDuplicate):
			return t, true, nil
		case errors.Is(err, ErrRouteChanged) && try < maxClaimAttempts:
			continue // someone asked for a switch meanwhile
		case errors.Is(err, ErrTurnInProgress), errors.Is(err, ErrRouteChanged):
			s.audit(ctx, p, ActionSend, id, "", "turn_in_progress")
			return Turn{}, false, err
		case err != nil:
			return Turn{}, false, fmt.Errorf("conversation: claim turn: %w", err)
		}
		started = true
		w := s.accept(ctx, t, in.Text)
		rt := &routedTurn{s: s, p: p, c: c, turn: t, state: r, step: next, message: in.Text, w: w}
		s.wg.Add(1)
		go s.runTurn(context.WithoutCancel(ctx), p, c, t, w, rt.execute)
		s.audit(ctx, p, ActionSend, id, t.ID, "started")
		return t, false, nil
	}
}

// SwitchProvider asks that the conversation go on with another provider. Nothing is sent until the next
// message; until then another request replaces this one. sel must name the provider.
func (s *Service) SwitchProvider(ctx context.Context, p Principal, id string, sel routing.Selection) (RouteView, error) {
	c, err := s.loadRouted(ctx, p, id, ActionSwitch)
	if err != nil {
		return RouteView{}, err
	}
	if sel.Provider == "" {
		sel.Provider = sel.RawProvider
	}
	if sel.Provider == "" {
		return RouteView{}, routing.Fail(routing.KindInvalidRequest, "a switch must name the provider")
	}
	if c.Running() {
		return RouteView{}, ErrTurnInProgress
	}
	r, err := s.routes.LoadRoute(ctx, id)
	if err != nil {
		return RouteView{}, fmt.Errorf("conversation: load route: %w", err)
	}
	if sel.Provider == r.Binding.Provider {
		return RouteView{}, routing.Fail(routing.KindSelectionConflict, "the conversation is already with this provider")
	}
	if err := s.granted(ctx, p, c, sel.Provider); err != nil {
		return RouteView{}, err
	}
	if _, err := s.routing.Dispatch.Plan(ctx, Query{Selection: destination(sel)}); err != nil {
		return RouteView{}, err
	}
	r.abandon() // else the next message would drop the request along with it
	r.Switch = &Switch{Selection: sel}
	if _, err := s.routes.SaveRoute(ctx, id, "", r); err != nil {
		return RouteView{}, fmt.Errorf("conversation: request switch: %w", err)
	}
	s.audit(ctx, p, ActionSwitch, id, "", "requested")
	return s.Route(ctx, p, id)
}

// destination keeps a switch at the provider it names.
func destination(sel routing.Selection) routing.Selection {
	no := false
	sel.ProviderFallback = &no
	return sel
}

func (s *Service) granted(ctx context.Context, p Principal, c Conversation, provider string) error {
	refused := routing.Fail(routing.KindForbidden, "this conversation may not go to that provider")
	if s.routing.Transfer == nil {
		return refused
	}
	ok, err := s.routing.Transfer.Grant(ctx, p, c, provider)
	if err != nil {
		return &routing.Error{Kind: routing.KindForbidden, Detail: refused.Detail, Err: err}
	}
	if !ok {
		return refused
	}
	return nil
}
