package discovery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/model"
)

// Errors of a ModelCacheStore.
var (
	// ErrNotFound: there is no record of this login.
	ErrNotFound = errors.New("discovery: no record")
	// ErrCorrupt: there is a record and it cannot be trusted.
	ErrCorrupt = errors.New("discovery: record is corrupt")
	// ErrConflict: the record changed since it was read.
	ErrConflict = errors.New("discovery: the record changed")
	// ErrInvalidRecord: the record may not be stored.
	ErrInvalidRecord = errors.New("discovery: invalid record")
)

// Login identifies one stored login. Another sign-in under the same account ID is another login.
type Login struct {
	// CLI is the adapter's name and Domain the account's Provider.
	CLI        string `json:"cli"`
	Domain     string `json:"domain"`
	AccountID  string `json:"account_id"`
	Generation string `json:"generation"`
}

// LoginOf returns the login a stored account holds now, or false when its profile is not known.
func LoginOf(a account.Account) (Login, bool) {
	p, ok := profileset.Lookup(a.Profile)
	if !ok || p.CredentialProvider != a.Provider || a.Generation == "" {
		return Login{}, false
	}
	return Login{CLI: p.CLI, Domain: a.Provider, AccountID: a.ID, Generation: a.Generation}, true
}

func (l Login) valid() bool {
	return l.CLI != "" && l.Domain != "" && account.ValidID(l.AccountID) && l.Generation != ""
}

// HistoryState says whether a login ever had a complete live list. The zero value means that nobody
// knows, and is not the same as NeverDiscovered.
type HistoryState string

// Values of HistoryState.
const (
	HistoryUnknown  HistoryState = ""
	NeverDiscovered HistoryState = "never_discovered"
	Discovered      HistoryState = "discovered"
)

// History outlives the lists themselves, so that a static list never brings back a model that the
// account was seen without.
type History struct {
	State HistoryState `json:"state,omitempty"`
	// SnapshotID is the list Models comes from.
	SnapshotID string `json:"snapshot_id,omitempty"`
	// Models are the IDs of the latest complete live list, for Discovered. Empty means the account
	// had none.
	Models []string `json:"models,omitempty"`
}

// Snapshot is a complete live list.
type Snapshot struct {
	// ID is new for every list that is stored.
	ID     string        `json:"id"`
	LiveAt time.Time     `json:"live_at"`
	Models []model.Entry `json:"models"`
}

// Observation is a list that proves nothing. It is only for people who diagnose a login.
type Observation struct {
	At time.Time `json:"at"`
	model.Listing
}

// VersionState is what one CLI version reported for a login.
type VersionState struct {
	// Snapshot is the last complete live list. Only another one replaces it.
	Snapshot *Snapshot    `json:"snapshot,omitempty"`
	Weak     *Observation `json:"weak,omitempty"`
	// LastAttempt is when the latest probe that ended started, and LastError why it failed.
	LastAttempt time.Time           `json:"last_attempt,omitzero"`
	LastError   cli.ModelProbeClass `json:"last_error,omitempty"`
	// MovedAliases were seen to run another model than Snapshot says. QueuedAt asks for a refresh.
	MovedAliases []string  `json:"moved_aliases,omitempty"`
	QueuedAt     time.Time `json:"queued_at,omitzero"`
}

// Record is everything kept about the models of one login. It never holds login contents or CLI
// output.
type Record struct {
	Login Login `json:"login"`
	// Revision changes with every write. It is empty for a record that was never stored.
	Revision string  `json:"revision"`
	History  History `json:"history"`
	// Versions is keyed by the exact CLI version: a list never carries over to another one.
	Versions map[string]VersionState `json:"versions,omitempty"`
}

// Clone returns a deep copy.
func (r Record) Clone() Record {
	r.History.Models = slices.Clone(r.History.Models)
	r.Versions = maps.Clone(r.Versions)
	for v, st := range r.Versions {
		if st.Snapshot != nil {
			s := *st.Snapshot
			s.Models = model.Listing{Models: s.Models}.Clone().Models
			st.Snapshot = &s
		}
		if st.Weak != nil {
			w := *st.Weak
			w.Listing = w.Listing.Clone()
			st.Weak = &w
		}
		st.MovedAliases = slices.Clone(st.MovedAliases)
		r.Versions[v] = st
	}
	return r
}

// Validate checks a record that is about to be stored or was read back.
func (r Record) Validate() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrInvalidRecord, what) }
	if !r.Login.valid() {
		return bad("incomplete login")
	}
	switch r.History.State {
	case HistoryUnknown, NeverDiscovered:
		if len(r.History.Models) > 0 {
			return bad("models without a live list")
		}
	case Discovered:
		if r.History.SnapshotID == "" || len(r.History.Models) > model.MaxModels || slices.ContainsFunc(r.History.Models, func(id string) bool { return !model.ValidID(id) }) {
			return bad("history")
		}
	default:
		return bad("unknown history state")
	}
	for v, st := range r.Versions {
		if v == "" {
			return bad("no version")
		}
		if s := st.Snapshot; s != nil {
			if s.ID == "" || s.LiveAt.IsZero() || r.History.State != Discovered || (model.Listing{Source: model.SourceLive, Models: s.Models}).Validate() != nil {
				return bad("snapshot")
			}
		}
		if w := st.Weak; w != nil && (w.Source == model.SourceLive || w.Validate() != nil) {
			return bad("observation")
		}
	}
	return nil
}

// ModelCacheStore keeps one Record per login. Methods must be atomic per login and safe for
// concurrent use, also by several processes if the store is shared. discovery/storetest holds the
// scenarios every implementation must pass; NextRecord holds the rules of Put.
type ModelCacheStore interface {
	// Persistent reports whether records survive a restart.
	Persistent() bool
	// Get returns the record of exactly this login; ErrNotFound or ErrCorrupt.
	Get(ctx context.Context, login Login) (Record, error)
	// Put replaces the whole record if the stored revision is still rec.Revision ("" for none), else
	// ErrConflict, and returns the new revision.
	Put(ctx context.Context, rec Record) (revision string, err error)
	// Invalidate deletes the records of an account, except the one of generation keep ("" for none).
	Invalidate(ctx context.Context, accountID, keep string) error
}

// NextRecord decides a Put: cur and curErr are what Get finds under the same lock. It returns the
// record to store, with its new revision.
func NextRecord(cur Record, curErr error, next Record) (Record, error) {
	if err := next.Validate(); err != nil {
		return Record{}, err
	}
	switch {
	case errors.Is(curErr, ErrNotFound):
		if next.Revision != "" {
			return Record{}, ErrConflict
		}
	case errors.Is(curErr, ErrCorrupt):
		// What the record said is lost. The next one may not claim that the login never had a list.
		if next.Revision != "" {
			return Record{}, ErrConflict
		}
		if next.History.State == NeverDiscovered {
			return Record{}, curErr
		}
	case curErr != nil:
		return Record{}, curErr
	case cur.Revision != next.Revision:
		return Record{}, ErrConflict
	case next.History.State != Discovered && next.History.State != cur.History.State:
		return Record{}, fmt.Errorf("%w: history cannot be forgotten", ErrInvalidRecord)
	}
	next = next.Clone()
	next.Revision = rand.Text()
	return next, nil
}
