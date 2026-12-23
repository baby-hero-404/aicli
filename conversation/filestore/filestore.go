// Package filestore is a conversation.RoutingStore in a private local directory, for a single machine.
// Several processes can share the directory. A conversation with its turns and its route is one JSON file
// that is replaced atomically under a lock; its events are appended to a second file.
//
// History is stored as plain text, readable by the directory's user only.
//
// A marker file names the directory's format. New refuses a directory of another format, or with
// unknown content, and changes nothing in it (ErrUnsupportedFormat).
package filestore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/internal/storage"
)

const (
	recordExt = ".conversation"
	turnExt   = ".turn"   // the conversation of a turn
	eventsExt = ".events" // one JSON object a line
	tmpExt    = ".tmp"
	lockExt   = ".lock"

	// readBuffer is how much of an event log is read at once, so that a page costs no more than itself.
	readBuffer = 64 << 10
)

// ErrUnsupportedFormat means the directory holds something else than this version's conversations.
var ErrUnsupportedFormat = storage.ErrUnsupported

// ErrCorrupt means that a file of the conversation cannot be read. ListConversations and StaleTurns pass
// over such a conversation; everything that names it fails.
var ErrCorrupt = errors.New("conversation/filestore: the stored conversation is unreadable")

var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func format() storage.Format {
	return storage.Format{Kind: "conversations", Version: 1, Foreign: func(name string) bool {
		return !slices.Contains([]string{recordExt, turnExt, eventsExt, tmpExt, lockExt}, filepath.Ext(name))
	}}
}

// Store implements conversation.RoutingStore in a directory.
type Store struct {
	dir string

	mu sync.Mutex
	// ends remembers how far each event log was read, so that following it does not start over.
	ends map[string]position
}

// position is the offset right after the event with this number.
type position struct{ seq, offset int64 }

var _ conversation.RoutingStore = (*Store)(nil)

// New returns a store in dir (an absolute path), creating it with mode 0700. An existing dir must be
// empty or a store of this format, and closed to other users.
func New(dir string) (*Store, error) {
	if err := storage.Open(dir, format()); err != nil {
		return nil, fmt.Errorf("conversation/filestore: %w", err)
	}
	return &Store{dir: dir, ends: map[string]position{}}, nil
}

// record is the file of a conversation.
type record struct {
	Conversation conversation.Conversation
	Turns        []conversation.Turn      `json:",omitempty"`
	Route        *conversation.RouteState `json:",omitempty"`
	Checkpoint   *conversation.Checkpoint `json:",omitempty"`
}

func (r *record) turn(id string) *conversation.Turn {
	for i := range r.Turns {
		if r.Turns[i].ID == id {
			return &r.Turns[i]
		}
	}
	return nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

func (s *Store) load(id string) (*record, error) {
	if !validID.MatchString(id) {
		return nil, conversation.ErrNotFound
	}
	data, err := os.ReadFile(s.path(id + recordExt))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, conversation.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("conversation/filestore: %w", err)
	}
	var r record
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // rewriting the file would drop what this version does not know
	if dec.Decode(&r) != nil || r.Conversation.ID != id {
		return nil, ErrCorrupt
	}
	return &r, nil
}

func (s *Store) save(r *record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("conversation/filestore: %w", err)
	}
	id := r.Conversation.ID
	if err := storage.WriteFile(s.dir, id+recordExt, id+tmpExt, data); err != nil {
		return fmt.Errorf("conversation/filestore: %w", err)
	}
	return nil
}

func (s *Store) lock(ctx context.Context, id string) (func(), error) {
	unlock, err := storage.Lock(ctx, s.path(id+lockExt))
	if err != nil {
		return nil, fmt.Errorf("conversation/filestore: lock: %w", err)
	}
	return unlock, nil
}

// update changes a conversation under its lock; nothing is written when change fails.
func (s *Store) update(ctx context.Context, id string, change func(*record) error) error {
	if _, err := s.load(id); err != nil { // before a lock file is made for an unknown ID
		return err
	}
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.load(id)
	if err != nil {
		return err
	}
	if err := change(r); err != nil {
		return err
	}
	return s.save(r)
}

// conversationOf returns the conversation ID of a turn.
func (s *Store) conversationOf(turnID string) (string, error) {
	if !validID.MatchString(turnID) {
		return "", conversation.ErrNotFound
	}
	b, err := os.ReadFile(s.path(turnID + turnExt))
	if errors.Is(err, fs.ErrNotExist) {
		return "", conversation.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("conversation/filestore: %w", err)
	}
	return string(b), nil
}

