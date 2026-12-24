package dispatch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

var start = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fakeCLI answers "account/model" (and "@effort"), and notes what it was asked.
type fakeCLI struct {
	mu      sync.Mutex
	calls   []string
	reqs    []run.OneShotRequest
	jobs    []run.Request
	answers map[string]func() (*run.OneShotResult, error)
	job     func(run.Request) (*run.Result, error)
}

func (f *fakeCLI) OneShot(_ context.Context, req run.OneShotRequest) (*run.OneShotResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimPrefix(req.CredentialFiles["login"], "of ")
	name := id + "/" + req.Model
	if req.Effort != "" {
		name += "@" + req.Effort
	}
	f.calls, f.reqs = append(f.calls, name), append(f.reqs, req)
	for _, key := range []string{name, id, "*"} {
		if a := f.answers[key]; a != nil {
			return a()
		}
	}
	return &run.OneShotResult{Success: true, FinalMessage: "ok"}, nil
}

func (f *fakeCLI) Run(_ context.Context, req run.Request) (*run.Result, error) {
	f.jobs = append(f.jobs, req)
	return f.job(req)
}

type fakeModels struct {
	check error
	moved []string
}

func (f *fakeModels) CheckAlias(context.Context, string, string, string) error { return f.check }
func (f *fakeModels) AliasMoved(_ context.Context, l discovery.Login, version, alias string) error {
	f.moved = append(f.moved, l.AccountID+" "+version+" "+alias)
	return nil
}

type fixture struct {
	*testing.T
	store  *accountmock.Store
	cli    *fakeCLI
	models *fakeModels
	d      *Dispatcher
	in     routing.Input

	mu     sync.Mutex
	now    time.Time
	waited time.Duration
	onWait func(waited time.Duration)
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) sleep(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	f.now, f.waited = f.now.Add(d), f.waited+d
	f.mu.Unlock()
	if f.onWait != nil {
		f.onWait(f.waited)
	}
	return ctx.Err()
}

func domain(provider string) string { return "cli:" + provider }

func newFixture(t *testing.T, answers map[string]func() (*run.OneShotResult, error)) *fixture {
	f := &fixture{T: t, now: start, cli: &fakeCLI{answers: answers}, models: &fakeModels{}}
	f.store = accountmock.New(f.clock)
	f.d = &Dispatcher{Pool: &account.Pool{Store: f.store, Runner: f.cli, Now: f.clock}, Models: f.models, Now: f.clock, Sleep: f.sleep}
	f.in = routing.Input{
		Settings: routing.Resolve(), Need: routing.Features{Text: true},
		Permissions: routing.Permissions{Providers: []routing.ProviderPermission{{Name: "codex"}, {Name: "claude"}}},
	}
	return f
}

// login adds an account whose models are "name:tier".
func (f *fixture) login(provider, id string, models ...string) {
	f.Helper()
	profile := map[string]string{"codex": "openai_codex_notools", "claude": "claude_code_notools"}[provider]
	if _, err := f.store.Put(f.Context(), account.Account{ID: id, Provider: domain(provider), Profile: profile}, &account.Credentials{Files: map[string][]byte{"login": []byte("of " + id)}}, account.PutCreate); err != nil {
		f.Fatal(err)
	}
	l := routing.Login{Provider: provider, AccountID: id, Generation: f.account(id).Generation, Version: "1.0.0", Usable: true, Listed: true, Features: routing.Features{Text: true, AnyModel: true, Agent: true}}
	for _, m := range models {
		name, tier, _ := strings.Cut(m, ":")
		l.Models = append(l.Models, routing.Model{ID: name, Class: &model.Class{Canonical: name, Tier: model.Tier(tier)}, Efforts: map[model.Effort]string{model.EffortHigh: "high"}})
	}
	f.in.Logins = append(f.in.Logins, l)
}

func (f *fixture) account(id string) account.Account {
	f.Helper()
	a, _, err := f.store.Get(f.Context(), id)
	if err != nil {
		f.Fatal(err)
	}
	return a
}

func (f *fixture) hold(id string) (release func()) {
	f.Helper()
	l, err := f.store.Acquire(f.Context(), account.AcquireRequest{Provider: f.account(id).Provider, AccountID: id, LeaseTTL: time.Hour})
	if err != nil {
		f.Fatal(err)
	}
	return func() { _ = f.store.Release(context.Background(), id, l.ID, l.Account.Revision, "", account.Outcome{}) }
}

