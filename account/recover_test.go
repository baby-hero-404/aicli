package account_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/account/storetest"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

const loginName = ".codex/auth.json"

// crashSite is a RecoveryRunner over the remains of one crashed run. It logs the calls it gets.
type crashSite struct {
	holder     sandbox.Holder
	files      map[string]string
	reclaimErr error
	check      *run.CheckResult
	checkErr   error
	calls      []string
	checked    run.Request
}

func (c *crashSite) Holder(context.Context) (sandbox.Holder, error) { return c.holder, nil }

func (c *crashSite) Reclaim(_ context.Context, lease string) (map[string]string, error) {
	c.calls = append(c.calls, "reclaim "+lease)
	return c.files, c.reclaimErr
}

func (c *crashSite) Discard(_ context.Context, lease string) error {
	c.calls = append(c.calls, "discard "+lease)
	return nil
}

func (c *crashSite) Check(_ context.Context, req run.Request) (*run.CheckResult, error) {
	c.calls = append(c.calls, "check")
	c.checked = req
	return c.check, c.checkErr
}

type recoverRig struct {
	store *accountmock.Store
	site  *crashSite
	rec   *account.Recoverer
	lease string
	logs  *bytes.Buffer
}

// newRecoverRig has account "a" lent to a run that died at the site's holder.
func newRecoverRig(t *testing.T) *recoverRig {
	t.Helper()
	ctx, clock := context.Background(), storetest.NewClock()
	r := &recoverRig{store: accountmock.New(clock.Now), logs: &bytes.Buffer{}, site: &crashSite{
		holder: sandbox.Holder{Machine: "m", Runtime: "r"}, files: map[string]string{loginName: "old"}, check: &run.CheckResult{Checked: true},
	}}
	acc := account.Account{ID: "a", Provider: "cli:codex", Profile: "openai_codex"}
	if _, err := r.store.Put(ctx, acc, &account.Credentials{Files: map[string][]byte{loginName: []byte("old")}}, account.PutCreate); err != nil {
		t.Fatal(err)
	}
	l, err := r.store.Acquire(ctx, account.AcquireRequest{Provider: "cli:codex", Holder: r.site.holder})
	if err != nil {
		t.Fatal(err)
	}
	r.lease = l.ID
	clock.Advance(time.Hour)
	r.rec = &account.Recoverer{
		Store: r.store, Runner: r.site, Settle: time.Millisecond, Logger: slog.New(slog.NewTextHandler(r.logs, nil)),
		CheckBase: func(context.Context) (run.Request, func(), error) {
			return run.Request{Workspace: "/ws"}, func() { r.site.calls = append(r.site.calls, "cleanup") }, nil
		},
	}
	return r
}

func (r *recoverRig) state(t *testing.T) (account.Account, string) {
	t.Helper()
	a, creds, err := r.store.Get(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if a.ActiveLeases != 0 {
		t.Errorf("the recovery kept its lease: %+v", a)
	}
	return a, string(creds.Files[loginName])
}

func TestRecoverLogins(t *testing.T) {
	timeout := errors.New("no network")
	tests := []struct {
		name   string
		proven bool
		setup  func(*crashSite)
		// recovered is the wanted count; err says that the pass reports an error and is tried again.
		recovered   int
		err         bool
		stored      string
		authInvalid bool
		calls       string // LEASE stands for the crashed run
		retry       bool
	}{
		{"unchanged files, check passes", true, func(*crashSite) {}, 1, false, "old", false, "reclaim LEASE,discard LEASE,check,cleanup", false},
		{"rotated token is stored before the check", true, func(s *crashSite) { s.files = map[string]string{loginName: "rotated", ".codex/other": "x"} },
			1, false, "rotated", false, "reclaim LEASE,discard LEASE,check,cleanup", false},
		{"the check itself refreshes", true, func(s *crashSite) { s.check.UpdatedCredentialFiles = map[string]string{loginName: "newest"} },
			1, false, "newest", false, "reclaim LEASE,discard LEASE,check,discard CHECK,cleanup", false},
		{"check not proven", false, func(s *crashSite) { s.files[loginName] = "rotated" }, 0, false, "rotated", false, "reclaim LEASE,discard LEASE", false},
		{"old process still runs", true, func(s *crashSite) { s.reclaimErr = sandbox.ErrNotStopped }, 0, true, "old", false, "reclaim LEASE", true},
		{"files did not survive", true, func(s *crashSite) { s.files = nil }, 0, false, "old", false, "reclaim LEASE", false},
		{"file cut off while written", true, func(s *crashSite) { s.files[loginName] = "" }, 1, false, "old", false, "reclaim LEASE,discard LEASE,check,cleanup", false},
		{"token is dead", true, func(s *crashSite) { s.check.AuthInvalid, s.check.AuthInvalidConfirmed = true, true },
			0, true, "old", true, "reclaim LEASE,discard LEASE,check,cleanup", false},
		{"check inconclusive", true, func(s *crashSite) { s.check, s.checkErr = nil, timeout }, 0, true, "old", false, "reclaim LEASE,discard LEASE,check,cleanup", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRecoverRig(t)
			tt.setup(r.site)
			if tt.proven {
				r.rec.SetProvenCheck()
			}
			n, err := r.rec.RecoverLogins(context.Background())
			if n != tt.recovered || (err != nil) != tt.err {
				t.Errorf("RecoverLogins = %d, %v, want %d, error %v", n, err, tt.recovered, tt.err)
			}
			a, stored := r.state(t)
			if a.Uncertain != (tt.recovered == 0) || a.AuthInvalid != tt.authInvalid || stored != tt.stored {
				t.Errorf("account = %+v with %q", a, stored)
			}
			calls := strings.ReplaceAll(strings.Join(r.site.calls, ","), r.lease, "LEASE")
			if got := strings.ReplaceAll(calls, r.site.checked.LeaseID, "CHECK"); got != tt.calls && calls != tt.calls {
				t.Errorf("calls = %s, want %s", got, tt.calls)
			}
			if strings.Contains(r.logs.String(), "rotated") {
				t.Errorf("the log holds the login:\n%s", r.logs)
			}
			// A second pass repeats only what can still succeed.
			before := len(r.site.calls)
			_, _ = r.rec.RecoverLogins(context.Background())
			if again := slices.Contains(r.site.calls[before:], "check") || slices.Contains(r.site.calls[before:], "reclaim "+r.lease); again != tt.retry {
				t.Errorf("second pass did %v, want a retry: %v", r.site.calls[before:], tt.retry)
			}
		})
	}
}

