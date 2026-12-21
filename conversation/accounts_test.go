package conversation

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

type poolStep struct {
	res    *run.Result
	id     string
	err    error
	events []stream.Event
}

// fakePool plays a script of results and records what each call asked for.
type fakePool struct {
	mu     sync.Mutex
	script []poolStep
	opts   []account.RunOptions
	reqs   []run.Request
}

func (f *fakePool) RunWith(_ context.Context, req run.Request, o account.RunOptions) (*run.Result, string, error) {
	f.mu.Lock()
	i := min(len(f.opts), len(f.script)-1)
	f.opts = append(f.opts, o)
	f.reqs = append(f.reqs, req)
	step := f.script[i]
	f.mu.Unlock()
	for _, e := range step.events {
		req.OnEvent(e)
	}
	return step.res, step.id, step.err
}

func (f *fakePool) calls() ([]account.RunOptions, []run.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]account.RunOptions(nil), f.opts...), append([]run.Request(nil), f.reqs...)
}

func ok(id string) poolStep {
	return poolStep{res: &run.Result{Success: true, SessionID: "s-" + id}, id: id}
}

func withPool(p *fakePool, retry bool) opt {
	return func(c *Config) {
		c.Accounts = &Accounts{
			Pool: p, RetryBeforeOutput: retry,
			Subject: func(_ context.Context, pr Principal) (account.Subject, error) {
				return account.Subject{UserID: string(pr), Groups: []string{"team"}}, nil
			},
		}
	}
}

func lastMeta(h *harness, id string) map[string]string {
	h.t.Helper()
	evs := h.history(id)
	return evs[len(evs)-1].Meta
}

// S5.2, S5.3, S5.6.
func TestModelAndEffortAllowlist(t *testing.T) {
	pool := &fakePool{script: []poolStep{ok("a1")}}
	h := newHarness(t, &sandbox.StubRuntime{}, withPool(pool, false), func(c *Config) {
		c.Models = map[string][]string{"antigravity": {"m1", "m2"}}
	})
	ctx := context.Background()
	bad := []CreateInput{
		{Profile: "antigravity", Model: "m3"},
		{Profile: "antigravity", Effort: "turbo"},
		{Profile: "antigravity", Model: "--help"},
	}
	for _, in := range bad {
		if _, err := h.svc.CreateWith(ctx, "u", in); !errors.Is(err, ErrOptionNotAllowed) {
			t.Errorf("CreateWith(%+v) = %v, want ErrOptionNotAllowed", in, err)
		}
	}
	c, err := h.svc.CreateWith(ctx, "u", CreateInput{Profile: "antigravity", Model: "m1", Effort: "high"})
	if err != nil || c.Model != "m1" || c.Effort != "high" {
		t.Fatalf("CreateWith = %+v, %v", c, err)
	}
	if _, _, err := h.svc.SendWith(ctx, "u", c.ID, SendInput{Message: "x", ClientMessageID: "c0", Model: "nope"}); !errors.Is(err, ErrOptionNotAllowed) {
		t.Errorf("SendWith bad model = %v", err)
	}
	tr, _, err := h.svc.SendWith(ctx, "u", c.ID, SendInput{Message: "x", ClientMessageID: "c1", Model: "m2"})
	if err != nil || tr.Model != "m2" || tr.Effort != "high" {
		t.Fatalf("SendWith = %+v, %v (want m2 and the conversation's effort)", tr, err)
	}
	h.settle(c.ID)
	_, reqs := pool.calls()
	if reqs[0].Model != "m2" || reqs[0].Effort != "high" || reqs[0].ExtraArgs != nil {
		t.Errorf("run request model=%q effort=%q extra=%q", reqs[0].Model, reqs[0].Effort, reqs[0].ExtraArgs)
	}
	opts := h.svc.Options()
	if len(opts) != 1 || len(opts[0].Models) != 2 || len(opts[0].Efforts) != 5 {
		t.Errorf("Options = %+v", opts)
	}
}

// S5.4: the turn runs on the principal's accounts, sticks to the previous one and reports it.
func TestTurnsLeaseAccountsAndStick(t *testing.T) {
	pool := &fakePool{script: []poolStep{ok("a1"), ok("a1")}}
	h := newHarness(t, &sandbox.StubRuntime{}, withPool(pool, false))
	c := h.create("alice")
	h.send("alice", c.ID, "one", "c1")
	h.settle(c.ID)
	if m := lastMeta(h, c.ID); m["account_id"] != "a1" {
		t.Errorf("terminal meta = %v, want account_id a1", m)
	}
	h.send("alice", c.ID, "two", "c2")
	h.settle(c.ID)
	opts, reqs := pool.calls()
	if opts[0].Prefer != "" || opts[1].Prefer != "a1" {
		t.Errorf("preferences = %q, %q; want none then a1", opts[0].Prefer, opts[1].Prefer)
	}
	if opts[0].Subject == nil || opts[0].Subject.UserID != "alice" {
		t.Errorf("subject = %+v", opts[0].Subject)
	}
	if reqs[1].ResumeSessionID != "s-a1" {
		t.Errorf("second turn resumes %q", reqs[1].ResumeSessionID)
	}
	if len(h.res.saved) != 0 {
		t.Error("the resolver must not save credentials when the pool owns them")
	}
}