func (f *fixture) call() Call {
	f.Helper()
	p, err := routing.New(f.in)
	if err != nil {
		f.Fatal(err)
	}
	return Call{Plan: p, Domain: domain}
}

func (f *fixture) ask(ctx context.Context) (*run.OneShotResult, Route, error) {
	f.Helper()
	return f.d.Text(ctx, f.call(), func(routing.Candidate, account.Account) run.OneShotRequest {
		return run.OneShotRequest{Prompt: "p"}
	})
}

func (f *fixture) want(calls string, kind routing.Kind, err error) {
	f.Helper()
	if got := strings.Join(f.cli.calls, " "); got != calls {
		f.Errorf("calls = %s\nwant    %s", got, calls)
	}
	if routing.KindOf(err) != kind {
		f.Errorf("err = %v, want %q", err, kind)
	}
	accs, _ := f.store.List(context.Background(), account.Filter{})
	for _, a := range accs {
		if a.ActiveLeases != 0 {
			f.Logf("%s is leased", a.ID)
		}
	}
}

type answer = func() (*run.OneShotResult, error)

func fails(kind run.ErrorKind) answer {
	return func() (*run.OneShotResult, error) { return &run.OneShotResult{ErrorKind: kind, SafeError: "x"}, nil }
}

func dead() (*run.OneShotResult, error) {
	return &run.OneShotResult{ErrorKind: run.ErrorKindAuth, AuthInvalidConfirmed: true}, nil
}

func loginQuota() (*run.OneShotResult, error) {
	return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, QuotaScope: cli.QuotaScopeLogin}, nil
}

var quota = fails(run.ErrorKindQuota)

func TestQuotaMovesOn(t *testing.T) {
	f := newFixture(t, map[string]answer{"x/brook": quota, "x/atlas": quota, "x/reed": quota})
	f.login("codex", "x", "brook:medium", "atlas:high", "reed:low")
	f.login("claude", "c", "spring:medium")
	_, route, err := f.ask(t.Context())
	f.want("x/brook x/atlas x/reed c/spring", "", err)
	if route.Dispatches != 4 || route.Candidate.Provider != "claude" || route.Version != "1.0.0" {
		t.Errorf("route = %+v", route)
	}
	if r := f.cli.reqs[0]; r.CLIVersion != "1.0.0" || r.Prompt != "p" || r.LeaseID == "" {
		t.Errorf("request = %+v", r)
	}
	// Each model rests for the default time; the login as a whole does not.
	a := f.account("x")
	if got := a.ModelCooldowns["brook"]; !got.Equal(start.Add(account.DefaultCooldown)) || !a.CooldownUntil.IsZero() {
		t.Errorf("account = %+v", a)
	}
	// The preferred provider comes back once it can.
	f.cli.answers, f.cli.calls = nil, nil
	_, _, err = f.ask(t.Context())
	f.want("c/spring", "", err)
	f.now = start.Add(account.DefaultCooldown)
	f.cli.calls = nil
	_, _, err = f.ask(t.Context())
	f.want("x/brook", "", err)
}

// When nothing is left to try, the route still says where the last attempt went.
func TestExhaustedNamesTheLastAttempt(t *testing.T) {
	f := newFixture(t, map[string]answer{"x/brook": quota, "c/spring": quota})
	f.login("codex", "x", "brook:medium")
	f.login("claude", "c", "spring:medium")
	_, route, err := f.ask(t.Context())
	f.want("x/brook c/spring", routing.KindQuotaExhausted, err)
	if route.Dispatches != 2 || route.Candidate.Provider != "claude" || route.Login.AccountID != "c" {
		t.Errorf("route = %+v, want the attempt on claude", route)
	}
}

// What the group's models share is used up with the first refusal; the others of the login still run.
func TestQuotaOfAGroup(t *testing.T) {
	reset := start.Add(3 * time.Hour)
	f := newFixture(t, map[string]answer{"x/brook": func() (*run.OneShotResult, error) {
		return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, QuotaScope: cli.QuotaScopeGroup, RetryAfter: reset}, nil
	}})
	f.d.Pool.Runner = sharingRunner{f.cli}
	f.login("codex", "x", "brook:medium", "atlas:high", "reed:low")
	for i := range 2 {
		f.in.Logins[0].Models[i].QuotaGroup = "g"
	}
	_, _, err := f.ask(t.Context())
	f.want("x/brook x/reed", "", err)
	if a := f.account("x"); !a.GroupCooldowns["g"].Equal(reset) || !a.CooldownUntil.IsZero() {
		t.Errorf("account = %+v", a)
	}

	f.cli.calls = nil
	f.in.Selection = routing.Selection{Model: "atlas"}
	_, _, err = f.ask(t.Context())
	f.want("", routing.KindQuotaExhausted, err)
	var e *routing.Error
	if !errors.As(err, &e) || !e.RetryAfter.Equal(reset) {
		t.Errorf("err = %+v, want the reset time", err)
	}

	f.now = reset
	_, _, err = f.ask(t.Context())
	f.want("x/atlas", "", err)
}

