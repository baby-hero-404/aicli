// Package ledger holds the rules every account.Store applies to one account's record, so the
// implementations (in memory, in a directory, in a database) differ only in how they read and
// write it. Nothing here does I/O or takes a lock.
package ledger

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Lease is a lease as stored.
type Lease struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
	// Generation is the login that was lent (account.Account.Generation).
	Generation string `json:"generation"`
	// Unresolved marks a lease that was released without knowing what became of its login files.
	Unresolved bool `json:"unresolved,omitempty"`
	// Holder is where the run is; the lease ID finds it there.
	Holder sandbox.Holder `json:"holder,omitzero"`
	// Reclaimed marks a lease whose run is known to be stopped and whose login files are stored.
	Reclaimed bool `json:"reclaimed,omitempty"`
	// Recovery marks the lease of a recovery.
	Recovery bool `json:"recovery,omitempty"`
}

// Record is everything stored for one account.
type Record struct {
	Account account.Account     `json:"account"`
	Creds   account.Credentials `json:"creds"`
	Leases  []Lease             `json:"leases,omitempty"`
}

// Clone returns a deep copy.
func (r Record) Clone() Record {
	out := r
	out.Creds = r.Creds.Clone()
	out.Leases = slices.Clone(r.Leases)
	out.Account.Models = slices.Clone(r.Account.Models)
	out.Account.Groups = slices.Clone(r.Account.Groups)
	out.Account.ModelCooldowns = maps.Clone(r.Account.ModelCooldowns)
	out.Account.GroupCooldowns = maps.Clone(r.Account.GroupCooldowns)
	out.Account.Quota = cloneQuota(r.Account.Quota)
	return out
}

func cloneQuota(q *account.QuotaSnapshot) *account.QuotaSnapshot {
	if q == nil {
		return nil
	}
	out := *q
	out.Utilization = clonePtr(q.Utilization)
	out.Windows = maps.Clone(q.Windows)
	for name, w := range out.Windows {
		w.Utilization = clonePtr(w.Utilization)
		out.Windows[name] = w
	}
	return &out
}

func clonePtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Active returns the number of unexpired leases.
func (r *Record) Active(now time.Time) int {
	n := 0
	for _, l := range r.Leases {
		if live(l, now) {
			n++
		}
	}
	return n
}

func live(l Lease, now time.Time) bool { return !l.Unresolved && now.Before(l.ExpiresAt) }

// lentFiles reports whether l lent the login files the record holds now, so that whoever holds l
// may have redeemed the token in them.
func (r *Record) lentFiles(l Lease) bool {
	return len(r.Creds.Files) > 0 && l.Generation == r.Account.Generation
}

// Uncertain reports whether the login files may already be spent: they were lent and the lease
// expired, or ended, without saying what became of them. It is derived from the lease, so a
// worker that dies needs nobody to report it.
func (r *Record) Uncertain(now time.Time) bool {
	return slices.ContainsFunc(r.Leases, func(l Lease) bool { return r.lentFiles(l) && !live(l, now) })
}

// Prune drops leases that ended, except those that make the login uncertain.
func (r *Record) Prune(now time.Time) {
	r.Leases = slices.DeleteFunc(r.Leases, func(l Lease) bool { return !live(l, now) && !r.lentFiles(l) })
}

// View returns the account as callers see it.
func (r *Record) View(now time.Time) account.Account {
	a := r.Clone().Account
	a.ActiveLeases, a.Uncertain = r.Active(now), r.Uncertain(now)
	a.FileLogin = len(r.Creds.Files) > 0 && len(r.Creds.Env) == 0
	return a
}

// Visible reports whether req's subject may use the account at all; true without a subject.
func (r *Record) Visible(req account.AcquireRequest) bool {
	return req.Subject == nil || req.Subject.CanUse(r.Account)
}

// matches reports whether the account is usable for req apart from its lease slots.
func (r *Record) matches(req account.AcquireRequest, now time.Time) bool {
	a := &r.Account
	if !r.Visible(req) || a.Provider != req.Provider || (req.AccountID != "" && a.ID != req.AccountID) {
		return false
	}
	if req.Among != nil && !slices.Contains(req.Among, account.Login{AccountID: a.ID, Generation: a.Generation}) {
		return false
	}
	if req.Model != "" && len(a.Models) > 0 && !slices.Contains(a.Models, req.Model) {
		return false
	}
	return true
}

