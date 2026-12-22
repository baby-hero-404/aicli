// Package memstore is an in-memory discovery.ModelCacheStore, for tests, demos and one-shot commands.
// It starts empty, so a host cannot combine it with a static model list.
package memstore

import (
	"context"
	"sync"

	"github.com/baby-hero-404/aicli/discovery"
)

// Store implements discovery.ModelCacheStore. The zero value is not usable; call New.
type Store struct {
	mu   sync.Mutex
	recs map[discovery.Login]discovery.Record
}

var _ discovery.ModelCacheStore = (*Store)(nil)

// New returns an empty store.
func New() *Store { return &Store{recs: map[discovery.Login]discovery.Record{}} }

// Persistent implements discovery.ModelCacheStore.
func (*Store) Persistent() bool { return false }

// Get implements discovery.ModelCacheStore.
func (s *Store) Get(_ context.Context, login discovery.Login) (discovery.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(login)
}

func (s *Store) get(login discovery.Login) (discovery.Record, error) {
	rec, ok := s.recs[login]
	if !ok {
		return discovery.Record{}, discovery.ErrNotFound
	}
	return rec.Clone(), nil
}

// Put implements discovery.ModelCacheStore.
func (s *Store) Put(_ context.Context, rec discovery.Record) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.get(rec.Login)
	next, err := discovery.NextRecord(cur, err, rec)
	if err != nil {
		return "", err
	}
	s.recs[rec.Login] = next
	return next.Revision, nil
}

// Invalidate implements discovery.ModelCacheStore.
func (s *Store) Invalidate(_ context.Context, accountID, keep string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for l := range s.recs {
		if l.AccountID == accountID && (keep == "" || l.Generation != keep) {
			delete(s.recs, l)
		}
	}
	return nil
}