func (s *Store) updateTurn(ctx context.Context, turnID string, change func(*record, *conversation.Turn) error) error {
	id, err := s.conversationOf(turnID)
	if err != nil {
		return err
	}
	return s.update(ctx, id, func(r *record) error {
		t := r.turn(turnID)
		if t == nil {
			return conversation.ErrNotFound
		}
		return change(r, t)
	})
}

// CreateConversation implements conversation.Store.
func (s *Store) CreateConversation(ctx context.Context, c conversation.Conversation) error {
	return s.create(ctx, c, nil)
}

// CreateRouted implements conversation.RoutingStore.
func (s *Store) CreateRouted(ctx context.Context, c conversation.Conversation, r conversation.RouteState) error {
	r.Revision = 1
	return s.create(ctx, c, &r)
}

func (s *Store) create(ctx context.Context, c conversation.Conversation, route *conversation.RouteState) error {
	if !validID.MatchString(c.ID) {
		return conversation.ErrInvalidArgument
	}
	unlock, err := s.lock(ctx, c.ID)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.load(c.ID); !errors.Is(err, conversation.ErrNotFound) {
		return errors.Join(conversation.ErrInvalidArgument, err)
	}
	c.ActiveTurnID = ""
	return s.save(&record{Conversation: c, Route: route})
}

// GetConversation implements conversation.Store.
func (s *Store) GetConversation(_ context.Context, id string) (conversation.Conversation, error) {
	r, err := s.load(id)
	if err != nil {
		return conversation.Conversation{}, err
	}
	return r.Conversation, nil
}

// each calls fn with every readable conversation.
func (s *Store) each(ctx context.Context, fn func(*record)) error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("conversation/filestore: %w", err)
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, ok := strings.CutSuffix(e.Name(), recordExt)
		if !ok {
			continue
		}
		if r, err := s.load(id); err == nil {
			fn(r)
		}
	}
	return nil
}

// ListConversations implements conversation.Store. The cursor is the number of items already returned.
func (s *Store) ListConversations(ctx context.Context, owner conversation.Principal, cursor string, limit int) ([]conversation.Conversation, string, error) {
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return nil, "", conversation.ErrInvalidCursor
		}
		offset = n
	}
	var mine []conversation.Conversation
	if err := s.each(ctx, func(r *record) {
		if r.Conversation.Owner == owner {
			mine = append(mine, r.Conversation)
		}
	}); err != nil {
		return nil, "", err
	}
	slices.SortFunc(mine, func(a, b conversation.Conversation) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	if offset >= len(mine) {
		return nil, "", nil
	}
	mine = mine[offset:]
	if limit > 0 && limit < len(mine) {
		return mine[:limit], strconv.Itoa(offset + limit), nil
	}
	return mine, "", nil
}

// ClaimTurn implements conversation.Store.
func (s *Store) ClaimTurn(ctx context.Context, t conversation.Turn) (conversation.Turn, error) {
	return s.claim(ctx, t, func(*record) error { return nil })
}

// ClaimRoutedTurn implements conversation.RoutingStore.
func (s *Store) ClaimRoutedTurn(ctx context.Context, t conversation.Turn, revision uint64) (conversation.Turn, error) {
	return s.claim(ctx, t, func(r *record) error {
		switch {
		case r.Route == nil:
			return conversation.ErrNotFound
		case r.Route.Revision != revision:
			return conversation.ErrRouteChanged
		}
		return nil
	})
}

func (s *Store) claim(ctx context.Context, t conversation.Turn, last func(*record) error) (conversation.Turn, error) {
	if !validID.MatchString(t.ID) {
		return conversation.Turn{}, conversation.ErrInvalidArgument
	}
	var stored conversation.Turn
	err := s.update(ctx, t.ConversationID, func(r *record) error {
		for _, old := range r.Turns {
			if old.ClientMessageID == t.ClientMessageID {
				stored = old
				return conversation.ErrDuplicate
			}
		}
		if r.Conversation.ActiveTurnID != "" {
			return conversation.ErrTurnInProgress
		}
		if err := last(r); err != nil {
			return err
		}
		// The index goes first: without it nobody could finish the turn. One that a crash leaves
		// behind names a turn that the record does not have.
		if _, err := os.Lstat(s.path(t.ID + turnExt)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: the turn ID is taken", conversation.ErrInvalidArgument)
		}
		if err := storage.WriteFile(s.dir, t.ID+turnExt, t.ID+turnExt+tmpExt, []byte(t.ConversationID)); err != nil {
			return fmt.Errorf("conversation/filestore: %w", err)
		}
		t.Status = conversation.TurnRunning
		r.Turns = append(r.Turns, t)
		r.Conversation.ActiveTurnID = t.ID
		stored = t
		return nil
	})
	if err != nil && !errors.Is(err, conversation.ErrDuplicate) {
		return conversation.Turn{}, err
	}
	return stored, err
}

