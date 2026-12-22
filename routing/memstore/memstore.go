// Package memstore is a routing.PolicyStore in memory: a restart forgets it.
package memstore

import (
	"context"
	"sync"

	"github.com/baby-hero-404/aicli/routing"
)

// Store implements routing.PolicyStore. Use New.
type Store struct {
	mu     sync.Mutex
	layers map[routing.Scope]routing.Stored
}

var _ routing.PolicyStore = (*Store)(nil)

// New returns an empty store.
func New() *Store { return &Store{layers: map[routing.Scope]routing.Stored{}} }

// Load implements routing.PolicyStore.
func (s *Store) Load(_ context.Context, scope routing.Scope) (routing.Stored, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.layers[scope]
	cur.Settings = cur.Settings.Clone()
	return cur, nil
}

// Save implements routing.PolicyStore.
func (s *Store) Save(_ context.Context, scope routing.Scope, settings routing.Settings, expected uint64) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.layers[scope].Revision != expected {
		return 0, routing.ErrConflict
	}
	s.layers[scope] = routing.Stored{Revision: expected + 1, Settings: settings.Clone()}
	return expected + 1, nil
}
