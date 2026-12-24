package account_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/internal/diag"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// logRecords collects JSON records.
type logRecords struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logRecords) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logRecords) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func (l *logRecords) all(t *testing.T) []map[string]any {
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

// brief is what a test compares: level, state and the field that explains it.
func brief(recs []map[string]any) string {
	var out []string
	for _, r := range recs {
		s := fmt.Sprintf("%v %v", r["level"], r["state"])
		for _, k := range []string{"scope", "model", "group", "reason"} {
			if v, ok := r[k]; ok {
				s += fmt.Sprintf(" %v", v)
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// What a run does to a login is told once, with the login and the request it was for.
func TestARunTellsWhatItDidToTheLogin(t *testing.T) {
	const fresh = "MARK-REFRESHED"
	until := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	refreshed := map[string]string{loginName: fresh}
	notStopped := errors.Join(context.Canceled, sandbox.ErrNotStopped)
	for name, tt := range map[string]struct {
		res   *run.OneShotResult
		err   error
		store func(*rig) account.Store
		block func(context.Context)
		model string
		want  string
		cause string // in err
	}{
		"success": {res: &run.OneShotResult{Success: true}},
		"a limit of the model": {
			res:   &run.OneShotResult{ErrorKind: run.ErrorKindQuota, RetryAfter: until},
			model: "gpt-x", want: "WARN cooldown model gpt-x",
		},
		"a limit that models share": {
			res:   &run.OneShotResult{ErrorKind: run.ErrorKindQuota, RetryAfter: until, QuotaScope: cli.QuotaScopeGroup},
			model: "shared-1", want: "WARN cooldown group shared-1 shared",
		},
		"a limit of the login": {
			res:   &run.OneShotResult{ErrorKind: run.ErrorKindQuota, RetryAfter: until, QuotaScope: cli.QuotaScopeLogin},
			model: "gpt-x", want: "WARN cooldown login",
		},
		"a dead login":        {res: &run.OneShotResult{ErrorKind: run.ErrorKindAuth, AuthInvalidConfirmed: true}, want: "WARN quarantined auth_invalid"},
		"an unconfirmed one":  {res: &run.OneShotResult{ErrorKind: run.ErrorKindAuth}},
		"a refreshed login":   {res: &run.OneShotResult{Success: true, UpdatedCredentialFiles: refreshed}, want: "INFO refreshed"},
		"process not stopped": {res: &run.OneShotResult{}, err: notStopped, want: "WARN uncertain not_stopped"},
		"a refreshed login that cannot be stored": {
			res:   &run.OneShotResult{Success: true, UpdatedCredentialFiles: refreshed},
			store: func(r *rig) account.Store { return &brokenStore{Store: r.store, failSave: true} },
			want:  "ERROR uncertain refresh_not_stored", cause: "disk full",
		},
		"neither stored nor released": {
			res:   &run.OneShotResult{Success: true, UpdatedCredentialFiles: refreshed},
			store: func(r *rig) account.Store { return &brokenStore{Store: r.store, failSave: true, failRelease: true} },
			want:  "ERROR uncertain refresh_not_stored", cause: "store unreachable",
		},
		"an outcome that cannot be stored": {
			res:   &run.OneShotResult{ErrorKind: run.ErrorKindQuota, RetryAfter: until},
			store: func(r *rig) account.Store { return &brokenStore{Store: r.store, failRelease: true} },
			want:  "ERROR unknown not_released", cause: "store unreachable",
		},
		"a lost lease": {
			res:   &run.OneShotResult{},
			store: func(r *rig) account.Store { return &lossyStore{Store: r.store, failRenew: true} },
			block: func(ctx context.Context) { <-ctx.Done() },
			want:  "WARN uncertain lease_lost",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.addFile("oauth", "MARK-LENT")
			var log logRecords
			r.pool.Logger = log.logger()
			if tt.store != nil {
				r.pool.Store = tt.store(r)
			}
			r.pool.LeaseTTL = 200 * time.Millisecond
			r.pool.Runner = endingRunner{res: tt.res, err: tt.err, block: tt.block}
			ctx := diag.With(r.ctx, slog.String("request_id", "req-1"))
			lease, err := r.pool.Lease(ctx, account.AcquireRequest{Provider: "cli:codex", Model: tt.model})
			if err != nil {
				t.Fatal(err)
			}
			_, _ = r.pool.OneShotOn(ctx, lease, tt.model, run.OneShotRequest{Profile: codexProfile, Prompt: "MARK-PROMPT"})

			recs := log.all(t)
			if got := brief(recs); got != tt.want {
				t.Fatalf("records %q, want %q", got, tt.want)
			}
			for _, rec := range recs {
				if rec["msg"] != "account: state" || rec["account_id"] != "oauth" || rec["provider"] != "cli:codex" || rec["lease_id"] != lease.ID || rec["request_id"] != "req-1" {
					t.Errorf("record %v", rec)
				}
				if s, _ := rec["err"].(string); !strings.Contains(s, tt.cause) {
					t.Errorf("err %q, want %q", s, tt.cause)
				}
				if rec["state"] == "cooldown" && rec["until"] != until.Format(time.RFC3339) {
					t.Errorf("until %v", rec["until"])
				}
			}
			if strings.Contains(log.buf.String(), "MARK-") {
				t.Errorf("a login or a prompt is in the log: %s", log.buf.String())
			}
		})
	}
}

func (endingRunner) Adapter(string) cli.Adapter { return sharingCLI{} }

// endingRunner ends every one-shot call the same way.
type endingRunner struct {
	account.Runner
	res   *run.OneShotResult
	err   error
	block func(context.Context)
}

func (e endingRunner) OneShot(ctx context.Context, _ run.OneShotRequest) (*run.OneShotResult, error) {
	if e.block != nil {
		e.block(ctx)
	}
	return e.res, e.err
}

// An API key has no files that a lost process could spend, so it is not called uncertain.
func TestAKeyIsNotCalledUncertain(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1")
	var log logRecords
	r.pool.Logger = log.logger()
	r.pool.Runner = endingRunner{res: &run.OneShotResult{}, err: sandbox.ErrNotStopped}
	if _, err := r.oneShot(); !errors.Is(err, sandbox.ErrNotStopped) {
		t.Fatal(err)
	}
	if recs := log.all(t); len(recs) != 0 {
		t.Errorf("records %v", recs)
	}
}

// A call that had to wait for a login says how long, whether it got one or not.
func TestAWaitForALoginIsTold(t *testing.T) {
	for name, free := range map[string]bool{"until it is free": true, "until the deadline": false} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.addFile("oauth", "x")
			var log logRecords
			r.pool.Logger = log.logger()
			held, err := r.pool.Lease(r.ctx, account.AcquireRequest{Provider: "cli:codex"})
			if err != nil {
				t.Fatal(err)
			}
			waits := 0
			r.pool.Sleep = func(context.Context, time.Duration) error {
				waits++
				time.Sleep(3 * time.Millisecond)
				if waits < 3 {
					return nil
				}
				if !free {
					return context.DeadlineExceeded
				}
				return r.store.Release(r.ctx, "oauth", held.ID, held.Account.Revision, "", account.Outcome{})
			}
			if _, err := r.oneShot(); err != nil {
				t.Fatal(err)
			}
			recs := log.all(t)
			if len(recs) != 1 || recs[0]["msg"] != "account: waited" {
				t.Fatalf("records %v", recs)
			}
			ms, _ := recs[0]["lease_wait_ms"].(float64)
			_, got := recs[0]["account_id"]
			if ms < 9 || got != free || recs[0]["leased"] != free {
				t.Errorf("record %v", recs[0])
			}
		})
	}
	t.Run("not at all", func(t *testing.T) {
		r := newRig(t)
		r.addFile("oauth", "x")
		var log logRecords
		r.pool.Logger = log.logger()
		if _, err := r.oneShot(); err != nil {
			t.Fatal(err)
		}
		if recs := log.all(t); len(recs) != 0 {
			t.Errorf("records %v", recs)
		}
	})
}

// A check can quarantine or lose a login as a run can.
func TestACheckTellsWhatItDidToTheLogin(t *testing.T) {
	for name, tt := range map[string]struct {
		res   run.CheckResult
		store func(*rig) account.Store
		want  string
	}{
		"ok":        {res: run.CheckResult{Checked: true}},
		"dead":      {res: run.CheckResult{Checked: true, ExitCode: 1, AuthInvalid: true, AuthInvalidConfirmed: true}, want: "WARN quarantined auth_invalid"},
		"refreshed": {res: run.CheckResult{Checked: true, UpdatedCredentialFiles: map[string]string{loginName: "MARK-REFRESHED"}}, want: "INFO refreshed"},
		"refreshed and not stored": {
			res:   run.CheckResult{Checked: true, UpdatedCredentialFiles: map[string]string{loginName: "MARK-REFRESHED"}},
			store: func(r *rig) account.Store { return &brokenStore{Store: r.store, failSave: true} },
			want:  "ERROR uncertain refresh_not_stored",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.addFile("oauth", "MARK-LENT")
			var s account.Store = r.store
			if tt.store != nil {
				s = tt.store(r)
			}
			var log logRecords
			_, _ = account.Check(r.ctx, s, checkRunner{tt.res}, account.CheckRequest{AccountID: "oauth", Profile: "openai_codex", Logger: log.logger()})
			if got := brief(log.all(t)); got != tt.want {
				t.Errorf("records %q, want %q", got, tt.want)
			}
			if strings.Contains(log.buf.String(), "MARK-") {
				t.Errorf("a login is in the log: %s", log.buf.String())
			}
		})
	}
}

