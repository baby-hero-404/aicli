// Package ledger holds the rules every account.Store applies to one account's record, so the
// implementations (in memory, in a directory, in a database) differ only in how they read and
// write it. Nothing here does I/O or takes a lock.
package ledger

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/baby-hero-404/aicli/account"
)

// Lease is a lease as stored.
type Lease struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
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
	if r.Account.ModelCooldowns != nil {
		out.Account.ModelCooldowns = make(map[string]time.Time, len(r.Account.ModelCooldowns))
		for k, v := range r.Account.ModelCooldowns {
			out.Account.ModelCooldowns[k] = v
		}
	}
	return out
}

// Active returns the number of unexpired leases.
func (r *Record) Active(now time.Time) int {
	n := 0
	for _, l := range r.Leases {
		if now.Before(l.ExpiresAt) {
			n++
		}
	}
	return n
}

// Prune drops expired leases.
func (r *Record) Prune(now time.Time) {
	r.Leases = slices.DeleteFunc(r.Leases, func(l Lease) bool { return !now.Before(l.ExpiresAt) })
}

// View returns the account as callers see it.
func (r *Record) View(now time.Time) account.Account {
	a := r.Clone().Account
	a.ActiveLeases = r.Active(now)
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
	if req.Model != "" && len(a.Models) > 0 && !slices.Contains(a.Models, req.Model) {
		return false
	}
	return true
}

func (r *Record) healthy(req account.AcquireRequest, now time.Time) bool {
	a := &r.Account
	if a.Disabled || a.AuthInvalid {
		return false
	}
	return !now.Before(a.CooldownUntil) && (req.Model == "" || !now.Before(a.ModelCooldowns[req.Model]))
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
	var busy, cooling bool
	var retry time.Time
	for _, r := range recs {
		if !r.matches(req, now) || r.Account.Disabled || r.Account.AuthInvalid {
			continue
		}
		if r.healthy(req, now) {
			if !r.free(now) {
				busy = true
			}
			continue
		}
		cooling = true
		end := r.Account.CooldownUntil
		if req.Model != "" && r.Account.ModelCooldowns[req.Model].After(end) {
			end = r.Account.ModelCooldowns[req.Model]
		}
		if retry.IsZero() || end.Before(retry) {
			retry = end
		}
	}
	switch {
	case busy:
		return &account.NoAccountError{Busy: true}
	case cooling:
		return &account.NoAccountError{Kind: account.KindQuota, RetryAfter: retry}
	}
	return &account.NoAccountError{Kind: account.KindAuth}
}

// NewID returns a random lease ID.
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
	l := Lease{ID: NewID(), ExpiresAt: now.Add(ttl)}
	r.Leases = append(r.Leases, l)
	r.Account.LastSelectedAt = now
	view := r.View(now)
	return &account.Lease{ID: l.ID, Account: view, Creds: r.Creds.Clone(), ExpiresAt: l.ExpiresAt}
}

func (r *Record) lease(id string, now time.Time) (*Lease, error) {
	for i := range r.Leases {
		if r.Leases[i].ID == id && now.Before(r.Leases[i].ExpiresAt) {
			return &r.Leases[i], nil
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
	if _, err := r.lease(leaseID, now); err != nil {
		return err
	}
	r.Leases = slices.DeleteFunc(r.Leases, func(l Lease) bool { return l.ID == leaseID })
	if out.QuotaExceeded {
		until := out.CooldownUntil
		if until.IsZero() {
			until = now.Add(account.DefaultCooldown)
		}
		if model != "" {
			if r.Account.ModelCooldowns == nil {
				r.Account.ModelCooldowns = map[string]time.Time{}
			}
			if until.After(r.Account.ModelCooldowns[model]) {
				r.Account.ModelCooldowns[model] = until
			}
		} else if until.After(r.Account.CooldownUntil) {
			r.Account.CooldownUntil = until
		}
	}
	switch {
	case out.CredentialWriteBackFailed:
		r.Account.AuthInvalid = true
		r.Account.Revision++
	case out.AuthInvalidConfirmed && r.Account.Revision == expectedRev && !r.Account.AuthInvalid:
		r.Account.AuthInvalid = true
		r.Account.Revision++
	}
	return nil
}

// Apply writes acc's metadata into r for a Put of mode and bumps the revision. The record's
// lease bookkeeping, LastSelectedAt and (for Update) credentials are kept.
func (r *Record) Apply(acc account.Account, creds *account.Credentials, mode account.PutMode) {
	keep := r.Account
	r.Account = acc
	r.Account.LastSelectedAt = keep.LastSelectedAt
	r.Account.Revision = keep.Revision + 1
	r.Account.ActiveLeases, r.Account.Corrupt = 0, false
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
