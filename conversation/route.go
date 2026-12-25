package conversation

import (
	"context"
	"slices"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
)

// TurnRoute says how a turn was served. It names no account.
type TurnRoute struct {
	Provider string `json:"provider"`
	// Model is the canonical ID (empty for a model that nobody reviewed) and RawModel the CLI's.
	Model     string       `json:"model,omitempty"`
	RawModel  string       `json:"rawModel"`
	Tier      model.Tier   `json:"tier,omitempty"`
	Effort    model.Effort `json:"effort,omitempty"`
	RawEffort string       `json:"rawEffort,omitempty"`
	// ReportedModel is what the CLI said it ran, if it did.
	ReportedModel string `json:"reportedModel,omitempty"`
}

// MetaHistory is the event metadata, at the end of a turn that began a session in the middle of a
// conversation, that says how much of the conversation the session was told.
const MetaHistory = "history"

// Values of MetaHistory.
const (
	// HistoryComplete: every message, word for word.
	HistoryComplete = "complete"
	// HistorySummary: a summary of the older messages, and the rest word for word.
	HistorySummary = "summary"
	// HistoryPartial: some messages are missing, because they did not fit and could not be summarized.
	HistoryPartial = "partial"
)

func turnRoute(c routing.Candidate, reported string) *TurnRoute {
	return &TurnRoute{Provider: c.Provider, Model: c.Canonical, RawModel: c.Model, Tier: c.Tier, Effort: c.Effort, RawEffort: c.CLIEffort, ReportedModel: reported}
}

// Binding links a conversation to the CLI session that continues it.
type Binding struct {
	// Revision grows with every other login, provider or model.
	Revision uint64
	// Provider and the model are what turns use that name nothing else. RawEffort is set only when
	// the conversation was created with a CLI's own level.
	Provider, Model, RawModel string
	Tier                      model.Tier
	Effort                    model.Effort
	RawEffort                 string
	// Login is empty until the first turn. SessionID is the CLI's own ID, empty until the CLI
	// confirmed it. Dir names the private directory of the session.
	Login     account.Login
	SessionID string
	Dir       string
	// Answered means that a turn completed here, so a missing SessionID cannot be made up for.
	Answered bool
}

// PendingState is how far a change of the binding got.
type PendingState string

// Values of PendingState. A confirmed change is no longer pending: it is the Binding.
const (
	// PendingPrepared: files may exist, the process was not started.
	PendingPrepared PendingState = "prepared"
	// PendingLaunched: the process may have started and nothing was confirmed.
	PendingLaunched PendingState = "launched"
)

// Pending is a move to another login or provider by the active turn.
type Pending struct {
	State PendingState
	Login account.Login
	Dir   string
}

// Switch is a request for another provider, or for another login of the bound one. The next message carries
// it out.
type Switch struct {
	Selection routing.Selection
	// Login asks for another login, and Selection is empty then. AccountID names the login; without it any
	// other one will do.
	Login     bool
	AccountID string
}

// LoginUse is one state of a login that the conversation ran with. It holds no secret.
type LoginUse struct {
	account.Login
	Provider string
	// Revision is the credential revision.
	Revision uint64
	// Covered means that every secret of it has a format its CLI's adapter declares, so it can be
	// found without the login.
	Covered bool
}

// RouteState is everything a routed conversation must remember besides its history. It holds native
// session IDs, so it never leaves the server.
type RouteState struct {
	// Revision changes with every save.
	Revision uint64
	// Selection is what the conversation was created with, or switched to. It binds.
	Selection routing.Selection
	// Locks are the defaults that a turn may not override: FieldModel (with the tier) and FieldEffort.
	Locks   []routing.Field
	Binding Binding
	Switch  *Switch
	Pending *Pending
	// Leaving is the Dir of the binding that a change replaced, until the turn that did it has ended:
	// if the new provider fails before it did anything, the conversation goes back to it.
	Leaving string
	// Sessions are all native session IDs so far, Logins all logins with their revisions.
	Sessions []string
	Logins   []LoginUse
	// Refused are logins of the bound provider that a move found unsafe for this conversation.
	Refused []account.Login
}

