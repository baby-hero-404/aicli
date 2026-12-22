package memstore

import (
	"context"

	"github.com/baby-hero-404/aicli/conversation"
)

var _ conversation.RoutingStore = (*Store)(nil)

// CreateRouted implements conversation.RoutingStore.
func (s *Store) CreateRouted(ctx context.Context, c conversation.Conversation, r conversation.RouteState) error {
	if err := s.CreateConversation(ctx, c); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r = r.Clone()
	r.Revision = 1
	s.routes[c.ID] = &r
	return nil
}

// LoadRoute implements conversation.RoutingStore.
func (s *Store) LoadRoute(_ context.Context, id string) (conversation.RouteState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes[id]
	if !ok {
		return conversation.RouteState{}, conversation.ErrNotFound
	}
	return r.Clone(), nil
}

// SaveRoute implements conversation.RoutingStore.
func (s *Store) SaveRoute(_ context.Context, id, turnID string, r conversation.RouteState) (conversation.RouteState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.routes[id]
	if !ok {
		return conversation.RouteState{}, conversation.ErrNotFound
	}
	if active := s.convs[id].ActiveTurnID; active != turnID {
		if turnID != "" {
			return conversation.RouteState{}, conversation.ErrTurnNotRunning
		}
		return conversation.RouteState{}, conversation.ErrTurnInProgress
	}
	if cur.Revision != r.Revision {
		return conversation.RouteState{}, conversation.ErrRouteChanged
	}
	r = r.Clone()
	r.Revision++
	s.routes[id] = &r
	return r.Clone(), nil
}

// ClaimRoutedTurn implements conversation.RoutingStore.
func (s *Store) ClaimRoutedTurn(_ context.Context, t conversation.Turn, revision uint64) (conversation.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes[t.ConversationID]
	if !ok {
		return conversation.Turn{}, conversation.ErrNotFound
	}
	return s.claim(t, func() error {
		if r.Revision != revision {
			return conversation.ErrRouteChanged
		}
		return nil
	})
}

// FindTurn implements conversation.RoutingStore.
func (s *Store) FindTurn(_ context.Context, conversationID, clientMessageID string) (conversation.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byClient[conversationID+"\x00"+clientMessageID]
	if !ok {
		return conversation.Turn{}, conversation.ErrNotFound
	}
	return cloneTurn(*s.turns[id]), nil
}

// LoadCheckpoint implements conversation.RoutingStore.
func (s *Store) LoadCheckpoint(_ context.Context, id string) (conversation.Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.routes[id]; !ok {
		return conversation.Checkpoint{}, conversation.ErrNotFound
	}
	return s.checkpoints[id], nil
}

// SaveCheckpoint implements conversation.RoutingStore.
func (s *Store) SaveCheckpoint(_ context.Context, id string, c conversation.Checkpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.routes[id]
	if !ok {
		return conversation.ErrNotFound
	}
	if !c.Replaces(s.checkpoints[id], r.Binding.Revision) {
		return conversation.ErrRouteChanged
	}
	s.checkpoints[id] = c
	return nil
}