type credResolver struct{ resolver }

func (r *credResolver) Resolve(ctx context.Context, p Principal, c Conversation) (run.Request, error) {
	req, err := r.resolver.Resolve(ctx, p, c)
	req.CredentialEnv = map[string]string{"X": "y"}
	return req, err
}

// S5.4 failure mapping.
func TestAccountFailures(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		step    poolStep
		failure string
		meta    map[string]string
	}{
		{"every account cooling", poolStep{err: &account.NoAccountError{Kind: account.KindQuota, RetryAfter: now.Add(90 * time.Second)}},
			"quota_exceeded", map[string]string{"retry_after_seconds": "90"}},
		{"no usable account", poolStep{err: &account.NoAccountError{Kind: account.KindAuth}}, "no_account", nil},
		{"write-back failed", poolStep{res: &run.Result{Success: true}, id: "a1", err: account.ErrCredentialWriteBack},
			"", map[string]string{"credentials_not_saved": "true", "account_id": "a1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := &fakePool{script: []poolStep{tc.step}}
			h := newHarness(t, &sandbox.StubRuntime{}, withPool(pool, false), func(c *Config) { c.Now = func() time.Time { return now } })
			c := h.create("u")
			h.send("u", c.ID, "x", "c1")
			h.settle(c.ID)
			m := lastMeta(h, c.ID)
			if m["failure"] != tc.failure {
				t.Errorf("failure = %q, want %q", m["failure"], tc.failure)
			}
			for k, v := range tc.meta {
				if m[k] != v {
					t.Errorf("meta[%s] = %q, want %q", k, m[k], v)
				}
			}
		})
	}

	t.Run("resolver credentials are refused", func(t *testing.T) {
		pool := &fakePool{script: []poolStep{ok("a1")}}
		h := newHarness(t, &sandbox.StubRuntime{}, withPool(pool, false))
		cr := &credResolver{resolver{workspace: t.TempDir()}}
		h.svc.cfg.Resolver = cr
		c := h.create("u")
		h.send("u", c.ID, "x", "c1")
		h.settle(c.ID)
		if m := lastMeta(h, c.ID); m["failure"] != string(FailRunFailed) {
			t.Errorf("meta = %v", m)
		}
		if opts, _ := pool.calls(); len(opts) != 0 {
			t.Error("the pool ran with resolver credentials")
		}
	})
}

// S5.5: retry only before any output, at most maxAccountRetries times.
func TestRetryBeforeOutput(t *testing.T) {
	quota := poolStep{res: &run.Result{QuotaExceeded: true}, id: "a1"}
	text := []stream.Event{{Kind: stream.KindAssistantText, Text: "partial"}}
	tests := []struct {
		name    string
		retry   bool
		script  []poolStep
		calls   int
		failure string
	}{
		{"retries on a quiet quota", true, []poolStep{quota, ok("a2")}, 2, ""},
		{"no retry when off", false, []poolStep{quota, ok("a2")}, 1, "quota_exceeded"},
		{"no retry after output", true, []poolStep{{res: &run.Result{QuotaExceeded: true}, id: "a1", events: text}, ok("a2")}, 1, "quota_exceeded"},
		{"bounded", true, []poolStep{quota}, maxAccountRetries + 1, "quota_exceeded"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := &fakePool{script: tc.script}
			h := newHarness(t, &sandbox.StubRuntime{}, withPool(pool, tc.retry))
			c := h.create("u")
			h.send("u", c.ID, "x", "c1")
			h.settle(c.ID)
			opts, _ := pool.calls()
			if len(opts) != tc.calls {
				t.Errorf("calls = %d, want %d", len(opts), tc.calls)
			}
			if len(opts) > 1 && opts[1].Prefer != "" {
				t.Errorf("a retry must drop the preference, got %q", opts[1].Prefer)
			}
			if m := lastMeta(h, c.ID); m["failure"] != tc.failure {
				t.Errorf("failure = %q, want %q", m["failure"], tc.failure)
			}
		})
	}
}
