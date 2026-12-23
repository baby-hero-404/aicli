package aicli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/aiclimock"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
)

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for line := range strings.Lines(l.buf.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		out = append(out, rec)
	}
	return out
}

func newLogged(t *testing.T, change func(*aicli.Config)) (*aiclimock.Host, *logBuffer, context.Context) {
	t.Helper()
	l := &logBuffer{}
	h := aiclimock.New(t, func(c *aicli.Config) {
		c.Logger = slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
		if change != nil {
			change(c)
		}
	})
	return h, l, aicli.ContextWithSubject(t.Context(), account.Subject{UserID: "alice"})
}

// limited makes the providers in names answer that their quota is used up.
func limited(names ...string) func(run.OneShotRequest) *run.OneShotResult {
	return func(req run.OneShotRequest) *run.OneShotResult {
		for _, n := range names {
			if strings.HasPrefix(req.Profile, n) {
				return &run.OneShotResult{ErrorKind: run.ErrorKindQuota}
			}
		}
		return nil
	}
}

func TestResultSaysWhatWasTried(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		limited    []string
		kind       routing.Kind
	}{
		{"one answer", "codex/brook=", nil, ""},
		{"the second provider answers", "codex/brook=quota_exhausted codex/atlas=quota_exhausted codex/reed=quota_exhausted claude/spring=", []string{"openai_codex"}, ""},
		{"nobody answers", "codex/brook=quota_exhausted codex/atlas=quota_exhausted codex/reed=quota_exhausted claude/spring=quota_exhausted claude/atlas-v2=quota_exhausted", []string{"openai_codex", "claude_code"}, routing.KindQuotaExhausted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, _, ctx := newLogged(t, nil)
			h.Runner.Ask = limited(tt.limited...)
			res, err := h.Client.Ask(ctx, "hi")
			if routing.KindOf(err) != tt.kind {
				t.Fatal(err)
			}
			var got []string
			for _, a := range res.Attempts {
				got = append(got, a.Provider+"/"+a.RawModel+"="+string(a.Reason))
				if a.Started.IsZero() {
					t.Errorf("no start in %+v", a)
				}
			}
			if s := strings.Join(got, " "); s != tt.want || res.Dispatches != len(res.Attempts) {
				t.Errorf("attempts = %s\nwant       %s", s, tt.want)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if s := string(raw); !strings.Contains(s, `"attempts":[{"provider":"codex","raw_model":"brook"`) || strings.Contains(strings.ToLower(s), "account") {
				t.Errorf("JSON = %s", s)
			}
		})
	}
}

func TestOneRunIDPerCall(t *testing.T) {
	h, l, ctx := newLogged(t, nil)
	h.Runner.Ask = limited("openai_codex")
	for range 2 {
		if _, err := h.Client.Ask(ctx, "hi"); err != nil {
			t.Fatal(err)
		}
	}
	msgs := map[string]map[string]int{}
	for _, r := range l.records(t) {
		id, _ := r["run_id"].(string)
		if len(id) != 32 {
			t.Errorf("run_id %q in %v", id, r)
		}
		if msgs[id] == nil {
			msgs[id] = map[string]int{}
		}
		msgs[id][r["msg"].(string)]++
	}
	if len(msgs) != 2 {
		t.Fatalf("records by run_id: %v", msgs)
	}
	for id, m := range msgs {
		if m["routing: planned"] != 1 || m["dispatch: attempt"] == 0 {
			t.Errorf("%s: %v", id, m)
		}
	}
}

func TestPlanningRecord(t *testing.T) {
	yes, no := true, false
	h, l, ctx := newLogged(t, func(c *aicli.Config) {
		c.Settings = routing.Settings{ProviderFallback: &yes, ModelFallback: &yes}
	})
	sel := routing.Selection{Model: "atlas", ModelFallback: &no, EffortFallback: &yes}
	if _, err := h.Client.Ask(ctx, "hi", aicli.WithSelection(sel)); err != nil {
		t.Fatal(err)
	}
	r := l.records(t)[0]
	got, _ := json.Marshal(r["fallbacks"])
	if r["msg"] != "routing: planned" || r["level"] != "DEBUG" || r["candidates"] != 2.0 || string(got) != `{"effort_fallback":"request","provider_fallback":"host"}` {
		t.Errorf("record %v", r)
	}
	if _, err := h.Client.Ask(ctx, "hi", aicli.WithModel("nothing"), aicli.WithModelFallback(false)); err == nil {
		t.Fatal("no error")
	}
	recs := l.records(t)
	if last := recs[len(recs)-1]; last["msg"] != "routing: planned" || last["reason"] != "no_eligible_route" {
		t.Errorf("record %v", last)
	}
}

// Planning, the attempt and the end of a turn are found by one ID, and Config.Logger serves conversations.
func TestATurnHasOneRunID(t *testing.T) {
	h, l, ctx := newLogged(t, nil)
	c, err := h.Client.NewConversation(ctx, aicli.ConversationSettings{Task: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	turn, _, err := c.Send(ctx, "hi", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		ids := map[string]string{}
		for _, r := range l.records(t) {
			id, _ := r["run_id"].(string)
			switch {
			case r["msg"] == "dispatch: attempt":
				ids["attempt"] = id
			case r["msg"] == "conversation" && r["outcome"] == "completed":
				ids["end"] = id
			}
		}
		if ids["attempt"] != "" && ids["attempt"] == ids["end"] {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run IDs %v in %v", ids, l.records(t))
		}
	}
}

// The state of a login is found by the same ID as the call that changed it.
func TestALoginsStateHasTheRunID(t *testing.T) {
	h, l, ctx := newLogged(t, nil)
	h.Runner.Ask = limited("openai_codex")
	if _, err := h.Client.Ask(ctx, "hi"); err != nil {
		t.Fatal(err)
	}
	var cooled []string
	ids := map[any]bool{}
	for _, r := range l.records(t) {
		ids[r["run_id"]] = true
		if r["msg"] == "account: state" && r["state"] == "cooldown" && r["account_id"] != nil && r["until"] != nil {
			cooled = append(cooled, r["scope"].(string)+" "+r["model"].(string))
		}
	}
	if got := strings.Join(cooled, ", "); len(ids) != 1 || got != "model brook, model atlas, model reed" {
		t.Errorf("cooldowns %q, run IDs %v", got, ids)
	}
}