// A choice whose limit is already known to be used up is not one that is left.
func TestAttemptsWithARestingGroup(t *testing.T) {
	f := newFixture(t, map[string]answer{"x/brook": func() (*run.OneShotResult, error) {
		return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, QuotaScope: cli.QuotaScopeGroup}, nil
	}})
	f.d.Pool.Runner, f.d.Limit = sharingRunner{f.cli}, 1
	f.login("codex", "x", "brook:medium", "atlas:high")
	for i := range 2 {
		f.in.Logins[0].Models[i].QuotaGroup = "g"
	}
	_, _, err := f.ask(t.Context())
	f.want("x/brook", routing.KindQuotaExhausted, err)
}

// sharingRunner is a fakeCLI whose brook and atlas have a limit in common.
type sharingRunner struct{ *fakeCLI }

func (sharingRunner) Adapter(string) cli.Adapter { return sharingCLI{} }

type sharingCLI struct{ cli.Adapter }

func (sharingCLI) ModelPolicy(id string) cli.ModelPolicy {
	if id == "brook" || id == "atlas" {
		return cli.ModelPolicy{QuotaGroup: "g"}
	}
	return cli.ModelPolicy{}
}

func TestQuotaScopeAndReset(t *testing.T) {
	reset := start.Add(3 * time.Hour)
	f := newFixture(t, map[string]answer{"x": func() (*run.OneShotResult, error) {
		return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, QuotaScope: cli.QuotaScopeLogin, RetryAfter: reset}, nil
	}})
	f.login("codex", "x", "brook:medium", "atlas:high")
	_, _, err := f.ask(t.Context())
	f.want("x/brook", routing.KindQuotaExhausted, err) // atlas is on the login that rests
	var e *routing.Error
	if !errors.As(err, &e) || !e.RetryAfter.Equal(reset) || !f.account("x").CooldownUntil.Equal(reset) {
		t.Errorf("err = %+v, account = %+v", e, f.account("x"))
	}
}

func TestOtherAccountsOfTheSameTarget(t *testing.T) {
	f := newFixture(t, map[string]answer{"a": quota, "b": dead})
	for _, id := range []string{"a", "b", "c"} {
		f.login("codex", id, "brook:medium")
	}
	_, _, err := f.ask(t.Context())
	f.want("a/brook b/brook c/brook", "", err)
	if !f.account("b").AuthInvalid || f.account("a").AuthInvalid || f.account("c").AuthInvalid {
		t.Error("only b's login is dead")
	}
}

func TestFailuresThatEndTheCall(t *testing.T) {
	for _, tt := range []struct {
		name   string
		answer answer
		want   routing.Kind
	}{
		{"suspected auth", fails(run.ErrorKindAuth), routing.KindAuthFailed},
		{"timeout", fails(run.ErrorKindTimeout), routing.KindTimeout},
		{"unknown", fails(run.ErrorKindError), routing.KindCLIFailed},
		{"too much output", func() (*run.OneShotResult, error) {
			return &run.OneShotResult{ErrorKind: run.ErrorKindError, TooLarge: true}, nil
		}, routing.KindOutputLimit},
		{"sandbox", func() (*run.OneShotResult, error) { return nil, errors.New("no daemon") }, routing.KindCLIFailed},
		{"another version", func() (*run.OneShotResult, error) { return nil, run.ErrVersionMismatch }, routing.KindUnsupportedCapability},
		{"not stopped", func() (*run.OneShotResult, error) {
			return &run.OneShotResult{ErrorKind: run.ErrorKindError}, sandbox.ErrNotStopped
		}, routing.KindInternal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, map[string]answer{"x": tt.answer})
			f.login("codex", "x", "brook:medium", "atlas:high")
			f.login("claude", "c", "spring:medium")
			res, route, err := f.ask(t.Context())
			f.want("x/brook", tt.want, err)
			if res != nil || route.Dispatches != 1 || f.account("x").AuthInvalid {
				t.Errorf("res = %+v, route = %+v", res, route)
			}
		})
	}
}