// Clone returns a deep copy.
func (r RouteState) Clone() RouteState {
	r.Selection = cloneSelection(r.Selection)
	r.Locks, r.Sessions, r.Logins, r.Refused = slices.Clone(r.Locks), slices.Clone(r.Sessions), slices.Clone(r.Logins), slices.Clone(r.Refused)
	if r.Switch != nil {
		sw := *r.Switch
		sw.Selection = cloneSelection(sw.Selection)
		r.Switch = &sw
	}
	if r.Pending != nil {
		p := *r.Pending
		r.Pending = &p
	}
	return r
}

func cloneSelection(s routing.Selection) routing.Selection {
	for _, p := range []**bool{&s.ProviderFallback, &s.ModelFallback, &s.EffortFallback, &s.TierFallback} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	return s
}

// abandon drops a change that its turn did not confirm. The binding stays what it was.
func (r *RouteState) abandon() {
	if r.Pending != nil {
		r.Switch = nil
	}
	r.Pending, r.Leaving = nil, ""
}

// used notes that the conversation ran with a login.
func (r *RouteState) used(u LoginUse) {
	// A covered revision needs no trace once a later one of the same login is there.
	r.Logins = slices.DeleteFunc(r.Logins, func(x LoginUse) bool {
		return x.Login == u.Login && (x.Covered || x.Revision == u.Revision)
	})
	r.Logins = append(r.Logins, u)
}

// Checkpoint is a summary of the completed turns up to an event.
type Checkpoint struct {
	Text string
	// CoveredSeq is the last event it covers.
	CoveredSeq int64
	// Binding is the revision of the binding it was made under.
	Binding uint64
	// Tools means that tool names and results were part of what was summarized.
	Tools bool
}

// Replaces reports whether c may take the place of old under a binding with this revision, which is what
// SaveCheckpoint has to check.
func (c Checkpoint) Replaces(old Checkpoint, binding uint64) bool {
	return c.Binding == binding && (c.CoveredSeq > old.CoveredSeq || old.Tools && !c.Tools)
}

// RoutingStore is the extension of Store that routed conversations need. storetest.RunRouting checks
// it.
type RoutingStore interface {
	Store
	// CreateRouted records a conversation and its route in one step.
	CreateRouted(ctx context.Context, c Conversation, r RouteState) error
	// LoadRoute returns ErrNotFound for an unknown conversation and one that is not routed.
	LoadRoute(ctx context.Context, conversationID string) (RouteState, error)
	// SaveRoute replaces the route in one step and returns it with its new Revision. turnID must be the
	// active turn, or "" when there is none, else it fails with ErrTurnInProgress (another turn is
	// active) or ErrTurnNotRunning (turnID is not). r.Revision must be the stored one, else
	// ErrRouteChanged.
	SaveRoute(ctx context.Context, conversationID, turnID string, r RouteState) (RouteState, error)
	// ClaimRoutedTurn is ClaimTurn that also fails with ErrRouteChanged when the route's revision is not
	// revision; a duplicate and an active turn are reported first.
	ClaimRoutedTurn(ctx context.Context, t Turn, revision uint64) (Turn, error)
	// FindTurn returns the turn of a client message ID, or ErrNotFound.
	FindTurn(ctx context.Context, conversationID, clientMessageID string) (Turn, error)
	// LoadCheckpoint returns the zero Checkpoint when there is none.
	LoadCheckpoint(ctx context.Context, conversationID string) (Checkpoint, error)
	// SaveCheckpoint fails with ErrRouteChanged unless c.Binding is the revision of the current binding
	// and c covers more than the stored one, or is free of Tools where that one is not. It does not touch the route's own revision, and an active
	// turn does not matter.
	SaveCheckpoint(ctx context.Context, conversationID string, c Checkpoint) error
}
