// Package storetest holds the scenarios every routing.PolicyStore must pass.
//
//	func TestStore(t *testing.T) {
//		storetest.Run(t, func(t *testing.T) routing.PolicyStore { return mine.New() }, nil)
//	}
package storetest

import (
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
)

// Factory returns a new, empty store.
type Factory func(t *testing.T) routing.PolicyStore

// Reopen returns another instance over the same storage, as after a restart. It is nil for a store
// that forgets.
type Reopen func(t *testing.T, s routing.PolicyStore) routing.PolicyStore

func ptr[T any](v T) *T { return &v }

// Sample returns settings with every kind of value set.
func Sample() routing.Settings {
	return routing.Settings{
		Provider: ptr("alpha"), Tier: ptr(model.High), ProviderOrder: []string{"beta", "alpha"},
		Distribution: &routing.Distribution{Mode: routing.Weighted, Weights: map[string]int{"alpha": 2}},
		TierEffort:   map[model.Tier]model.Effort{model.High: model.EffortLow}, TierFallback: ptr(false),
	}
}

// Run runs every scenario.
func Run(t *testing.T, newStore Factory, reopen Reopen) {
	t.Helper()
	alice, bob := routing.Scope{Subject: "alice"}, routing.Scope{Subject: "bob"}

	t.Run("layers are kept apart", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		for _, scope := range []routing.Scope{{}, alice, bob} {
			if got, err := s.Load(ctx, scope); err != nil || !reflect.DeepEqual(got, routing.Stored{}) {
				t.Fatalf("empty store: %+v, %v", got, err)
			}
		}
		rev, err := s.Save(ctx, alice, Sample(), 0)
		if err != nil || rev == 0 {
			t.Fatalf("Save = %d, %v", rev, err)
		}
		if got, err := s.Load(ctx, alice); err != nil || got.Revision != rev || !reflect.DeepEqual(got.Settings, Sample()) {
			t.Errorf("Load = %+v, %v", got, err)
		}
		for _, scope := range []routing.Scope{{}, bob} {
			if got, _ := s.Load(ctx, scope); got.Revision != 0 {
				t.Errorf("%+v got alice's settings", scope)
			}
		}
	})

	t.Run("loaded settings are a copy", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		in := Sample()
		if _, err := s.Save(ctx, alice, in, 0); err != nil {
			t.Fatal(err)
		}
		in.ProviderOrder[0] = "changed"
		got, _ := s.Load(ctx, alice)
		*got.Settings.TierFallback = true
		if again, _ := s.Load(ctx, alice); !reflect.DeepEqual(again.Settings, Sample()) {
			t.Errorf("the store changed: %+v", again)
		}
	})

	t.Run("a stale editor changes nothing", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		rev, err := s.Save(ctx, routing.Scope{}, Sample(), 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, stale := range []uint64{0, rev + 1} {
			if _, err := s.Save(ctx, routing.Scope{}, routing.Settings{}, stale); !errors.Is(err, routing.ErrConflict) {
				t.Errorf("revision %d: %v", stale, err)
			}
		}
		if got, _ := s.Load(ctx, routing.Scope{}); got.Revision != rev || !reflect.DeepEqual(got.Settings, Sample()) {
			t.Errorf("after conflicts: %+v", got)
		}
		// Clearing everything is a change as well, not a return to revision 0.
		next, err := s.Save(ctx, routing.Scope{}, routing.Settings{}, rev)
		if err != nil || next <= rev {
			t.Fatalf("Save = %d, %v", next, err)
		}
		if got, _ := s.Load(ctx, routing.Scope{}); got.Revision != next || len(got.Settings.Set()) != 0 {
			t.Errorf("after clearing: %+v", got)
		}
	})

	t.Run("one of two editors wins", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		var won atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				switch _, err := s.Save(ctx, alice, Sample(), 0); {
				case err == nil:
					won.Add(1)
				case !errors.Is(err, routing.ErrConflict):
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Errorf("%d editors won", won.Load())
		}
	})

	if reopen != nil {
		t.Run("settings survive a restart", func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			rev, err := s.Save(ctx, alice, Sample(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := reopen(t, s).Load(ctx, alice); err != nil || got.Revision != rev || !reflect.DeepEqual(got.Settings, Sample()) {
				t.Errorf("Load = %+v, %v", got, err)
			}
		})
	}
}
