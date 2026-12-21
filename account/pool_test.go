package account_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/run"
)

const (
	codexProfile  = "openai_codex_notools"
	claudeProfile = "claude_code_notools"
)

// fakeRunner answers by the API key it was given, so a test says what each account does.
type fakeRunner struct {
	mu       sync.Mutex
	oneShot  map[string]*run.OneShotResult // key -> result (default: success)
	runRes   map[string]*run.Result
	block    func(ctx context.Context)
	calls    []string
	gotFiles []map[string]string
	gotReqs  []run.Request
}

func (f *fakeRunner) key(env map[string]string) string {
	for _, v := range env {
		return v
	}
	return ""
}

func (f *fakeRunner) OneShot(ctx context.Context, req run.OneShotRequest) (*run.OneShotResult, error) {
	f.mu.Lock()
	k := f.key(req.CredentialEnv)
	f.calls = append(f.calls, k)
	res := f.oneShot[k]
	block := f.block
	f.mu.Unlock()
	if block != nil {
		block(ctx)
		if ctx.Err() != nil {
			return &run.OneShotResult{ErrorKind: run.ErrorKindTimeout, SafeError: "cancelled"}, ctx.Err()
		}
	}
	if res == nil {
		res = &run.OneShotResult{Success: true, FinalMessage: "ok " + k}
	}
	return res, nil
}

func (f *fakeRunner) Run(ctx context.Context, req run.Request) (*run.Result, error) {
	f.mu.Lock()
	k := f.key(req.CredentialEnv)
	f.calls = append(f.calls, k)
	f.gotFiles = append(f.gotFiles, req.CredentialFiles)
	f.gotReqs = append(f.gotReqs, req)
	res := f.runRes[k]
	block := f.block
	f.mu.Unlock()
	if block != nil {
		block(ctx)
	}
	if res == nil {
		res = &run.Result{Success: true}
	}
	return res, nil
}

func (f *fakeRunner) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type rig struct {
	t     *testing.T
	store *accountmock.Store
	pool  *account.Pool
	run   *fakeRunner
	ctx   context.Context
}

func newRig(t *testing.T, targets ...account.Target) *rig {
	t.Helper()
	store := accountmock.New(nil)
	fr := &fakeRunner{oneShot: map[string]*run.OneShotResult{}, runRes: map[string]*run.Result{}}
	if len(targets) == 0 {
		targets = []account.Target{{Profile: codexProfile}}
	}
	return &rig{t: t, store: store, run: fr, ctx: context.Background(), pool: &account.Pool{
		Store: store, Runner: fr, Targets: targets,
		// Waiting is made quick: a few milliseconds, still ending with the context.
		Sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Millisecond):
				return nil
			}
		},
	}}
}

func (r *rig) addKey(id, provider, key string, mutate ...func(*account.Account)) {
	r.t.Helper()
	acc := account.Account{ID: id, Provider: provider, Profile: codexProfile}
	for _, m := range mutate {
		m(&acc)
	}
	if _, err := r.store.Put(r.ctx, acc, &account.Credentials{Env: map[string]string{"CODEX_API_KEY": key}}, account.PutCreate); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) addFile(id, content string) {
	r.t.Helper()
	acc := account.Account{ID: id, Provider: "cli:codex", Profile: codexProfile}
	if _, err := r.store.Put(r.ctx, acc, &account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte(content)}}, account.PutCreate); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) account(id string) account.Account {
	r.t.Helper()
	a, _, err := r.store.Get(r.ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

func (r *rig) oneShot() (*run.OneShotResult, error) {
	return r.pool.OneShot(r.ctx, account.OneShotRequest{Prompt: "hi", Timeout: 2 * time.Second})
}

func prio(n int) func(*account.Account) { return func(a *account.Account) { a.Priority = n } }

func TestOneShot_QuotaFailsOverAndRecordsTheCooldown(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1", prio(1))
	r.addKey("b", "cli:codex", "k2", prio(2))
	reset := time.Now().Add(2 * time.Hour)
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, SafeError: "limit", RetryAfter: reset}

	res, err := r.oneShot()
	if err != nil || !res.Success || res.FinalMessage != "ok k2" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if got := r.run.callList(); len(got) != 2 || got[0] != "k1" || got[1] != "k2" {
		t.Errorf("calls = %v", got)
	}
	if got := r.account("a").CooldownUntil; !got.Equal(reset) {
		t.Errorf("cooldown = %v, want the reset time the CLI reported %v", got, reset)
	}
	if r.account("a").ActiveLeases != 0 || r.account("b").ActiveLeases != 0 {
		t.Error("a lease was left open")
	}
}

func TestOneShot_QuotaWithoutResetUsesTheDefaultCooldown(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1")
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	r.pool.Now = func() time.Time { return now }
	r.store.Now = r.pool.Now
	r.pool.DefaultCooldown = 7 * time.Minute
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, SafeError: "limit"}
	res, err := r.oneShot()
	if err != nil || res.ErrorKind != run.ErrorKindQuota {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if got := r.account("a").CooldownUntil; !got.Equal(now.Add(7 * time.Minute)) {
		t.Errorf("cooldown = %v", got)
	}
}

func TestOneShot_QuotaCooldownIsPerModelWhenTheTargetNamesOne(t *testing.T) {
	r := newRig(t, account.Target{Profile: codexProfile, Model: "m1"})
	r.addKey("a", "cli:codex", "k1")
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, SafeError: "limit"}
	if _, err := r.oneShot(); err != nil {
		t.Fatal(err)
	}
	a := r.account("a")
	if !a.CooldownUntil.IsZero() || a.ModelCooldowns["m1"].IsZero() {
		t.Errorf("account = %+v, want only the model m1 cooling down", a)
	}
}

