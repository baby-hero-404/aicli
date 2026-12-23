package dispatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
)

// logged makes f's dispatcher log, and returns the records so far.
func (f *fixture) logged() func() []map[string]any {
	var buf bytes.Buffer
	f.d.Logger = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return func() []map[string]any {
		f.Helper()
		var out []map[string]any
		for line := range strings.Lines(buf.String()) {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				f.Fatal(err)
			}
			out = append(out, rec)
		}
		return out
	}
}

// slow makes an answer take a second of the fixture's time.
func (f *fixture) slow(a answer) answer {
	return func() (*run.OneShotResult, error) {
		f.mu.Lock()
		f.now = f.now.Add(time.Second)
		f.mu.Unlock()
		return a()
	}
}

func brief(attempts []Attempt) string {
	var out []string
	for _, a := range attempts {
		out = append(out, fmt.Sprintf("%s/%s:%s=%s", a.Provider, a.Model, a.Login.AccountID, a.Reason))
	}
	return strings.Join(out, " ")
}

func briefRecords(recs []map[string]any) string {
	var out []string
	for _, r := range recs {
		reason, _ := r["reason"].(string)
		switch r["msg"] {
		case "dispatch: attempt":
			out = append(out, fmt.Sprintf("%v:%v/%v:%v=%s", r["attempt"], r["provider"], r["model"], r["account_id"], reason))
		case "dispatch: passed over":
			out = append(out, fmt.Sprintf("-%v=%s", r["provider"], reason))
		default:
			out = append(out, fmt.Sprint(r["msg"]))
		}
	}
	return strings.Join(out, " ")
}

func TestAttempts(t *testing.T) {
	broken := func() (*run.OneShotResult, error) { return nil, errors.New("the daemon is gone") }
	for _, tt := range []struct {
		name            string
		x, c            answer
		before          func(*fixture)
		kind            routing.Kind
		attempts, inLog string
	}{
		{name: "the first answers", attempts: "codex/brook:x=", inLog: "1:codex/brook:x="},
		{
			name: "quota, then an answer", x: quota,
			attempts: "codex/brook:x=quota_exhausted claude/spring:c=", inLog: "1:codex/brook:x=quota_exhausted 2:claude/spring:c=",
		},
		{
			name: "every candidate fails", x: quota, c: dead, kind: routing.KindQuotaExhausted,
			attempts: "codex/brook:x=quota_exhausted claude/spring:c=auth_failed",
			inLog:    "1:codex/brook:x=quota_exhausted 2:claude/spring:c=auth_failed",
		},
		{
			name: "a failure ends the call", x: broken, kind: routing.KindCLIFailed,
			attempts: "codex/brook:x=cli_failed", inLog: "1:codex/brook:x=cli_failed",
		},
		{
			name: "busy", before: func(f *fixture) { f.hold("x") },
			attempts: "claude/spring:c=", inLog: "-codex=busy 1:claude/spring:c=",
		},
		{
			name: "a login that rests", before: func(f *fixture) {
				f.cli.answers["x"] = loginQuota
				if _, _, err := f.ask(f.Context()); err != nil {
					f.Fatal(err)
				}
			},
			attempts: "claude/spring:c=", inLog: "-codex=quota_exhausted 1:claude/spring:c=",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, map[string]answer{})
			if tt.x != nil {
				f.cli.answers["x"] = f.slow(tt.x)
			}
			if tt.c != nil {
				f.cli.answers["c"] = f.slow(tt.c)
			}
			f.login("codex", "x", "brook:medium")
			f.login("claude", "c", "spring:medium")
			if tt.before != nil {
				tt.before(f)
			}
			records := f.logged()
			_, route, err := f.ask(t.Context())
			if routing.KindOf(err) != tt.kind {
				t.Errorf("err = %v", err)
			}
			if got := brief(route.Attempts); got != tt.attempts || route.Dispatches != len(route.Attempts) {
				t.Errorf("attempts = %s (%d dispatches)\nwant       %s", got, route.Dispatches, tt.attempts)
			}
			if got := briefRecords(records()); got != tt.inLog {
				t.Errorf("log  = %s\nwant   %s", got, tt.inLog)
			}
		})
	}
}

func TestAttemptRecord(t *testing.T) {
	f := newFixture(t, map[string]answer{})
	f.cli.answers["x"] = f.slow(func() (*run.OneShotResult, error) { return nil, errors.New("the daemon is gone") })
	f.login("codex", "x", "brook:medium")
	release := f.hold("x")
	f.onWait = func(waited time.Duration) {
		if waited >= 2*time.Second && release != nil {
			release()
			release = nil
		}
	}
	records := f.logged()
	_, route, _ := f.ask(t.Context())
	if len(route.Attempts) != 1 || route.Attempts[0].Elapsed != time.Second || !route.Attempts[0].Started.Equal(start.Add(f.waited)) {
		t.Fatalf("attempts = %+v after %v", route.Attempts, f.waited)
	}
	recs := records()
	if len(recs) != 1 {
		t.Fatalf("records %v", recs)
	}
	r := recs[0]
	if r["level"] != "WARN" || r["cli_version"] != "1.0.0" || r["duration_ms"] != 1000.0 || r["lease_wait_ms"] != float64(f.waited.Milliseconds()) ||
		r["lease_id"] != f.cli.reqs[0].LeaseID || r["detail"] != "the CLI could not run" || r["err"] != "the daemon is gone" {
		t.Errorf("record %v", r)
	}
}

// What a job needs is prepared on the lease. If that fails, no CLI was started.
func TestAJobThatWasNotStartedIsNoAttempt(t *testing.T) {
	f := newFixture(t, nil)
	f.login("codex", "x", "brook:medium")
	records := f.logged()
	_, route, err := f.d.Job(t.Context(), f.call(), func(routing.Candidate, account.Account) (run.Request, error) {
		return run.Request{}, routing.Fail(routing.KindForbidden, "no")
	})
	if routing.KindOf(err) != routing.KindForbidden || route.Dispatches != 0 || len(route.Attempts) != 0 || len(records()) != 0 {
		t.Errorf("err %v, %d dispatches, attempts %v, records %v", err, route.Dispatches, route.Attempts, records())
	}
	if n := f.account("x").ActiveLeases; n != 0 {
		t.Errorf("%d leases left", n)
	}
}

func TestAJobIsOneAttempt(t *testing.T) {
	f := newFixture(t, nil)
	f.login("codex", "x", "brook:medium")
	f.cli.job = func(run.Request) (*run.Result, error) { return &run.Result{QuotaExceeded: true}, nil }
	records := f.logged()
	_, route, _ := f.d.Job(t.Context(), f.call(), func(routing.Candidate, account.Account) (run.Request, error) { return run.Request{}, nil })
	if got := brief(route.Attempts); got != "codex/brook:x=quota_exhausted" {
		t.Errorf("attempts = %s", got)
	}
	if got := briefRecords(records()); got != "1:codex/brook:x=quota_exhausted" {
		t.Errorf("log = %s", got)
	}
}