func TestSuccessIsNotSearchedForErrors(t *testing.T) {
	f := newFixture(t, map[string]answer{"x": func() (*run.OneShotResult, error) {
		return &run.OneShotResult{Success: true, FinalMessage: "401 quota exceeded"}, nil
	}})
	f.login("codex", "x", "brook:medium")
	res, _, err := f.ask(t.Context())
	f.want("x/brook", "", err)
	if res.FinalMessage != "401 quota exceeded" || !f.account("x").CooldownUntil.IsZero() {
		t.Errorf("res = %+v", res)
	}
}

func TestBusy(t *testing.T) {
	setup := func(t *testing.T) *fixture {
		f := newFixture(t, nil)
		f.login("codex", "x", "brook:medium")
		f.login("claude", "c", "spring:medium")
		return f
	}
	t.Run("another login of the provider is free", func(t *testing.T) {
		f := setup(t)
		f.login("codex", "y", "brook:medium")
		f.login("codex", "z", "atlas:high")
		f.hold("x")
		_, _, err := f.ask(t.Context())
		f.want("y/brook", "", err)
		if f.waited != 0 {
			t.Errorf("waited %v", f.waited)
		}
	})
	t.Run("free after 4 seconds", func(t *testing.T) {
		f := setup(t)
		release := f.hold("x")
		f.onWait = func(w time.Duration) {
			if w >= 4*time.Second && release != nil {
				release()
				release = nil
			}
		}
		_, _, err := f.ask(t.Context())
		f.want("x/brook", "", err)
	})
	for _, logins := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d logins stay busy", logins), func(t *testing.T) {
			f := setup(t)
			f.hold("x")
			for i := 1; i < logins; i++ {
				id := fmt.Sprint("more", i)
				f.login("codex", id, "brook:medium")
				f.hold(id)
			}
			_, _, err := f.ask(t.Context())
			f.want("c/spring", "", err)
			if f.waited != DefaultGrace {
				t.Errorf("waited %v in all", f.waited)
			}
		})
	}
	t.Run("the grace period can be changed", func(t *testing.T) {
		f := setup(t)
		f.d.Grace = time.Second
		f.hold("x")
		_, _, _ = f.ask(t.Context())
		if f.waited != time.Second {
			t.Errorf("waited %v", f.waited)
		}
	})
	t.Run("strict provider", func(t *testing.T) {
		f := setup(t)
		f.in.Selection.Provider = "codex"
		f.hold("x")
		_, _, err := f.ask(t.Context())
		f.want("", routing.KindBusy, err)
	})
	t.Run("busy is not a reason to lower the quality", func(t *testing.T) {
		f := newFixture(t, map[string]answer{"y": quota})
		yes := true
		f.in.Selection = routing.Selection{Tier: model.High, TierFallback: &yes}
		f.login("codex", "x", "atlas:high", "brook:medium")
		f.login("codex", "y", "atlas:high")
		f.login("claude", "c", "spring:medium")
		f.hold("x")
		_, _, err := f.ask(t.Context())
		f.want("y/atlas", routing.KindBusy, err)
	})
	t.Run("cancelled while waiting", func(t *testing.T) {
		f := setup(t)
		f.hold("x")
		ctx, cancel := context.WithCancel(t.Context())
		f.onWait = func(time.Duration) { cancel() }
		_, _, err := f.ask(ctx)
		f.want("", routing.KindCancelled, err)
	})
	t.Run("deadline", func(t *testing.T) {
		f := setup(t)
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		_, _, err := f.ask(ctx)
		f.want("", routing.KindTimeout, err)
	})
}

func TestTierFallbackNeedsQuota(t *testing.T) {
	yes := true
	for _, tt := range []struct {
		name   string
		answer answer
		allow  *bool
		calls  string
		kind   routing.Kind
	}{
		{"default", quota, nil, "x/atlas", routing.KindQuotaExhausted},
		{"allowed", quota, &yes, "x/atlas x/brook", ""},
		{"a dead login is no quota", dead, &yes, "x/atlas", routing.KindAuthFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, map[string]answer{"x/atlas": tt.answer})
			f.in.Selection = routing.Selection{Tier: model.High, TierFallback: tt.allow}
			f.login("codex", "x", "atlas:high", "brook:medium")
			_, route, err := f.ask(t.Context())
			f.want(tt.calls, tt.kind, err)
			if tt.kind == "" && !route.Candidate.Relaxed.Tier {
				t.Error("the lower tier is not reported")
			}
		})
	}
}

