package account_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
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
	gotShots []run.OneShotRequest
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
	f.gotShots = append(f.gotShots, req)
	res := f.oneShot[k]
	block := f.block
	f.mu.Unlock()
	if block != nil {
		block(ctx)
		if ctx.Err() != nil {
			out := &run.OneShotResult{ErrorKind: run.ErrorKindTimeout, SafeError: "cancelled"}
			if res != nil {
				out.UpdatedCredentialFiles = res.UpdatedCredentialFiles
			}
			return out, ctx.Err()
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

// The next account must start from the same pictures as the one that ran out of quota.
func TestOneShot_InputImagesReachEveryAccountTried(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:codex", "k1", prio(1))
	r.addKey("b", "cli:codex", "k2", prio(2))
	r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, SafeError: "limit"}

	res, err := r.pool.OneShot(r.ctx, account.OneShotRequest{Prompt: "hi", Timeout: 2 * time.Second, InputImages: [][]byte{[]byte("one"), []byte("two")}})
	if err != nil || !res.Success || len(r.run.gotShots) != 2 {
		t.Fatalf("res = %+v, err = %v after %d calls", res, err, len(r.run.gotShots))
	}
	for i, req := range r.run.gotShots {
		if len(req.InputImages) != 2 || string(req.InputImages[0]) != "one" || string(req.InputImages[1]) != "two" {
			t.Errorf("call %d got %q", i+1, req.InputImages)
		}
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

func TestFailedWriteBackMakesTheLoginUncertainAndIsReported(t *testing.T) {
	r := newRig(t)
	ls := &lossyStore{Store: r.store, failSave: true}
	r.pool.Store = ls
	r.addFile("oauth", "old")
	r.run.oneShot[""] = &run.OneShotResult{Success: true, FinalMessage: "ok", UpdatedCredentialFiles: map[string]string{".codex/auth.json": "refreshed"}}
	_, err := r.oneShot()
	if !errors.Is(err, account.ErrCredentialWriteBack) {
		t.Fatalf("err = %v, want ErrCredentialWriteBack", err)
	}
	if a := r.account("oauth"); !a.Uncertain || a.ActiveLeases != 0 {
		t.Errorf("account = %+v, want uncertain with its lease released", a)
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
	if !r.account("oauth").Uncertain {
		t.Error("a login that could not be saved must not be lent again")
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

func TestLostLeaseMakesLoginFilesUncertain(t *testing.T) {
	r := newRig(t)
	r.pool.Store, r.pool.LeaseTTL = &lossyStore{Store: r.store, failRenew: true}, 40*time.Millisecond
	r.addFile("oauth", "old")
	r.run.block = func(ctx context.Context) { <-ctx.Done() }
	r.run.oneShot[""] = &run.OneShotResult{UpdatedCredentialFiles: map[string]string{".codex/auth.json": "refreshed"}}
	if _, err := r.oneShot(); !errors.Is(err, account.ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
	// The store still held the lease, so the newest token is kept for a recovery.
	a, creds, _ := r.store.Get(r.ctx, "oauth")
	if !a.Uncertain || string(creds.Files[".codex/auth.json"]) != "refreshed" {
		t.Errorf("account = %+v, creds = %q", a, creds.Files)
	}
	res, err := r.oneShot()
	if err != nil || res.ErrorKind != run.ErrorKindAuth || len(r.run.callList()) != 1 {
		t.Errorf("next call = %+v, %v after %d runs, want auth without a run", res, err, len(r.run.callList()))
	}
}

// flakyStore fails its first renewals with an error that says nothing about the lease.
type flakyStore struct {
	*accountmock.Store
	failures int32
	renews   atomic.Int32
}

func (s *flakyStore) Renew(ctx context.Context, id, lease string, ttl time.Duration) (time.Time, error) {
	if s.renews.Add(1) <= s.failures {
		return time.Time{}, errors.New("connection refused")
	}
	return s.Store.Renew(ctx, id, lease, ttl)
}

func TestRenewalSurvivesAShortStoreOutage(t *testing.T) {
	for name, tt := range map[string]struct {
		failures int32
		lost     bool
	}{"short": {1, false}, "longer than the lease": {1 << 20, true}} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			fs := &flakyStore{Store: r.store, failures: tt.failures}
			r.pool.Store, r.pool.LeaseTTL = fs, 400*time.Millisecond
			r.addFile("oauth", "login")
			r.run.block = func(ctx context.Context) {
				for ctx.Err() == nil && (tt.lost || fs.renews.Load() < 3) {
					time.Sleep(5 * time.Millisecond)
				}
			}
			_, err := r.oneShot()
			if got := errors.Is(err, account.ErrLeaseLost); got != tt.lost || (!tt.lost && err != nil) {
				t.Errorf("err = %v, want a lost lease: %v", err, tt.lost)
			}
			if got := r.account("oauth").Uncertain; got != tt.lost {
				t.Errorf("uncertain = %v, want %v", got, tt.lost)
			}
		})
	}
}

// resultRunner returns a fixed result and error from Run and Check.
type resultRunner struct {
	account.Runner
	files map[string]string
	err   error
}

func (r resultRunner) Run(context.Context, run.Request) (*run.Result, error) {
	return &run.Result{UpdatedCredentialFiles: r.files}, r.err
}

func (r resultRunner) Check(context.Context, run.Request) (*run.CheckResult, error) {
	return &run.CheckResult{Checked: true, UpdatedCredentialFiles: r.files}, r.err
}

func TestFailedCallStillAccountsForTheLogin(t *testing.T) {
	for name, tt := range map[string]struct {
		err       error
		uncertain bool
	}{
		"cancelled":           {context.Canceled, false},
		"process not stopped": {errors.Join(context.Canceled, sandbox.ErrNotStopped), true},
	} {
		rr := resultRunner{files: map[string]string{".codex/auth.json": "refreshed"}, err: tt.err}
		calls := map[string]func(r *rig) error{
			"run": func(r *rig) error {
				r.pool.Runner = rr
				_, _, err := r.pool.Run(r.ctx, baseRequest(t), "")
				return err
			},
			"check": func(r *rig) error {
				_, err := account.Check(r.ctx, r.store, rr, account.CheckRequest{AccountID: "oauth", Profile: "openai_codex"})
				return err
			},
		}
		for call, fn := range calls {
			t.Run(name+"/"+call, func(t *testing.T) {
				r := newRig(t)
				r.addFile("oauth", "old")
				if err := fn(r); !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want the call's own error", err)
				}
				a, creds, _ := r.store.Get(r.ctx, "oauth")
				if string(creds.Files[".codex/auth.json"]) != "refreshed" || a.Uncertain != tt.uncertain || a.ActiveLeases != 0 {
					t.Errorf("account = %+v, creds = %q", a, creds.Files)
				}
			})
		}
	}
}

func TestCheckRefusesAnUncertainLogin(t *testing.T) {
	r := newRig(t)
	r.addFile("oauth", "old")
	l, err := r.store.Acquire(r.ctx, account.AcquireRequest{Provider: "cli:codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Release(r.ctx, "oauth", l.ID, l.Account.Revision, "", account.Outcome{Uncertain: true}); err != nil {
		t.Fatal(err)
	}
	status, err := account.Check(r.ctx, r.store, resultRunner{}, account.CheckRequest{AccountID: "oauth", Profile: "openai_codex"})
	if status != account.CheckUncertain || err == nil {
		t.Errorf("Check = %q, %v", status, err)
	}
}

// keepingRunner is a resultRunner whose runtime keeps changed login files until Discard.
type keepingRunner struct {
	resultRunner
	discarded *[]string
	discard   func()
}

func (k keepingRunner) Discard(_ context.Context, lease string) error {
	*k.discarded = append(*k.discarded, lease)
	k.discard()
	return nil
}

// brokenStore fails on purpose, or replaces the login while it is lent.
type brokenStore struct {
	*accountmock.Store
	failSave, failRelease, replace bool
}

func (s *brokenStore) SaveCredentials(ctx context.Context, id, lease string, rev uint64, c account.Credentials) (uint64, error) {
	if s.replace {
		a, _, _ := s.Get(ctx, id)
		if _, err := s.Put(ctx, a, &account.Credentials{Files: map[string][]byte{loginName: []byte("another sign-in")}}, account.PutReplace); err != nil {
			return 0, err
		}
	}
	if s.failSave {
		return 0, errors.New("disk full")
	}
	return s.Store.SaveCredentials(ctx, id, lease, rev, c)
}

var errRelease = errors.New("store unreachable")

func (s *brokenStore) Release(ctx context.Context, id, lease string, rev uint64, model string, o account.Outcome) error {
	if s.failRelease {
		return errRelease
	}
	return s.Store.Release(ctx, id, lease, rev, model, o)
}

// The files a CLI rewrote are deleted only when the store has them and the lease is over, or when
// nobody needs them any more. A lease that could not be released is reported.
func TestLoginFilesAreDiscardedOnceAccountedFor(t *testing.T) {
	refreshed := map[string]string{loginName: "refreshed"}
	for name, tt := range map[string]struct {
		store   brokenStore
		files   map[string]string
		err     error
		discard bool
		want    error
	}{
		"stored":                    {files: refreshed, discard: true},
		"nothing changed":           {},
		"stored, the call failed":   {files: refreshed, err: context.Canceled, discard: true, want: context.Canceled},
		"not stored":                {store: brokenStore{failSave: true}, files: refreshed, want: account.ErrCredentialWriteBack},
		"not released":              {store: brokenStore{failRelease: true}, files: refreshed, want: errRelease},
		"unchanged, not released":   {store: brokenStore{failRelease: true}, want: errRelease},
		"failed and not released":   {store: brokenStore{failRelease: true}, err: context.Canceled, want: errRelease},
		"signed in again meanwhile": {store: brokenStore{replace: true}, files: refreshed, discard: true, want: account.ErrCredentialWriteBack},
		"may still run":             {files: refreshed, err: sandbox.ErrNotStopped, want: sandbox.ErrNotStopped},
	} {
		for _, call := range []string{"run", "check"} {
			t.Run(name+"/"+call, func(t *testing.T) {
				r := newRig(t)
				r.addFile("oauth", "old")
				store := tt.store
				store.Store = r.store
				var discarded []string
				k := keepingRunner{resultRunner{files: tt.files, err: tt.err}, &discarded, func() {
					if a := r.account("oauth"); a.ActiveLeases != 0 {
						t.Error("discarded before the lease was released")
					}
				}}
				var err error
				if call == "run" {
					r.pool.Store, r.pool.Runner = &store, k
					_, _, err = r.pool.Run(r.ctx, baseRequest(t), "")
				} else {
					_, err = account.Check(r.ctx, &store, k, account.CheckRequest{AccountID: "oauth", Profile: "openai_codex"})
				}
				if !errors.Is(err, tt.want) {
					t.Errorf("err = %v, want %v", err, tt.want)
				}
				if (len(discarded) == 1) != tt.discard {
					t.Errorf("discarded %v, want %v", discarded, tt.discard)
				}
			})
		}
	}
}

func TestPool_PersistsRateLimitQuota(t *testing.T) {
	r := newRig(t)
	r.addKey("a", "cli:claude", "k1")
	u5, u7 := 0.42, 0.15
	rl := &stream.RateLimit{
		Status:      "allowed",
		Utilization: &u5,
		ResetsAt:    1766570000,
		Windows: map[string]stream.RateLimitWindow{
			"five_hour": {Status: "allowed", Utilization: &u5, ResetsAt: 1766570000},
			"seven_day": {Status: "allowed", Utilization: &u7, ResetsAt: 1767000000},
		},
	}
	r.run.runRes["k1"] = &run.Result{Success: true, RateLimit: rl}
	if _, id, err := r.pool.Run(r.ctx, run.Request{Profile: "claude_code"}, ""); err != nil || id != "a" {
		t.Fatalf("Run: id = %q, err = %v", id, err)
	}
	acc, _, err := r.store.Get(r.ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if acc.Quota == nil || acc.Quota.Status != "allowed" || acc.Quota.Utilization == nil || *acc.Quota.Utilization != 0.42 {
		t.Fatalf("Quota = %+v", acc.Quota)
	}
	if w := acc.Quota.Windows["five_hour"]; w.Utilization == nil || *w.Utilization != 0.42 || w.ResetsAt.Unix() != 1766570000 || !w.ObservedAt.Equal(acc.Quota.ObservedAt) || w.ObservedAt.IsZero() {
		t.Errorf("five_hour = %+v", w)
	}
	if w := acc.Quota.Windows["seven_day"]; w.Utilization == nil || *w.Utilization != 0.15 || w.ResetsAt.Unix() != 1767000000 {
		t.Errorf("seven_day = %+v", w)
	}
}

func TestQuotaSnapshot_JSONLeavesOutUnknownTimes(t *testing.T) {
	b, err := json.Marshal(account.QuotaSnapshot{Status: "allowed", Windows: map[string]account.QuotaWindow{"five_hour": {Status: "allowed"}}})
	if want := `{"status":"allowed","windows":{"five_hour":{"status":"allowed"}}}`; err != nil || string(b) != want {
		t.Errorf("JSON = %s, %v, want %s", b, err, want)
	}
}

// policyRunner is a fakeRunner whose models of the name "shared-*" have a limit in common.
type policyRunner struct{ *fakeRunner }

func (policyRunner) Adapter(string) cli.Adapter { return sharingCLI{} }

type sharingCLI struct{ cli.Adapter }

func (sharingCLI) ModelPolicy(id string) cli.ModelPolicy {
	if strings.HasPrefix(id, "shared-") {
		return cli.ModelPolicy{QuotaGroup: "shared"}
	}
	return cli.ModelPolicy{}
}

func TestQuotaOfAGroup(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	for _, tt := range []struct {
		name, model  string
		scope        cli.QuotaScope
		groups       map[string]bool
		models       map[string]bool
		login, again bool // the whole login rests; a neighbour of the group still runs
	}{
		{"the CLI says it is shared", "shared-1", cli.QuotaScopeGroup, map[string]bool{"shared": true}, map[string]bool{"shared-1": true}, false, false},
		{"the CLI does not say", "shared-1", cli.QuotaScopeUnknown, nil, map[string]bool{"shared-1": true}, false, true},
		{"a model of no group", "alone", cli.QuotaScopeGroup, nil, map[string]bool{"alone": true}, false, true},
		{"the whole login", "shared-1", cli.QuotaScopeLogin, nil, nil, true, false},
		{"no model named", "", cli.QuotaScopeGroup, nil, nil, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, agentic := range []bool{false, true} {
				r := newRig(t)
				r.pool.Runner = policyRunner{r.run}
				r.addKey("a", "cli:codex", "k1")
				lease, err := r.pool.Lease(r.ctx, account.AcquireRequest{Provider: "cli:codex", Model: tt.model})
				if err != nil {
					t.Fatal(err)
				}
				if agentic {
					r.run.runRes["k1"] = &run.Result{QuotaExceeded: true, QuotaCooldown: time.Until(until), QuotaScope: tt.scope}
					_, err = r.pool.RunOn(r.ctx, lease, tt.model, run.Request{Profile: "openai_codex"})
				} else {
					r.run.oneShot["k1"] = &run.OneShotResult{ErrorKind: run.ErrorKindQuota, RetryAfter: until, QuotaScope: tt.scope}
					_, err = r.pool.OneShotOn(r.ctx, lease, tt.model, run.OneShotRequest{Profile: codexProfile})
				}
				if err != nil {
					t.Fatal(err)
				}
				a := r.account("a")
				same := func(got map[string]time.Time, want map[string]bool) bool {
					for name := range got {
						if !want[name] {
							return false
						}
					}
					return len(got) == len(want)
				}
				if !same(a.GroupCooldowns, tt.groups) || !same(a.ModelCooldowns, tt.models) || a.CooldownUntil.IsZero() == tt.login {
					t.Errorf("agentic %t: groups %v, models %v, login %v", agentic, a.GroupCooldowns, a.ModelCooldowns, a.CooldownUntil)
				}
				delete(r.run.oneShot, "k1")
				r.pool.Targets = []account.Target{{Profile: codexProfile, Model: "shared-2"}}
				if res, err := r.oneShot(); err != nil || res.Success != tt.again {
					t.Errorf("agentic %t: a neighbour ran: %t, %v; want %t", agentic, res.Success, err, tt.again)
				}
			}
		})
	}
}