func TestOneShot_ConfirmedAuthQuarantinesAndFailsOver(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1", prio(1))
	r.addKey("b", "cli:codex", "k2", prio(2))
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindAuth, SafeError: "auth", AuthInvalidConfirmed: true}
	res, err := r.oneShot()
	if err != nil || !res.Success {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if !r.account("a").AuthInvalid || r.account("b").AuthInvalid {
		t.Error("only the account with the dead login is quarantined")
	}
}

func TestOneShot_UnconfirmedAuthIsNotRetriedNorQuarantined(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1", prio(1))
	r.addKey("b", "cli:codex", "k2", prio(2))
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindAuth, SafeError: "maybe auth"}
	res, err := r.oneShot()
	if err != nil || res.ErrorKind != run.ErrorKindAuth {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if r.account("a").AuthInvalid || len(r.run.callList()) != 1 {
		t.Errorf("calls = %v, a = %+v", r.run.callList(), r.account("a"))
	}
}

func TestOneShot_DoesNotRetryOtherFailures(t *testing.T) {
	for name, res := range map[string]*run.OneShotResult{
		"timeout": {ErrorKind: run.ErrorKindTimeout, SafeError: "timed out"},
		"error":   {ErrorKind: run.ErrorKindError, SafeError: "boom"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.addKey("a", "cli:codex", "k1", prio(1))
			r.addKey("b", "cli:codex", "k2", prio(2))
			r.run.oneShot["k1"] = res
			got, err := r.oneShot()
			if err != nil || got.ErrorKind != res.ErrorKind || len(r.run.callList()) != 1 {
				t.Errorf("res = %+v, err = %v, calls = %v", got, err, r.run.callList())
			}
		})
	}
}

