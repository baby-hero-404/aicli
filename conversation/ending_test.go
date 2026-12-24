package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"
)

// failingStore cannot store the end of a turn, or its events.
type failingStore struct {
	*memStore
	finish, append error
}

func (s failingStore) FinishTurn(ctx context.Context, t Turn, sessionID string, resumable bool) error {
	if s.finish != nil {
		return s.finish
	}
	return s.memStore.FinishTurn(ctx, t, sessionID, resumable)
}

func (s failingStore) AppendEvents(ctx context.Context, id string, evs []Event) ([]Event, error) {
	if s.append != nil {
		return nil, s.append
	}
	return s.memStore.AppendEvents(ctx, id, evs)
}

// recordsOf returns a logger and the audit records so far.
func recordsOf(t *testing.T) (*slog.Logger, func() []map[string]any) {
	var mu sync.Mutex
	var buf strings.Builder
	log := slog.New(slog.NewJSONHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buf.Write(p)
	}), nil))
	return log, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		var out []map[string]any
		for line := range strings.Lines(buf.String()) {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatal(err)
			}
			if rec["msg"] == "conversation" && rec["stored"] != nil {
				out = append(out, rec)
			}
		}
		return out
	}
}

// theOnly waits for a record and returns it.
func theOnly(t *testing.T, records func() []map[string]any) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if recs := records(); len(recs) == 1 {
			return recs[0]
		}
	}
	t.Fatalf("records %v", records())
	return nil
}

// How a turn ended and whether that was stored are two things: a finished answer that the store lost
// must not look like one that is there.
func TestTheEndOfATurnSaysWhetherItWasStored(t *testing.T) {
	down := errors.New("store down")
	for name, tt := range map[string]struct {
		store   failingStore
		fail    bool // the CLI
		outcome string
		failure any
		stored  bool
	}{
		"completed":                     {outcome: "completed", stored: true},
		"completed, not stored":         {store: failingStore{finish: down}, outcome: "completed"},
		"completed, the events are not": {store: failingStore{append: down}, outcome: "completed"},
		"failed":                        {fail: true, outcome: "failed", failure: string(FailRunFailed), stored: true},
		"failed, not stored":            {store: failingStore{finish: down}, fail: true, outcome: "failed", failure: string(FailRunFailed)},
	} {
		t.Run(name, func(t *testing.T) {
			result := out(t, "agy-1.6.3-tools.jsonl")
			if tt.fail {
				result = &sandbox.CommandResult{ExitCode: 3}
			}
			log, records := recordsOf(t)
			h := newHarness(t, scripted(result), func(c *Config) {
				tt.store.memStore = c.Store.(*memStore)
				c.Store, c.Logger = tt.store, log
			})
			c := h.create(alice)
			turn := h.send(alice, c.ID, "hi", "m1")
			r := theOnly(t, records)
			if r["outcome"] != tt.outcome || r["failure"] != tt.failure || r["stored"] != tt.stored || r["turn_id"] != turn.ID || r["action"] != string(ActionSend) {
				t.Errorf("record %v", r)
			}
		})
	}
}

// A turn that another instance closed meanwhile is told by both: this one says how its run ended and that
// it was not stored, the other one what it stored instead.
func TestARecoveredTurnIsToldByBothInstances(t *testing.T) {
	rt := newBlocking()
	mine, ended := recordsOf(t)
	theirs, recovered := recordsOf(t)
	h := newHarness(t, rt, func(c *Config) { c.Logger = mine })
	c := h.create(alice)
	h.send(alice, c.ID, "go", "m1")
	<-rt.started
	cfg := h.svc.cfg
	cfg.Logger = theirs
	cfg.Now = func() time.Time { return time.Now().Add(2 * time.Minute) } // past the lease
	other, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(context.Background())
	if n, err := other.RecoverStale(t.Context()); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	close(rt.release)
	if r := theOnly(t, ended); r["outcome"] != "completed" || r["stored"] != false {
		t.Errorf("the worker says %v", r)
	}
	if r := theOnly(t, recovered); r["outcome"] != "recovered" || r["stored"] != true {
		t.Errorf("the other instance says %v", r)
	}
}
