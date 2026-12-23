package diag_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/baby-hero-404/aicli/internal/diag"
)

func record(t *testing.T, ctx context.Context) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	diag.Logger(ctx, slog.New(slog.NewJSONHandler(&buf, nil))).Info("x", "own", 1)
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestLoggerCarriesTheAttributesOfTheContext(t *testing.T) {
	ctx := diag.With(t.Context(), slog.String("request_id", "r1"))
	ctx = diag.With(ctx, slog.String("run_id", "n1"))
	rec := record(t, context.WithoutCancel(ctx))
	if rec["request_id"] != "r1" || rec["run_id"] != "n1" || rec["own"] != 1.0 {
		t.Errorf("%v", rec)
	}
}

// A call inside a call has an ID of its own, and a JSON record must not name a field twice.
func TestWithReplacesAnAttribute(t *testing.T) {
	outer := diag.With(t.Context(), slog.String("run_id", "outer"), slog.String("request_id", "r1"))
	inner := diag.With(outer, slog.String("run_id", "inner"))
	var buf bytes.Buffer
	diag.Logger(inner, slog.New(slog.NewJSONHandler(&buf, nil))).Info("x")
	if n := strings.Count(buf.String(), "run_id"); n != 1 {
		t.Errorf("run_id %d times in %s", n, buf.String())
	}
	if rec := record(t, inner); rec["run_id"] != "inner" || rec["request_id"] != "r1" {
		t.Errorf("inner: %v", rec)
	}
	if rec := record(t, outer); rec["run_id"] != "outer" {
		t.Errorf("the outer context changed: %v", rec)
	}
}

func TestLoggerWithoutAttributesIsTheBase(t *testing.T) {
	base := slog.New(slog.DiscardHandler)
	if diag.Logger(t.Context(), base) != base {
		t.Error("want the base logger itself")
	}
}

// Contexts made from one parent must not write into each other's attributes.
func TestConcurrentContextsStayApart(t *testing.T) {
	parent := t.Context()
	for i := range 3 { // leaves spare capacity in a naively appended slice
		parent = diag.With(parent, slog.Int(fmt.Sprint("p", i), i))
	}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			id := fmt.Sprint("r", i)
			ctx := diag.With(parent, slog.String("request_id", id))
			for range 20 {
				if rec := record(t, ctx); rec["request_id"] != id || rec["p2"] != 2.0 {
					t.Errorf("%s: %v", id, rec)
				}
			}
		})
	}
	wg.Wait()
}

func TestValue(t *testing.T) {
	ctx := diag.With(diag.With(t.Context(), slog.String("request_id", "a"), slog.Int("n", 3)), slog.String("request_id", "b"))
	for key, want := range map[string]string{"request_id": "b", "n": "3", "other": ""} {
		if got := diag.Value(ctx, key); got != want {
			t.Errorf("Value(%q) = %q, want %q", key, got, want)
		}
	}
}