func TestOneShot_ExhaustionPrecedence(t *testing.T) {
	t.Run("quota beats auth and reports the earliest reset", func(t *testing.T) {
		r := newRig(t)
		r.addKey("cool", "cli:codex", "k1", prio(1))
		r.addKey("dead", "cli:codex", "k2", prio(2))
		reset := time.Now().Add(time.Hour)
		r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, SafeError: "q", RetryAfter: reset}
		r.run.oneShot["k2"] = &run.OneShotResult{ErrorKind: run.ErrorKindAuth, SafeError: "a", AuthInvalidConfirmed: true}
		res, err := r.oneShot()
		if err != nil || res.ErrorKind != run.ErrorKindQuota || !res.RetryAfter.Equal(reset) {
			t.Errorf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("no matching account is auth", func(t *testing.T) {
		r := newRig(t)
		r.addKey("other", "cli:claude", "k1")
		res, err := r.oneShot()
		if err != nil || res.ErrorKind != run.ErrorKindAuth || len(r.run.callList()) != 0 {
			t.Errorf("res = %+v, err = %v", res, err)
		}
	})
	t.Run("a model no account allows is auth", func(t *testing.T) {
		r := newRig(t, account.Target{Profile: codexProfile, Model: "m9"})
		r.addKey("a", "cli:codex", "k1", func(a *account.Account) { a.Models = []string{"m1"} })
		if res, _ := r.oneShot(); res.ErrorKind != run.ErrorKindAuth {
			t.Errorf("res = %+v", res)
		}
	})
}

func TestOneShot_BusyTargetOneDoesNotBlockTargetTwo(t *testing.T) {
	r := newRig(t, account.Target{Profile: codexProfile}, account.Target{Profile: claudeProfile})
	r.addFile("oauth", "login") // the only account of target 1, and it is in use
	r.addKey("claude", "cli:claude", "ck")
	held, err := r.store.Acquire(r.ctx, account.AcquireRequest{Provider: "cli:codex", LeaseTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	_ = held
	res, err := r.oneShot()
	if err != nil || !res.Success || res.FinalMessage != "ok ck" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestOneShot_WaitsForABusyAccountUntilItIsFree(t *testing.T) {
	r := newRig(t)
	r.addFile("oauth", "login")
	held, err := r.store.Acquire(r.ctx, account.AcquireRequest{Provider: "cli:codex", LeaseTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	r.pool.Sleep = func(ctx context.Context, d time.Duration) error {
		once.Do(func() {
			_ = r.store.Release(r.ctx, "oauth", held.ID, held.Account.Revision, "", account.Outcome{Success: true})
		})
		return ctx.Err()
	}
	res, err := r.oneShot()
	if err != nil || !res.Success {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestOneShot_AllBusyEndsWithTimeoutWhenTheDeadlinePasses(t *testing.T) {
	r := newRig(t)
	r.addFile("oauth", "login")
	if _, err := r.store.Acquire(r.ctx, account.AcquireRequest{Provider: "cli:codex", LeaseTTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	res, err := r.pool.OneShot(r.ctx, account.OneShotRequest{Prompt: "hi", Timeout: 60 * time.Millisecond})
	if err != nil || res.ErrorKind != run.ErrorKindTimeout || len(r.run.callList()) != 0 {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestOneShot_CancelIsReturnedAsAnError(t *testing.T) {
	r := newRig(t)
	r.addFile("oauth", "login")
	if _, err := r.store.Acquire(r.ctx, account.AcquireRequest{Provider: "cli:codex", LeaseTTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(r.ctx)
	cancel()
	res, err := r.pool.OneShot(ctx, account.OneShotRequest{Prompt: "hi"})
	if !errors.Is(err, context.Canceled) || res == nil || res.ErrorKind != run.ErrorKindTimeout {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestOneShot_NoTargetsIsInvalid(t *testing.T) {
	r := newRig(t)
	r.pool.Targets = nil
	if _, err := r.oneShot(); !errors.Is(err, run.ErrInvalidRequest) {
		t.Errorf("err = %v", err)
	}
	r.pool.Targets = []account.Target{{Profile: "no_such_profile"}}
	if _, err := r.oneShot(); !errors.Is(err, run.ErrInvalidRequest) {
		t.Errorf("unknown profile err = %v", err)
	}
}

// A lease that cannot be renewed stops the run, saves nothing and never fails over.
type lossyStore struct {
	*accountmock.Store
	failRenew bool
	failSave  bool
	mu        sync.Mutex
	saved     int
}

func (s *lossyStore) Renew(ctx context.Context, id, lease string, ttl time.Duration) (time.Time, error) {
	if s.failRenew {
		return time.Time{}, account.ErrLeaseLost
	}
	return s.Store.Renew(ctx, id, lease, ttl)
}

func (s *lossyStore) SaveCredentials(ctx context.Context, id, lease string, rev uint64, c account.Credentials) (uint64, error) {
	s.mu.Lock()
	s.saved++
	s.mu.Unlock()
	if s.failSave {
		return 0, errors.New("disk full")
	}
	return s.Store.SaveCredentials(ctx, id, lease, rev, c)
}

func TestLeaseLostMidRunStopsTheCLIAndDoesNotFailOver(t *testing.T) {
	r := newRig(t)
	ls := &lossyStore{Store: r.store, failRenew: true}
	r.pool.Store, r.pool.LeaseTTL = ls, 40*time.Millisecond
	r.addKey("a", "cli:codex", "k1", prio(1))
	r.addKey("b", "cli:codex", "k2", prio(2))
	r.run.block = func(ctx context.Context) { <-ctx.Done() }
	r.run.oneShot["k1"] = &run.OneShotResult{Success: true, UpdatedCredentialFiles: map[string]string{".codex/auth.json": "x"}}
	res, err := r.oneShot()
	if !errors.Is(err, account.ErrLeaseLost) || res == nil || res.ErrorKind != run.ErrorKindError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(r.run.callList()) != 1 || ls.saved != 0 {
		t.Errorf("calls = %v, saves = %d", r.run.callList(), ls.saved)
	}
}

func TestTheLeaseIsRenewedWhileTheCLIRuns(t *testing.T) {
	r := newRig(t)
	cs := &countingStore{Store: r.store}
	r.pool.Store, r.pool.LeaseTTL = cs, 80*time.Millisecond
	r.addFile("oauth", "login")
	r.run.block = func(ctx context.Context) {
		// Wait for renewals themselves, not for wall-clock time.
		deadline := time.Now().Add(5 * time.Second)
		for cs.renews.Load() < 3 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if res, err := r.oneShot(); err != nil || !res.Success {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if n := cs.renews.Load(); n < 3 {
		t.Errorf("%d renewals, want at least 3", n)
	}
}

type countingStore struct {
	*accountmock.Store
	renews atomic.Int32
}

func (s *countingStore) Renew(ctx context.Context, id, lease string, ttl time.Duration) (time.Time, error) {
	s.renews.Add(1)
	return s.Store.Renew(ctx, id, lease, ttl)
}

func TestRefreshedLoginIsSaved(t *testing.T) {
	r := newRig(t)
	r.addFile("oauth", "old")
	r.run.oneShot[""] = &run.OneShotResult{Success: true, FinalMessage: "ok", UpdatedCredentialFiles: map[string]string{".codex/auth.json": "refreshed"}}
	if res, err := r.oneShot(); err != nil || !res.Success {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	acc, creds, _ := r.store.Get(r.ctx, "oauth")
	if string(creds.Files[".codex/auth.json"]) != "refreshed" || acc.Revision != 2 || acc.AuthInvalid || acc.ActiveLeases != 0 {
		t.Errorf("account = %+v, creds = %+v", acc, creds)
	}
}

func TestFailedWriteBackQuarantinesAndIsReported(t *testing.T) {
	r := newRig(t)
	ls := &lossyStore{Store: r.store, failSave: true}
	r.pool.Store = ls
	r.addFile("oauth", "old")
	r.run.oneShot[""] = &run.OneShotResult{Success: true, FinalMessage: "ok", UpdatedCredentialFiles: map[string]string{".codex/auth.json": "refreshed"}}
	_, err := r.oneShot()
	if !errors.Is(err, account.ErrCredentialWriteBack) {
		t.Fatalf("err = %v, want ErrCredentialWriteBack", err)
	}
	if a := r.account("oauth"); !a.AuthInvalid || a.ActiveLeases != 0 {
		t.Errorf("account = %+v, want quarantined with its lease released", a)
	}
}

func baseRequest(t *testing.T) run.Request {
	return run.Request{Profile: "openai_codex", Command: "codex", Args: []string{"exec", "-"}, Prompt: "p", Workspace: t.TempDir(), PromptViaStdin: true}
}

func TestRun_UsesTheAccountsLoginAndRecordsQuotaWithoutReplay(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1", prio(1))
	r.addKey("b", "cli:codex", "k2", prio(2))
	r.run.runRes["k1"] = &run.Result{QuotaExceeded: true, QuotaCooldown: time.Hour}
	res, id, err := r.pool.Run(r.ctx, baseRequest(t), "")
	if err != nil || id != "a" || !res.QuotaExceeded {
		t.Fatalf("res = %+v, id = %q, err = %v", res, id, err)
	}
	if got := r.run.callList(); len(got) != 1 {
		t.Errorf("a started turn was replayed: %v", got)
	}
	if r.account("a").CooldownUntil.Before(time.Now().Add(50 * time.Minute)) {
		t.Errorf("cooldown = %v", r.account("a").CooldownUntil)
	}
}

func TestRun_PinsTheAccountAndPassesFiles(t *testing.T) {
	r := newRig(t)
	r.addFile("oauth", "login-content")
	r.addKey("key", "cli:codex", "k1", prio(-1))
	_, id, err := r.pool.Run(r.ctx, baseRequest(t), "oauth")
	if err != nil || id != "oauth" {
		t.Fatalf("id = %q, err = %v", id, err)
	}
	if got := r.run.gotFiles[0][".codex/auth.json"]; got != "login-content" {
		t.Errorf("files = %v", r.run.gotFiles[0])
	}
	if _, _, err := r.pool.Run(r.ctx, baseRequest(t), "missing"); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("unknown pinned account err = %v", err)
	}
}

func TestRun_RejectsCallerCredentialsAndReportsExhaustion(t *testing.T) {
	r := newRig(t)
	req := baseRequest(t)
	req.CredentialEnv = map[string]string{"CODEX_API_KEY": "x"}
	if _, _, err := r.pool.Run(r.ctx, req, ""); !errors.Is(err, run.ErrInvalidRequest) {
		t.Errorf("err = %v", err)
	}
	var na *account.NoAccountError
	if _, _, err := r.pool.Run(r.ctx, baseRequest(t), ""); !errors.As(err, &na) || na.Kind != account.KindAuth {
		t.Errorf("empty pool err = %v", err)
	}
	r.addFile("oauth", "x")
	held, _ := r.store.Acquire(r.ctx, account.AcquireRequest{Provider: "cli:codex", LeaseTTL: time.Hour})
	_ = held
	ctx, cancel := context.WithTimeout(r.ctx, 40*time.Millisecond)
	defer cancel()
	if _, _, err := r.pool.Run(ctx, baseRequest(t), ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a busy pool must wait until ctx ends, err = %v", err)
	}
}

func TestRun_FailedWriteBackIsReportedWithTheResult(t *testing.T) {
	r := newRig(t)
	r.pool.Store = &lossyStore{Store: r.store, failSave: true}
	r.addFile("oauth", "old")
	r.run.runRes[""] = &run.Result{Success: true, UpdatedCredentialFiles: map[string]string{".codex/auth.json": "new"}}
	res, id, err := r.pool.Run(r.ctx, baseRequest(t), "")
	if !errors.Is(err, account.ErrCredentialWriteBack) || res == nil || !res.Success || id != "oauth" {
		t.Fatalf("res = %+v, id = %q, err = %v", res, id, err)
	}
	if !r.account("oauth").AuthInvalid {
		t.Error("a login that could not be saved must be quarantined")
	}
}

func TestRun_ModelMatchesAccountModels(t *testing.T) {
	r := newRig(t)
	r.addKey("any", "cli:codex", "k1", prio(2))
	r.addKey("m1", "cli:codex", "k2", prio(1), func(a *account.Account) { a.Models = []string{"m1"} })
	req := baseRequest(t)
	req.Model = "m2"
	if _, id, err := r.pool.Run(r.ctx, req, ""); err != nil || id != "any" {
		t.Fatalf("id = %q, err = %v", id, err)
	}
}

// A reset time that has already passed must not make one account be tried over and over.
func TestOneShot_FailoverIsBounded(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1")
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, SafeError: "limit", RetryAfter: time.Now().Add(-time.Hour)}
	res, err := r.oneShot()
	if err != nil || res.ErrorKind != run.ErrorKindQuota {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if n := len(r.run.callList()); n > 16 {
		t.Errorf("%d attempts", n)
	}
}

// S4.1: a subject's run uses its own private account first, honours a preference and never
// touches another user's account; OneShot passes the subject and the effort.
func TestRunWith_SubjectRoutingAndPreference(t *testing.T) {
	r := newRig(t)
	private := func(owner string) func(*account.Account) {
		return func(a *account.Account) { a.Owner, a.Scope = owner, account.ScopePrivate }
	}
	r.addKey("shared", "cli:codex", "k-shared", prio(1))
	r.addKey("alice1", "cli:codex", "k-alice", prio(9), private("alice"))
	r.addKey("bob1", "cli:codex", "k-bob", prio(0), private("bob"))
	alice := &account.Subject{UserID: "alice"}
	req := run.Request{Profile: "openai_codex"}

	_, id, err := r.pool.RunWith(r.ctx, req, account.RunOptions{Subject: alice})
	if err != nil || id != "alice1" {
		t.Fatalf("tiered = %s, %v; want alice1", id, err)
	}
	_, id, _ = r.pool.RunWith(r.ctx, req, account.RunOptions{Subject: alice, Prefer: "shared"})
	if id != "shared" {
		t.Errorf("prefer = %s, want shared", id)
	}
	r.pool.Routing = account.RoutingFlat
	_, id, _ = r.pool.RunWith(r.ctx, req, account.RunOptions{Subject: alice})
	if id != "shared" {
		t.Errorf("flat = %s, want shared (bob1 is invisible)", id)
	}
	if _, _, err := r.pool.RunWith(r.ctx, req, account.RunOptions{Subject: alice, AccountID: "bob1"}); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("pin bob1 as alice = %v, want ErrNotFound", err)
	}
	for _, k := range r.run.callList() {
		if k == "k-bob" {
			t.Error("bob's login was used for alice")
		}
	}

	r.pool.Routing = account.RoutingTiered
	if _, err := r.pool.OneShot(r.ctx, account.OneShotRequest{Prompt: "x", Subject: &account.Subject{UserID: "bob"}, Timeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	if calls := r.run.callList(); calls[len(calls)-1] != "k-bob" {
		t.Errorf("OneShot for bob used %s", calls[len(calls)-1])
	}
}