func TestDispatchLimit(t *testing.T) {
	many := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprintf("m%02d:medium", i))
		}
		return out
	}
	for _, tt := range []struct {
		name    string
		models  int
		answers map[string]answer
		kind    routing.Kind
	}{
		{"the sixteenth succeeds", 17, map[string]answer{"x/m15": nil, "x": quota}, ""},
		{"a seventeenth model is left", 17, map[string]answer{"x": quota}, routing.KindAttemptsExhausted},
		{"the sixteenth rests the whole login", 17, map[string]answer{"x/m15": loginQuota, "x": quota}, routing.KindQuotaExhausted},
		{"nothing is left", 16, map[string]answer{"x": quota}, routing.KindQuotaExhausted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if a, ok := tt.answers["x/m15"]; ok && a == nil {
				tt.answers["x/m15"] = func() (*run.OneShotResult, error) { return &run.OneShotResult{Success: true}, nil }
			}
			f := newFixture(t, tt.answers)
			f.login("codex", "x", many(tt.models)...)
			_, route, err := f.ask(t.Context())
			if routing.KindOf(err) != tt.kind || route.Dispatches != 16 || len(f.cli.calls) != 16 {
				t.Errorf("err = %v after %d dispatches", err, route.Dispatches)
			}
		})
	}
	t.Run("no login works", func(t *testing.T) {
		f := newFixture(t, map[string]answer{"*": dead})
		for i := range 16 {
			f.login("codex", fmt.Sprintf("x%02d", i), "brook:medium")
		}
		_, route, err := f.ask(t.Context())
		if routing.KindOf(err) != routing.KindAuthFailed || route.Dispatches != 16 {
			t.Errorf("err = %v after %d", err, route.Dispatches)
		}
	})
}

func TestRecheckStopsTheCall(t *testing.T) {
	f := newFixture(t, nil)
	f.login("codex", "x", "brook:medium")
	call := f.call()
	call.Recheck = func(context.Context, routing.Candidate, account.Account) error {
		return routing.Fail(routing.KindForbidden, "revoked")
	}
	_, _, err := f.d.Text(t.Context(), call, func(routing.Candidate, account.Account) run.OneShotRequest { return run.OneShotRequest{} })
	f.want("", routing.KindForbidden, err)
	if f.account("x").ActiveLeases != 0 {
		t.Error("the login is still leased")
	}
}

func TestReplacedLoginIsNotUsed(t *testing.T) {
	f := newFixture(t, nil)
	f.login("codex", "x", "brook:medium")
	call := f.call()
	acc := f.account("x")
	if _, err := f.store.Put(t.Context(), acc, &account.Credentials{Files: map[string][]byte{"login": []byte("new")}}, account.PutReplace); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.d.Text(t.Context(), call, func(routing.Candidate, account.Account) run.OneShotRequest { return run.OneShotRequest{} })
	f.want("", routing.KindLoginUnavailable, err)
}

func TestAlias(t *testing.T) {
	setup := func(t *testing.T, answers map[string]answer) *fixture {
		f := newFixture(t, answers)
		f.login("claude", "c", "opus-5:high")
		f.in.Logins[0].AliasOnly = true
		f.in.Logins[0].Models[0].Aliases = []string{"opus"}
		f.in.Permissions.Providers[1].Aliases = []string{"opus"}
		return f
	}
	ran := func(name string) map[string]answer {
		return map[string]answer{"c": func() (*run.OneShotResult, error) {
			return &run.OneShotResult{Success: true, ReportedModel: name}, nil
		}}
	}
	t.Run("as planned", func(t *testing.T) {
		f := setup(t, ran("opus-5"))
		_, _, err := f.ask(t.Context())
		f.want("c/opus", "", err)
		if len(f.models.moved) != 0 {
			t.Errorf("moved = %v", f.models.moved)
		}
	})
	t.Run("another model answered", func(t *testing.T) {
		f := setup(t, ran("opus-6"))
		_, route, err := f.ask(t.Context())
		f.want("c/opus", "", err)
		if !slices.Equal(f.models.moved, []string{"c 1.0.0 opus"}) || route.ReportedModel != "opus-6" {
			t.Errorf("moved = %v, route = %+v", f.models.moved, route)
		}
	})
	t.Run("quota rests the model, not the alias", func(t *testing.T) {
		f := setup(t, map[string]answer{"c": quota})
		_, _, _ = f.ask(t.Context())
		if f.account("c").ModelCooldowns["opus-5"].IsZero() {
			t.Errorf("cooldowns = %v", f.account("c").ModelCooldowns)
		}
	})
	for _, tt := range []struct {
		name  string
		check error
		other bool
		calls string
		kind  routing.Kind
	}{
		{"moved before launch", discovery.ErrAliasMoved, false, "", routing.KindModelUnavailable},
		{"no snapshot", discovery.ErrCatalogUnavailable, false, "", routing.KindCatalogUnavailable},
		{"something else is allowed", discovery.ErrAliasMoved, true, "x/brook", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t, nil)
			f.models.check = tt.check
			if tt.other {
				f.login("codex", "x", "brook:medium")
				slices.Reverse(f.in.Permissions.Providers)
			}
			_, route, err := f.ask(t.Context())
			f.want(tt.calls, tt.kind, err)
			if want := len(f.cli.calls); route.Dispatches != want {
				t.Errorf("%d dispatches counted, want %d", route.Dispatches, want)
			}
		})
	}
}