type checkRunner struct{ res run.CheckResult }

func (c checkRunner) Check(context.Context, run.Request) (*run.CheckResult, error) {
	return &c.res, nil
}

// failingDiscard keeps login files that it cannot delete.
type failingDiscard struct{ endingRunner }

func (failingDiscard) Discard(context.Context, string) error { return errors.New("read-only disk") }

// The library is silent unless it is given a logger; slog.Default is the host's.
func TestThePoolNeverUsesTheDefaultLogger(t *testing.T) {
	var std, own logRecords
	old := slog.Default()
	slog.SetDefault(std.logger())
	t.Cleanup(func() { slog.SetDefault(old) })
	for _, logger := range []*slog.Logger{nil, own.logger()} {
		r := newRig(t)
		r.addFile("oauth", "x")
		r.pool.Logger = logger
		r.pool.Runner = failingDiscard{endingRunner{res: &run.OneShotResult{Success: true, UpdatedCredentialFiles: map[string]string{loginName: "y"}}}}
		if _, err := r.oneShot(); err != nil {
			t.Fatal(err)
		}
	}
	if s := std.buf.String(); s != "" {
		t.Errorf("slog.Default got %s", s)
	}
	recs := own.all(t)
	if len(recs) != 2 || recs[1]["err"] != "read-only disk" {
		t.Errorf("records %v", recs)
	}
}