func TestRecoverLogins_ChecksTheStoredLoginUnderItsOwnLease(t *testing.T) {
	r := newRecoverRig(t)
	r.rec.SetProvenCheck()
	r.site.files[loginName] = "rotated"
	if n, err := r.rec.RecoverLogins(context.Background()); n != 1 || err != nil {
		t.Fatalf("RecoverLogins = %d, %v", n, err)
	}
	req := r.site.checked
	if req.CredentialFiles[loginName] != "rotated" || req.LeaseID == "" || req.LeaseID == r.lease || req.Workspace != "/ws" {
		t.Errorf("check request = %+v", req)
	}
}

func TestRecoverLogins_LeavesOthersAlone(t *testing.T) {
	t.Run("another machine", func(t *testing.T) {
		r := newRecoverRig(t)
		r.site.holder.Machine = "other"
		if n, err := r.rec.RecoverLogins(context.Background()); n != 0 || err != nil || len(r.site.calls) != 0 {
			t.Errorf("RecoverLogins = %d, %v, calls %v", n, err, r.site.calls)
		}
	})
	t.Run("a worker that comes back while the recovery waits", func(t *testing.T) {
		r := newRecoverRig(t)
		r.rec.Settle = 100 * time.Millisecond
		time.AfterFunc(20*time.Millisecond, func() { _, _ = r.store.Renew(context.Background(), "a", r.lease, time.Hour) })
		if n, err := r.rec.RecoverLogins(context.Background()); n != 0 || err != nil || len(r.site.calls) != 0 {
			t.Errorf("RecoverLogins = %d, %v, calls %v", n, err, r.site.calls)
		}
	})
	t.Run("a runtime that cannot reclaim", func(t *testing.T) {
		r := newRecoverRig(t)
		r.rec.Runner = &run.Runner{Runtime: &sandbox.StubRuntime{}}
		if _, err := r.rec.RecoverLogins(context.Background()); !errors.Is(err, sandbox.ErrCannotReclaim) {
			t.Errorf("err = %v, want ErrCannotReclaim", err)
		}
	})
}

// placedRunner is a fakeRunner that can say where it runs things.
type placedRunner struct {
	*fakeRunner
	holder sandbox.Holder
}

func (p placedRunner) Holder(context.Context) (sandbox.Holder, error) { return p.holder, nil }

func TestPoolRecordsWhereARunIs(t *testing.T) {
	r := newRig(t)
	h := sandbox.Holder{Machine: "m", Runtime: "r"}
	r.pool.Runner = placedRunner{r.run, h}
	r.addFile("oauth", "old")
	r.run.block = func(context.Context) {
		// While the run holds the login its lease must already say where it is.
		if _, err := r.store.ClaimRecovery(r.ctx, "oauth", h, time.Minute); !errors.Is(err, account.ErrNotUncertain) {
			t.Errorf("claim of a live run err = %v", err)
		}
	}
	r.pool.Store = &lossyStore{Store: r.store, failSave: true}
	r.run.runRes[""] = &run.Result{Success: true, UpdatedCredentialFiles: map[string]string{loginName: "new"}}
	if _, _, err := r.pool.Run(r.ctx, baseRequest(t), ""); !errors.Is(err, account.ErrCredentialWriteBack) {
		t.Fatal(err)
	}
	rec, err := r.store.ClaimRecovery(r.ctx, "oauth", h, time.Minute)
	if err != nil || len(rec.Runs) != 1 || rec.Runs[0] != r.run.gotReqs[0].LeaseID {
		t.Errorf("recovery = %+v, %v, want the run %q", rec, err, r.run.gotReqs[0].LeaseID)
	}
}