func TestJobIsNeverRepeated(t *testing.T) {
	for _, tt := range []struct {
		name string
		res  run.Result
		err  error
		kind routing.Kind
	}{
		{"done", run.Result{Success: true}, nil, ""},
		{"quota", run.Result{QuotaExceeded: true}, nil, routing.KindQuotaExhausted},
		{"auth", run.Result{AuthInvalid: true, AuthInvalidConfirmed: true}, nil, routing.KindAuthFailed},
		{"error", run.Result{}, nil, routing.KindCLIFailed},
		{"sandbox", run.Result{}, errors.New("x"), routing.KindCLIFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, nil)
			f.login("codex", "x", "brook:medium", "atlas:high")
			f.login("codex", "y", "brook:medium")
			f.login("claude", "c", "spring:medium")
			f.cli.job = func(run.Request) (*run.Result, error) { return &tt.res, tt.err }
			_, route, err := f.d.Job(t.Context(), f.call(), func(routing.Candidate, account.Account) (run.Request, error) { return run.Request{}, nil })
			if routing.KindOf(err) != tt.kind || len(f.cli.jobs) != 1 || route.Dispatches != 1 {
				t.Errorf("err = %v after %d jobs", err, len(f.cli.jobs))
			}
		})
	}
}

func TestConcurrentCallsDoNotShareLogins(t *testing.T) {
	f := newFixture(t, nil)
	f.d.Now, f.d.Sleep, f.d.Grace = nil, nil, 10*time.Second
	for i := range 4 {
		f.login("codex", fmt.Sprint("x", i), "brook:medium")
	}
	call := f.call()
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if _, route, err := f.d.Text(t.Context(), call, func(routing.Candidate, account.Account) run.OneShotRequest { return run.OneShotRequest{} }); err != nil || route.Dispatches != 1 {
				t.Errorf("%v after %d", err, route.Dispatches)
			}
		})
	}
	wg.Wait()
}

// blindStore cannot read single accounts, but still leases them.
type blindStore struct{ account.Store }

func (blindStore) Get(context.Context, string) (account.Account, account.Credentials, error) {
	return account.Account{}, account.Credentials{}, errors.New("store: try again")
}

func TestDispatchLimitHoldsWhenTheStoreFails(t *testing.T) {
	f := newFixture(t, map[string]answer{"*": quota})
	f.login("codex", "x", "a:medium", "b:medium", "c:medium", "d:medium")
	f.d.Pool.Store, f.d.Limit = blindStore{f.store}, 2
	_, route, err := f.ask(t.Context())
	if routing.KindOf(err) != routing.KindAttemptsExhausted || route.Dispatches != 2 || len(f.cli.calls) != 2 || route.Candidate.Model != "b" {
		t.Errorf("err = %v after %v, route %+v", err, f.cli.calls, route)
	}
	l, err := f.store.Acquire(t.Context(), account.AcquireRequest{AccountID: "x", Provider: domain("codex"), Inspect: true})
	if err != nil {
		t.Fatalf("the login was not given back: %v", err)
	}
	_ = f.store.Release(t.Context(), "x", l.ID, l.Account.Revision, "", account.Outcome{Success: true, FilesStored: true})
}