// GetTurn implements conversation.Store.
func (s *Store) GetTurn(_ context.Context, id string) (conversation.Turn, error) {
	conv, err := s.conversationOf(id)
	if err != nil {
		return conversation.Turn{}, err
	}
	r, err := s.load(conv)
	if err != nil {
		return conversation.Turn{}, err
	}
	if t := r.turn(id); t != nil {
		return *t, nil
	}
	return conversation.Turn{}, conversation.ErrNotFound
}

// FindTurn implements conversation.RoutingStore.
func (s *Store) FindTurn(_ context.Context, conversationID, clientMessageID string) (conversation.Turn, error) {
	r, err := s.load(conversationID)
	if err != nil {
		return conversation.Turn{}, err
	}
	for _, t := range r.Turns {
		if t.ClientMessageID == clientMessageID {
			return t, nil
		}
	}
	return conversation.Turn{}, conversation.ErrNotFound
}

// RenewLease implements conversation.Store.
func (s *Store) RenewLease(ctx context.Context, turnID string, until time.Time) error {
	return s.updateTurn(ctx, turnID, func(_ *record, t *conversation.Turn) error {
		if t.Status.Finished() || t.Recovering {
			return conversation.ErrTurnNotRunning
		}
		t.LeaseUntil = until
		return nil
	})
}

// RequestCancel implements conversation.Store.
func (s *Store) RequestCancel(ctx context.Context, turnID string) error {
	return s.updateTurn(ctx, turnID, func(_ *record, t *conversation.Turn) error {
		if t.Status.Finished() {
			return conversation.ErrTurnNotRunning
		}
		t.CancelRequested = true
		return nil
	})
}