func (r *Record) healthy(req account.AcquireRequest, now time.Time) bool {
	a := &r.Account
	if a.Disabled || a.AuthInvalid || r.Uncertain(now) {
		return false
	}
	return req.Inspect || !now.Before(a.RestsUntil(req.Model, req.QuotaGroup))
}

func (r *Record) free(now time.Time) bool {
	return r.Account.MaxConcurrent == 0 || r.Active(now) < r.Account.MaxConcurrent
}

// Eligible reports whether Acquire may lease the account for req right now.
func (r *Record) Eligible(req account.AcquireRequest, now time.Time) bool {
	return r.matches(req, now) && r.healthy(req, now) && r.free(now)
}

// Rank orders candidates for req: the preferred account first; with a subject and
// RoutingTiered, the subject's tier (own private, group, global); then Priority ascending, least
// recently selected, ID.
func Rank(recs []*Record, req account.AcquireRequest) {
	sort.SliceStable(recs, func(i, j int) bool {
		a, b := &recs[i].Account, &recs[j].Account
		if req.Prefer != "" && (a.ID == req.Prefer) != (b.ID == req.Prefer) {
			return a.ID == req.Prefer
		}
		if req.Subject != nil && req.Routing == account.RoutingTiered {
			if ta, tb := req.Subject.Tier(*a), req.Subject.Tier(*b); ta != tb {
				return ta < tb
			}
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if !a.LastSelectedAt.Equal(b.LastSelectedAt) {
			return a.LastSelectedAt.Before(b.LastSelectedAt)
		}
		return a.ID < b.ID
	})
}

// Classify says why nothing could be leased for req among recs.
func Classify(recs []*Record, req account.AcquireRequest, now time.Time) *account.NoAccountError {
	var busy, cooling, uncertain bool
	var retry time.Time
	for _, r := range recs {
		if !r.matches(req, now) || r.Account.Disabled || r.Account.AuthInvalid {
			continue
		}
		if r.Uncertain(now) {
			uncertain = true
			continue
		}
		if r.healthy(req, now) {
			if !r.free(now) {
				busy = true
			}
			continue
		}
		cooling = true
		end := r.Account.RestsUntil(req.Model, req.QuotaGroup)
		if retry.IsZero() || end.Before(retry) {
			retry = end
		}
	}
	switch {
	case busy:
		return &account.NoAccountError{Busy: true}
	case cooling:
		return &account.NoAccountError{Kind: account.KindQuota, RetryAfter: retry}
	case uncertain:
		return &account.NoAccountError{Kind: account.KindUncertain}
	}
	return &account.NoAccountError{Kind: account.KindAuth}
}

// NewID returns a random ID for a lease or a login generation.
func NewID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Take leases the record: it stamps LastSelectedAt and adds a lease. Call it only when Eligible.
func (r *Record) Take(req account.AcquireRequest, now time.Time) *account.Lease {
	ttl := req.LeaseTTL
	if ttl <= 0 {
		ttl = account.DefaultLeaseTTL
	}
	r.Prune(now)
	l := Lease{ID: NewID(), ExpiresAt: now.Add(ttl), Generation: r.Account.Generation, Holder: req.Holder}
	r.Leases = append(r.Leases, l)
	if !req.Inspect {
		r.Account.LastSelectedAt = now
	}
	view := r.View(now)
	return &account.Lease{ID: l.ID, Account: view, Creds: r.Creds.Clone(), ExpiresAt: l.ExpiresAt}
}

// lease finds a lease its holder may still act on. An expired lease on the current login files is
// one: nobody else can have been given them since, and its holder is the one who knows their
// state (a machine that was suspended, a store that was unreachable for a while).
func (r *Record) lease(id string, now time.Time) (*Lease, error) {
	for i := range r.Leases {
		if l := &r.Leases[i]; l.ID == id && (live(*l, now) || (r.lentFiles(*l) && !l.Unresolved)) {
			return l, nil
		}
	}
	return nil, account.ErrLeaseLost
}

// Renew extends the lease.
func (r *Record) Renew(leaseID string, ttl time.Duration, now time.Time) (time.Time, error) {
	l, err := r.lease(leaseID, now)
	if err != nil {
		return time.Time{}, err
	}
	if ttl <= 0 {
		ttl = account.DefaultLeaseTTL
	}
	l.ExpiresAt = now.Add(ttl)
	return l.ExpiresAt, nil
}

// Save replaces the credentials under a lease.
func (r *Record) Save(leaseID string, expectedRev uint64, creds account.Credentials, now time.Time) (uint64, error) {
	if _, err := r.lease(leaseID, now); err != nil {
		return 0, err
	}
	if r.Account.Revision != expectedRev {
		return 0, fmt.Errorf("%w: have %d, expected %d", account.ErrRevisionConflict, r.Account.Revision, expectedRev)
	}
	r.Creds = creds.Clone()
	r.Account.Revision++
	return r.Account.Revision, nil
}

// Release ends the lease and applies the outcome.
func (r *Record) Release(leaseID string, expectedRev uint64, model string, out account.Outcome, now time.Time) error {
	l, err := r.lease(leaseID, now)
	if err != nil {
		return err
	}
	current := l.Generation == r.Account.Generation
	switch {
	case (out.Uncertain || out.CredentialWriteBackFailed) && r.lentFiles(*l):
		l.Unresolved, l.Reclaimed = true, out.FilesStored && !out.CredentialWriteBackFailed
	case l.Recovery && out.Success && r.lentFiles(*l) && !r.unreclaimed(leaseID):
		// The login passed its check with every earlier run accounted for.
		r.Leases = slices.DeleteFunc(r.Leases, r.lentFiles)
	default:
		r.Leases = slices.DeleteFunc(r.Leases, func(l Lease) bool { return l.ID == leaseID })
	}
	if !current {
		return nil // the login was replaced meanwhile: this outcome says nothing about the new one
	}
	if out.QuotaExceeded {
		until := out.CooldownUntil
		if until.IsZero() {
			until = now.Add(account.DefaultCooldown)
		}
		if model != "" {
			rest(&r.Account.ModelCooldowns, model, until)
			if out.QuotaGroup != "" {
				rest(&r.Account.GroupCooldowns, out.QuotaGroup, until)
			}
		} else if until.After(r.Account.CooldownUntil) {
			r.Account.CooldownUntil = until
		}
	}
	if out.Quota != nil {
		q := cloneQuota(out.Quota)
		// A report may name only some windows, or none: what is known of the others still stands.
		if old := r.Account.Quota; old != nil && len(old.Windows) > 0 {
			windows := maps.Clone(old.Windows)
			maps.Copy(windows, q.Windows)
			q.Windows = windows
		}
		r.Account.Quota = q
	}
	if out.AuthInvalidConfirmed && r.Account.Revision == expectedRev && !r.Account.AuthInvalid {
		r.Account.AuthInvalid = true
		r.Account.Revision++
	}
	return nil
}

// rest notes that name rests until the given time, unless it already rests longer.
func rest(cooldowns *map[string]time.Time, name string, until time.Time) {
	if *cooldowns == nil {
		*cooldowns = map[string]time.Time{}
	}
	if until.After((*cooldowns)[name]) {
		(*cooldowns)[name] = until
	}
}

// unreclaimed reports whether a run on the current login files, other than except's, is not
// accounted for.
func (r *Record) unreclaimed(except string) bool {
	return slices.ContainsFunc(r.Leases, func(l Lease) bool { return l.ID != except && r.lentFiles(l) && !l.Reclaimed })
}

// ClaimRecovery starts a recovery (see account.Store).
func (r *Record) ClaimRecovery(holder sandbox.Holder, ttl time.Duration, now time.Time) (*account.Recovery, error) {
	if !r.Uncertain(now) {
		return nil, fmt.Errorf("%w: %s", account.ErrNotUncertain, r.Account.ID)
	}
	if r.Active(now) > 0 {
		return nil, fmt.Errorf("%w: %s", account.ErrLeaseActive, r.Account.ID)
	}
	r.Prune(now) // what is left are the abandoned leases on the current files
	var runs []string
	for _, l := range r.Leases {
		if l.Reclaimed {
			continue
		}
		if holder == (sandbox.Holder{}) || l.Holder != holder {
			return nil, fmt.Errorf("%w: %s", account.ErrHeldElsewhere, r.Account.ID)
		}
		runs = append(runs, l.ID)
	}
	for i := range r.Leases {
		r.Leases[i].Unresolved = true // its holder must not act on it any more
	}
	if ttl <= 0 {
		ttl = account.DefaultLeaseTTL
	}
	// It counts as accounted for until SaveRecovered: no process gets the files before that.
	l := Lease{ID: NewID(), ExpiresAt: now.Add(ttl), Generation: r.Account.Generation, Holder: holder, Recovery: true, Reclaimed: true}
	r.Leases = append(r.Leases, l)
	return &account.Recovery{Runs: runs, Lease: &account.Lease{ID: l.ID, Account: r.View(now), Creds: r.Creds.Clone(), ExpiresAt: l.ExpiresAt}}, nil
}

// SaveRecovered accounts for the abandoned runs (see account.Store).
func (r *Record) SaveRecovered(leaseID string, expectedRev uint64, creds *account.Credentials, now time.Time) (uint64, error) {
	claim, err := r.lease(leaseID, now)
	if err != nil {
		return 0, err
	}
	if !claim.Recovery {
		return 0, fmt.Errorf("%w: not the lease of a recovery", account.ErrLeaseLost)
	}
	if creds != nil {
		if _, err := r.Save(leaseID, expectedRev, *creds, now); err != nil {
			return 0, err
		}
	} else if r.Account.Revision != expectedRev {
		return 0, fmt.Errorf("%w: have %d, expected %d", account.ErrRevisionConflict, r.Account.Revision, expectedRev)
	}
	for i := range r.Leases {
		// From here on the recovery itself may lend the files to its login check.
		r.Leases[i].Reclaimed = r.Leases[i].ID != leaseID
	}
	return r.Account.Revision, nil
}

// Apply writes acc's metadata into r for a Put of mode and bumps the revision. The record's
// lease bookkeeping, LastSelectedAt and (for Update) credentials, generation and quota state are
// kept; any other mode stores a new login and so starts a new generation, with nothing known of its quota.
func (r *Record) Apply(acc account.Account, creds *account.Credentials, mode account.PutMode) {
	keep := r.Account
	r.Account = acc
	r.Account.LastSelectedAt = keep.LastSelectedAt
	r.Account.Revision = keep.Revision + 1
	r.Account.ActiveLeases, r.Account.Corrupt, r.Account.Uncertain, r.Account.FileLogin = 0, false, false, false
	r.Account.Generation, r.Account.Quota = keep.Generation, keep.Quota
	if mode != account.PutUpdate {
		r.Account.Generation, r.Account.Quota = NewID(), nil
	}
	if mode == account.PutReplace {
		r.Account.AuthInvalid = false
	}
	if creds != nil {
		r.Creds = creds.Clone()
	}
}

// Put applies a Put to cur (nil when the account does not exist) and returns the record to
// store. cur is not changed.
func Put(cur *Record, acc account.Account, creds *account.Credentials, mode account.PutMode) (*Record, error) {
	var next Record
	switch mode {
	case account.PutCreate:
		if cur != nil {
			return nil, fmt.Errorf("%w: %s", account.ErrExists, acc.ID)
		}
	case account.PutReplace, account.PutUpdate:
		if cur == nil {
			return nil, fmt.Errorf("%w: %s", account.ErrNotFound, acc.ID)
		}
		next = cur.Clone()
		if mode == account.PutUpdate && acc.Revision != cur.Account.Revision {
			return nil, fmt.Errorf("%w: have %d, expected %d", account.ErrRevisionConflict, cur.Account.Revision, acc.Revision)
		}
	}
	// Storing the same files again is not a new sign-in: while they are lent, or after they were
	// lent and not accounted for, their token may be spent.
	if mode == account.PutReplace && creds != nil && slices.ContainsFunc(cur.Leases, cur.lentFiles) && maps.EqualFunc(creds.Files, cur.Creds.Files, bytes.Equal) {
		return nil, fmt.Errorf("%w: these are the login files already stored, and a run may have used them up: sign in again", account.ErrInvalidAccount)
	}
	hasFiles := creds != nil && len(creds.Files) > 0
	if mode == account.PutUpdate {
		hasFiles = len(next.Creds.Files) > 0
	}
	acc, err := account.ValidateForPut(acc, creds, mode, hasFiles)
	if err != nil {
		return nil, err
	}
	acc.Models = slices.Clone(acc.Models)
	acc.Groups = slices.Clone(acc.Groups)
	next.Apply(acc, creds, mode)
	return &next, nil
}
