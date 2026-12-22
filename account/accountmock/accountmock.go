// Package accountmock is an in-memory account.Store for tests of code that uses a Store, and
// the reference the store scenarios are written against.
package accountmock

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/internal/ledger"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Store implements account.Store in memory.
type Store struct {
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu   sync.Mutex
	recs map[string]*ledger.Record
}

var _ account.Store = (*Store)(nil)

// New returns an empty store using now (nil means time.Now).
func New(now func() time.Time) *Store { return &Store{Now: now, recs: map[string]*ledger.Record{}} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) get(id string) (*ledger.Record, error) {
	r, ok := s.recs[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", account.ErrNotFound, id)
	}
	return r, nil
}

// List implements account.Store.
func (s *Store) List(_ context.Context, f account.Filter) ([]account.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var out []account.Account
	for _, r := range s.recs {
		if (f.Provider != "" && r.Account.Provider != f.Provider) || (!f.IncludeDisabled && r.Account.Disabled) {
			continue
		}
		out = append(out, r.View(now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Get implements account.Store.
func (s *Store) Get(_ context.Context, id string) (account.Account, account.Credentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return account.Account{}, account.Credentials{}, err
	}
	return r.View(s.now()), r.Creds.Clone(), nil
}

// Put implements account.Store.
func (s *Store) Put(_ context.Context, acc account.Account, creds *account.Credentials, mode account.PutMode) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := ledger.Put(s.recs[acc.ID], acc, creds, mode)
	if err != nil {
		return 0, err
	}
	s.recs[acc.ID] = next
	return next.Account.Revision, nil
}

// Acquire implements account.Store.
func (s *Store) Acquire(_ context.Context, req account.AcquireRequest) (*account.Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if req.AccountID != "" {
		r, err := s.get(req.AccountID)
		if err != nil {
			return nil, err
		}
		if !r.Visible(req) {
			return nil, fmt.Errorf("%w: %s", account.ErrNotFound, req.AccountID)
		}
	}
	var all, ok []*ledger.Record
	for _, r := range s.recs {
		if !r.Visible(req) {
			continue
		}
		all = append(all, r)
		if r.Eligible(req, now) {
			ok = append(ok, r)
		}
	}
	if len(ok) == 0 {
		return nil, ledger.Classify(all, req, now)
	}
	ledger.Rank(ok, req)
	return ok[0].Take(req, now), nil
}

// Renew implements account.Store.
func (s *Store) Renew(_ context.Context, id, leaseID string, ttl time.Duration) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return time.Time{}, err
	}
	return r.Renew(leaseID, ttl, s.now())
}

// SaveCredentials implements account.Store.
func (s *Store) SaveCredentials(_ context.Context, id, leaseID string, rev uint64, creds account.Credentials) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return 0, err
	}
	return r.Save(leaseID, rev, creds, s.now())
}

// Release implements account.Store.
func (s *Store) Release(_ context.Context, id, leaseID string, rev uint64, model string, out account.Outcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return err
	}
	return r.Release(leaseID, rev, model, out, s.now())
}

// ClaimRecovery implements account.Store.
func (s *Store) ClaimRecovery(_ context.Context, id string, holder sandbox.Holder, ttl time.Duration) (*account.Recovery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return nil, err
	}
	return r.ClaimRecovery(holder, ttl, s.now())
}

// SaveRecovered implements account.Store.
func (s *Store) SaveRecovered(_ context.Context, id, leaseID string, rev uint64, creds *account.Credentials) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return 0, err
	}
	return r.SaveRecovered(leaseID, rev, creds, s.now())
}

// Remove implements account.Store.
func (s *Store) Remove(_ context.Context, id string, force bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return err
	}
	if !force && r.Active(s.now()) > 0 {
		return fmt.Errorf("%w: %s", account.ErrLeaseActive, id)
	}
	delete(s.recs, id)
	return nil
}