// CancelRequested implements conversation.Store.
func (s *Store) CancelRequested(ctx context.Context, turnIDs []string) ([]string, error) {
	var out []string
	for _, id := range turnIDs {
		t, err := s.GetTurn(ctx, id)
		if errors.Is(err, conversation.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if t.CancelRequested && !t.Status.Finished() {
			out = append(out, id)
		}
	}
	return out, nil
}

// FinishTurn implements conversation.Store.
func (s *Store) FinishTurn(ctx context.Context, t conversation.Turn, sessionID string, resumable bool) error {
	return s.updateTurn(ctx, t.ID, func(r *record, stored *conversation.Turn) error {
		if stored.Status.Finished() || stored.Recovering && !t.Recovering {
			return conversation.ErrTurnNotRunning
		}
		t.ConversationID, t.CancelRequested, t.Recovering = stored.ConversationID, stored.CancelRequested, false
		*stored = t
		c := &r.Conversation
		if c.ActiveTurnID == t.ID {
			c.ActiveTurnID = ""
		}
		c.Resumable = resumable
		if sessionID != "" {
			c.SessionID = sessionID
		}
		c.UpdatedAt = t.FinishedAt
		return nil
	})
}

// StaleTurns implements conversation.Store.
func (s *Store) StaleTurns(ctx context.Context, now time.Time) ([]conversation.Turn, error) {
	var out []conversation.Turn
	err := s.each(ctx, func(r *record) {
		for _, t := range r.Turns {
			if !t.Status.Finished() && t.LeaseUntil.Before(now) {
				out = append(out, t)
			}
		}
	})
	return out, err
}

// ClaimStaleTurn implements conversation.Store.
func (s *Store) ClaimStaleTurn(ctx context.Context, turnID string, now, until time.Time) (conversation.Turn, error) {
	var claimed conversation.Turn
	err := s.updateTurn(ctx, turnID, func(_ *record, t *conversation.Turn) error {
		if t.Status.Finished() || !t.LeaseUntil.Before(now) {
			return conversation.ErrTurnNotRunning
		}
		t.Recovering, t.LeaseUntil = true, until
		claimed = *t
		return nil
	})
	if err != nil {
		return conversation.Turn{}, err
	}
	return claimed, nil
}

// LoadRoute implements conversation.RoutingStore.
func (s *Store) LoadRoute(_ context.Context, id string) (conversation.RouteState, error) {
	r, err := s.routed(id)
	if err != nil {
		return conversation.RouteState{}, err
	}
	return *r.Route, nil
}

func (s *Store) routed(id string) (*record, error) {
	r, err := s.load(id)
	if err == nil && r.Route == nil {
		err = conversation.ErrNotFound
	}
	return r, err
}

// SaveRoute implements conversation.RoutingStore.
func (s *Store) SaveRoute(ctx context.Context, id, turnID string, route conversation.RouteState) (conversation.RouteState, error) {
	route = route.Clone()
	err := s.update(ctx, id, func(r *record) error {
		switch active := r.Conversation.ActiveTurnID; {
		case r.Route == nil:
			return conversation.ErrNotFound
		case active != turnID && turnID != "":
			return conversation.ErrTurnNotRunning
		case active != turnID:
			return conversation.ErrTurnInProgress
		case r.Route.Revision != route.Revision:
			return conversation.ErrRouteChanged
		}
		route.Revision++
		r.Route = &route
		return nil
	})
	if err != nil {
		return conversation.RouteState{}, err
	}
	return route, nil
}

// LoadCheckpoint implements conversation.RoutingStore.
func (s *Store) LoadCheckpoint(_ context.Context, id string) (conversation.Checkpoint, error) {
	r, err := s.routed(id)
	if err != nil || r.Checkpoint == nil {
		return conversation.Checkpoint{}, err
	}
	return *r.Checkpoint, nil
}

// SaveCheckpoint implements conversation.RoutingStore.
func (s *Store) SaveCheckpoint(ctx context.Context, id string, c conversation.Checkpoint) error {
	return s.update(ctx, id, func(r *record) error {
		if r.Route == nil {
			return conversation.ErrNotFound
		}
		var old conversation.Checkpoint
		if r.Checkpoint != nil {
			old = *r.Checkpoint
		}
		if !c.Replaces(old, r.Route.Binding.Revision) {
			return conversation.ErrRouteChanged
		}
		r.Checkpoint = &c
		return nil
	})
}

// AppendEvents implements conversation.Store.
func (s *Store) AppendEvents(ctx context.Context, conversationID string, events []conversation.Event) ([]conversation.Event, error) {
	if _, err := s.load(conversationID); err != nil {
		return nil, err
	}
	unlock, err := s.lock(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	f, err := os.OpenFile(s.path(conversationID+eventsExt), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("conversation/filestore: %w", err)
	}
	defer f.Close()
	end, err := s.read(f, conversationID, -1, func(conversation.Event) bool { return true })
	if err != nil {
		return nil, err
	}
	out := make([]conversation.Event, len(events))
	var lines bytes.Buffer
	enc := json.NewEncoder(&lines)
	for i, e := range events {
		e.ConversationID, e.Seq = conversationID, end.seq+int64(i)+1
		if err := enc.Encode(e); err != nil {
			return nil, fmt.Errorf("conversation/filestore: %w", err)
		}
		out[i] = e
	}
	// What follows the last whole line is what a crash left of an append that nobody was told about.
	if err = f.Truncate(end.offset); err == nil {
		if _, err = f.WriteAt(lines.Bytes(), end.offset); err == nil {
			err = f.Sync()
		}
	}
	if err != nil {
		_ = f.Truncate(end.offset)
		return nil, fmt.Errorf("conversation/filestore: append: %w", err)
	}
	return out, nil
}

// ListEvents implements conversation.Store.
func (s *Store) ListEvents(_ context.Context, conversationID string, afterSeq int64, limit int) ([]conversation.Event, error) {
	f, err := os.Open(s.path(conversationID + eventsExt))
	if !validID.MatchString(conversationID) || errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			_ = f.Close()
		}
		_, err := s.load(conversationID) // unknown, or nothing happened yet
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("conversation/filestore: %w", err)
	}
	defer f.Close()
	var out []conversation.Event
	_, err = s.read(f, conversationID, max(afterSeq, 0), func(e conversation.Event) bool {
		out = append(out, e)
		return limit <= 0 || len(out) < limit
	})
	return out, err
}

// read calls fn with the events after a number until fn returns false, and returns where it stopped.
// after -1 looks for the end only.
func (s *Store) read(f *os.File, id string, after int64, fn func(conversation.Event) bool) (position, error) {
	s.mu.Lock()
	at := s.ends[id]
	s.mu.Unlock()
	if after >= 0 && after < at.seq {
		at = position{}
	}
	in := bufio.NewReaderSize(io.NewSectionReader(f, at.offset, 1<<62), readBuffer)
	for {
		line, err := in.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break // whatever has no newline is not a whole event
		}
		if err != nil {
			return at, fmt.Errorf("conversation/filestore: %w", err)
		}
		var e conversation.Event
		if after < 0 || at.seq >= after {
			if json.Unmarshal(line, &e) != nil || e.Seq != at.seq+1 {
				return at, ErrCorrupt
			}
		}
		at = position{at.seq + 1, at.offset + int64(len(line))}
		if after >= 0 && at.seq > after && !fn(e) {
			break
		}
	}
	s.mu.Lock()
	s.ends[id] = at
	s.mu.Unlock()
	return at, nil
}
