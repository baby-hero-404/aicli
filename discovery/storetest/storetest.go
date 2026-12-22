// Package storetest holds the scenarios every discovery.ModelCacheStore must pass.
//
//	func TestStore(t *testing.T) {
//		storetest.Run(t, func(t *testing.T) discovery.ModelCacheStore { return mine.New() }, nil)
//	}
package storetest

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/model"
)

// Factory returns a new, empty store.
type Factory func(t *testing.T) discovery.ModelCacheStore

// Reopen returns another instance over the same storage, as after a restart or in another process.
type Reopen func(t *testing.T, s discovery.ModelCacheStore) discovery.ModelCacheStore

// Run runs every scenario. reopen is required for a store that says it is persistent.
func Run(t *testing.T, newStore Factory, reopen Reopen) {
	t.Helper()
	ctx := context.Background()

	t.Run("records are found by the whole login", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(ctx, Login("a", "g1")); !errors.Is(err, discovery.ErrNotFound) {
			t.Fatalf("empty store: %v", err)
		}
		rec := put(t, s, live("a", "g1", "m1", "m2"))
		got, err := s.Get(ctx, rec.Login)
		if err != nil || !reflect.DeepEqual(got, rec) {
			t.Errorf("Get = %+v, %v\nwant %+v", got, err, rec)
		}
		others := []discovery.Login{Login("a", "g2"), Login("b", "g1"), {CLI: "other", Domain: "cli:x", AccountID: "a", Generation: "g1"}, {CLI: "x", Domain: "other", AccountID: "a", Generation: "g1"}}
		for _, l := range others {
			if _, err := s.Get(ctx, l); !errors.Is(err, discovery.ErrNotFound) {
				t.Errorf("%+v: %v", l, err)
			}
		}
	})

	t.Run("a returned record is a copy", func(t *testing.T) {
		s := newStore(t)
		rec := put(t, s, live("a", "g1", "m1"))
		got, _ := s.Get(ctx, rec.Login)
		got.Versions["1.0.0"].Snapshot.Models[0].ID = "changed"
		got.History.Models[0] = "changed"
		if again, _ := s.Get(ctx, rec.Login); !reflect.DeepEqual(again, rec) {
			t.Errorf("the store changed: %+v", again)
		}
	})

	t.Run("a write needs the current revision", func(t *testing.T) {
		s := newStore(t)
		first := put(t, s, live("a", "g1", "m1"))
		second := first.Clone()
		second.Versions["1.0.0"] = live("a", "g1", "m2").Versions["1.0.0"]
		second = put(t, s, second)
		if second.Revision == first.Revision || second.Revision == "" {
			t.Errorf("revision %q after %q", second.Revision, first.Revision)
		}
		for name, revision := range map[string]string{"stale": first.Revision, "none": "", "made up": "x"} {
			rec := first.Clone()
			rec.Revision = revision
			if _, err := s.Put(ctx, rec); !errors.Is(err, discovery.ErrConflict) {
				t.Errorf("%s revision: %v", name, err)
			}
		}
		if got, _ := s.Get(ctx, first.Login); !reflect.DeepEqual(got, second) {
			t.Errorf("a refused write changed the record: %+v", got)
		}
		missing := live("b", "g1", "m1")
		missing.Revision = "x"
		if _, err := s.Put(ctx, missing); !errors.Is(err, discovery.ErrConflict) {
			t.Errorf("a revision of a missing record: %v", err)
		}
	})

	t.Run("history is not forgotten", func(t *testing.T) {
		s := newStore(t)
		rec := put(t, s, live("a", "g1"))
		for _, state := range []discovery.HistoryState{discovery.NeverDiscovered, discovery.HistoryUnknown} {
			next := discovery.Record{Login: rec.Login, Revision: rec.Revision, History: discovery.History{State: state}}
			if _, err := s.Put(ctx, next); !errors.Is(err, discovery.ErrInvalidRecord) {
				t.Errorf("state %q: %v", state, err)
			}
		}
	})

	t.Run("invalid records are refused", func(t *testing.T) {
		s := newStore(t)
		for name, change := range map[string]func(*discovery.Record){
			"no generation":          func(r *discovery.Record) { r.Login.Generation = "" },
			"bad account ID":         func(r *discovery.Record) { r.Login.AccountID = "../a" },
			"unknown history":        func(r *discovery.Record) { r.History.State = "maybe" },
			"a list and no history":  func(r *discovery.Record) { r.History = discovery.History{State: discovery.NeverDiscovered} },
			"a list without a time":  func(r *discovery.Record) { r.Versions["1.0.0"].Snapshot.LiveAt = time.Time{} },
			"a model that is a flag": func(r *discovery.Record) { r.Versions["1.0.0"].Snapshot.Models[0].ID = "--x" },
			"a live observation": func(r *discovery.Record) {
				r.Versions["1.0.0"] = discovery.VersionState{Weak: &discovery.Observation{Listing: model.Listing{Source: model.SourceLive}}}
			},
		} {
			rec := live("a", "g1", "m1")
			change(&rec)
			if _, err := s.Put(ctx, rec); !errors.Is(err, discovery.ErrInvalidRecord) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	t.Run("invalidate", func(t *testing.T) {
		s := newStore(t)
		old, now, other := put(t, s, live("a", "g1", "m1")), put(t, s, live("a", "g2", "m1")), put(t, s, live("ab", "g1", "m1"))
		check := func(want map[discovery.Login]bool) {
			t.Helper()
			for l, exists := range want {
				if _, err := s.Get(ctx, l); (err == nil) != exists {
					t.Errorf("%+v: %v, want it to exist: %v", l, err, exists)
				}
			}
		}
		if err := s.Invalidate(ctx, "a", "g2"); err != nil {
			t.Fatal(err)
		}
		check(map[discovery.Login]bool{old.Login: false, now.Login: true, other.Login: true})
		if err := s.Invalidate(ctx, "a", ""); err != nil {
			t.Fatal(err)
		}
		check(map[discovery.Login]bool{now.Login: false, other.Login: true})
		if err := s.Invalidate(ctx, "nobody", ""); err != nil {
			t.Errorf("an unknown account: %v", err)
		}
		// The account can come back, with a fresh start.
		put(t, s, discovery.Record{Login: Login("a", "g2"), History: discovery.History{State: discovery.NeverDiscovered}})
	})

	t.Run("one of several competing writers wins", func(t *testing.T) {
		s := newStore(t)
		base := put(t, s, live("a", "g1", "m0"))
		stores := []discovery.ModelCacheStore{s, s, s, s}
		if reopen != nil {
			stores[1], stores[3] = reopen(t, s), reopen(t, s)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		var winners []string
		for _, st := range stores {
			wg.Go(func() {
				rev, err := st.Put(ctx, base)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					winners = append(winners, rev)
				} else if !errors.Is(err, discovery.ErrConflict) {
					t.Errorf("Put: %v", err)
				}
			})
		}
		wg.Wait()
		if got, err := s.Get(ctx, base.Login); len(winners) != 1 || err != nil || got.Revision != winners[0] {
			t.Errorf("winners %v, stored %q, %v", winners, got.Revision, err)
		}
	})

	t.Run("restart", func(t *testing.T) {
		s := newStore(t)
		if !s.Persistent() {
			return
		}
		if reopen == nil {
			t.Fatal("a persistent store needs a Reopen")
		}
		want := put(t, s, live("a", "g1", "m1"))
		if got, err := reopen(t, s).Get(ctx, want.Login); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("after a restart: %+v, %v", got, err)
		}
	})
}

// Login returns a login for tests.
func Login(id, generation string) discovery.Login {
	return discovery.Login{CLI: "x", Domain: "cli:x", AccountID: id, Generation: generation}
}

func live(id, generation string, models ...string) discovery.Record {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	entries := []model.Entry{}
	for _, m := range models {
		entries = append(entries, model.Entry{ID: m, Aliases: []string{m + "-alias"}, Efforts: model.Observe([]string{"low"})})
	}
	return discovery.Record{
		Login: Login(id, generation), History: discovery.History{State: discovery.Discovered, SnapshotID: "s", Models: models},
		Versions: map[string]discovery.VersionState{"1.0.0": {Snapshot: &discovery.Snapshot{ID: "s", LiveAt: at, Models: entries}, LastAttempt: at}},
	}
}

func put(t *testing.T, s discovery.ModelCacheStore, rec discovery.Record) discovery.Record {
	t.Helper()
	rev, err := s.Put(context.Background(), rec)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	rec = rec.Clone()
	rec.Revision = rev
	return rec
}
