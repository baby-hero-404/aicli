package discovery_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/account/storetest"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

const (
	provider = "cli:codex"
	ref      = "openai_codex"
	file     = ".codex/auth.json"
)

// fakeRunner stands in for the CLIs. ask answers a probe.
type fakeRunner struct {
	mu       sync.Mutex
	version  string
	evidence cli.ModelEvidence
	ask      func(ctx context.Context, req run.ModelsRequest) (*run.ModelsResult, error)
	probes   []run.ModelsRequest
}

func (r *fakeRunner) CLIVersion(context.Context, run.CLITarget) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.version == "" {
		return "", errors.New("no such command")
	}
	return r.version, nil
}

func (r *fakeRunner) ModelEvidence(string, string) (cli.ModelEvidence, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.evidence, nil
}

func (r *fakeRunner) ListModels(ctx context.Context, req run.ModelsRequest) (*run.ModelsResult, error) {
	r.mu.Lock()
	r.probes = append(r.probes, req)
	ask, version := r.ask, r.version
	r.mu.Unlock()
	res, err := ask(ctx, req)
	if res != nil && res.Version == "" {
		res.Version = version
	}
	return res, err
}

func (r *fakeRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.probes)
}

type askFunc = func(context.Context, run.ModelsRequest) (*run.ModelsResult, error)

func (r *fakeRunner) answer(f askFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ask = f
}

func entries(ids ...string) []model.Entry {
	var out []model.Entry
	for _, id := range ids {
		out = append(out, model.Entry{ID: id})
	}
	return out
}

func lists(source model.Source, ids ...string) askFunc {
	return func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
		return &run.ModelsResult{Listing: model.Listing{Source: source, Models: entries(ids...)}}, nil
	}
}

func fails(class cli.ModelProbeClass) askFunc {
	return func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
		return &run.ModelsResult{}, cli.ModelProbeFailure(class, "x")
	}
}

type fixture struct {
	t      *testing.T
	ctx    context.Context
	clock  *storetest.Clock
	inner  *accountmock.Store
	store  account.Store // watched
	cache  discovery.ModelCacheStore
	runner *fakeRunner
	svc    *discovery.Service
}

func newFixture(t *testing.T, change func(*discovery.Config)) *fixture {
	t.Helper()
	clock := storetest.NewClock()
	f := &fixture{t: t, ctx: context.Background(), clock: clock, inner: accountmock.New(clock.Now), cache: memstore.New()}
	f.runner = &fakeRunner{version: "1.0.0", evidence: cli.ModelEvidence{Safe: true}, ask: lists(model.SourceLive, "a", "b")}
	f.restart(change)
	return f
}

// restart builds a new service over the same stores.
func (f *fixture) restart(change func(*discovery.Config)) {
	f.t.Helper()
	cfg := discovery.Config{Accounts: f.inner, Cache: f.cache, Runner: f.runner, Now: f.clock.Now, Logger: slog.New(slog.DiscardHandler)}
	if change != nil {
		change(&cfg)
	}
	f.cache = cfg.Cache
	svc, err := discovery.New(cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	f.svc, f.store = svc, svc.Watch(f.inner)
}

func (f *fixture) signIn(id, token string, mode account.PutMode) {
	f.t.Helper()
	acc := account.Account{ID: id, Provider: provider, Profile: ref}
	if _, err := f.store.Put(f.ctx, acc, &account.Credentials{Files: map[string][]byte{file: []byte(token)}}, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) due() int {
	f.t.Helper()
	n, err := f.svc.RefreshDue(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) refresh(id string) {
	f.t.Helper()
	if err := f.svc.Refresh(f.ctx, id); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) view(id string) discovery.Catalog {
	f.t.Helper()
	c, err := f.svc.View(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) wantModels(id string, source model.Source, want ...string) discovery.Catalog {
	f.t.Helper()
	c := f.view(id)
	var got []string
	for _, m := range c.Models {
		got = append(got, m.ID)
	}
	if c.Source != source || !slices.Equal(got, want) {
		f.t.Errorf("catalog of %s: %q %v, want %q %v", id, c.Source, got, source, want)
	}
	return c
}

func (f *fixture) token(id string) string {
	f.t.Helper()
	_, creds, err := f.inner.Get(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(creds.Files[file])
}

func TestRefreshAfterSignInAndWhenDue(t *testing.T) {
	f := newFixture(t, nil)
	f.signIn("x", "t", account.PutCreate)
	if f.runner.count() != 0 {
		t.Fatal("signing in must queue a refresh, not wait for it")
	}
	f.wantModels("x", "")
	if f.due() != 1 {
		t.Fatal("no refresh after the sign-in")
	}
	f.wantModels("x", model.SourceLive, "a", "b")
	f.clock.Advance(24*time.Hour - time.Nanosecond)
	if f.due() != 0 || f.view("x").Stale {
		t.Error("refreshed or stale before the interval")
	}
	f.clock.Advance(time.Nanosecond)
	if !f.view("x").Stale {
		t.Error("not stale after the interval")
	}
	if n := f.runner.count(); n != 1 {
		t.Errorf("reading the list asked the CLI: %d probes", n)
	}
	if f.due() != 1 || f.view("x").Stale {
		t.Error("not refreshed after the interval")
	}
}

func TestIntervalPerAccount(t *testing.T) {
	f := newFixture(t, func(c *discovery.Config) {
		c.IntervalFor = func(a account.Account) time.Duration {
			if a.ID == "fast" {
				return time.Hour
			}
			return 0
		}
	})
	f.signIn("fast", "1", account.PutCreate)
	f.signIn("slow", "2", account.PutCreate)
	f.due()
	f.clock.Advance(time.Hour)
	if n := f.due(); n != 1 || !f.view("fast").LiveAt.Equal(f.clock.Now()) {
		t.Errorf("%d refreshes after an hour", n)
	}
}

func TestFailuresKeepTheLastListAndItsClock(t *testing.T) {
	f := newFixture(t, nil)
	f.signIn("x", "t", account.PutCreate)
	f.due()
	start := f.clock.Now()
	classes := []cli.ModelProbeClass{cli.ModelProbeTimeout, cli.ModelProbeMalformed, cli.ModelProbeIncomplete, cli.ModelProbeEmpty, cli.ModelProbeAuth}
	for i := range 71 {
		f.clock.Advance(time.Hour)
		class := classes[i%len(classes)]
		f.runner.answer(fails(class))
		if err := f.svc.Refresh(f.ctx, "x"); cli.ModelProbeClassOf(err) != class {
			t.Fatalf("err = %v", err)
		}
	}
	f.clock.Advance(59 * time.Minute)
	c := f.wantModels("x", model.SourceLive, "a", "b")
	if !c.Stale || !c.LiveAt.Equal(start) || c.LastError == "" {
		t.Errorf("at 71:59: %+v", c)
	}
	f.clock.Advance(time.Minute)
	f.wantModels("x", "")

	if acc, _, _ := f.inner.Get(f.ctx, "x"); acc.AuthInvalid || acc.Uncertain {
		t.Error("a suspicion quarantined the login")
	}
}

func TestRetryAfterFailure(t *testing.T) {
	f := newFixture(t, nil)
	f.runner.answer(fails(cli.ModelProbeTimeout))
	f.signIn("x", "t", account.PutCreate)
	f.due()
	f.due()
	f.clock.Advance(time.Hour)
	f.due()
	if n := f.runner.count(); n != 2 {
		t.Errorf("%d probes in an hour, want 2", n)
	}
}

func TestWeakListsProveNothing(t *testing.T) {
	for _, source := range []model.Source{model.SourceUnknown, model.SourceBundled, model.SourceCached} {
		t.Run(string(source), func(t *testing.T) {
			f := newFixture(t, nil)
			f.runner.answer(lists(source, "a"))
			f.signIn("x", "t", account.PutCreate)
			f.refresh("x")
			if c := f.wantModels("x", ""); c.Weak == nil || c.Weak.Source != source || c.LastError != "" {
				t.Errorf("catalog = %+v", c)
			}
			f.runner.answer(lists(model.SourceLive, "a", "b"))
			f.refresh("x")
			at := f.clock.Now()
			f.clock.Advance(time.Hour)
			f.runner.answer(lists(source, "c"))
			f.refresh("x")
			if c := f.wantModels("x", model.SourceLive, "a", "b"); !c.LiveAt.Equal(at) {
				t.Error("a weak list prolonged the live one")
			}
		})
	}
}

func TestUnverifiedVersionIsNotAsked(t *testing.T) {
	f := newFixture(t, nil)
	f.runner.evidence = cli.ModelEvidence{}
	f.signIn("x", "t", account.PutCreate)
	if err := f.svc.Refresh(f.ctx, "x"); cli.ModelProbeClassOf(err) != cli.ModelProbeUnverified || f.runner.count() != 0 {
		t.Errorf("err = %v after %d probes", err, f.runner.count())
	}
	if acc, _, _ := f.inner.Get(f.ctx, "x"); !acc.LastSelectedAt.IsZero() {
		t.Error("the login was leased")
	}
	if c := f.view("x"); c.LastError != cli.ModelProbeUnverified {
		t.Errorf("catalog = %+v", c)
	}
}

func TestDroppedModelIsRemovedForThisLoginOnly(t *testing.T) {
	f := newFixture(t, nil)
	f.signIn("x", "1", account.PutCreate)
	f.signIn("y", "2", account.PutCreate)
	f.due()
	f.runner.answer(lists(model.SourceLive, "b"))
	f.refresh("x")
	f.wantModels("x", model.SourceLive, "b")
	f.wantModels("y", model.SourceLive, "a", "b")
}

func TestNewLoginOrVersionStartsOver(t *testing.T) {
	setup := func(t *testing.T) *fixture {
		f := newFixture(t, nil)
		f.signIn("x", "t", account.PutCreate)
		f.due()
		f.wantModels("x", model.SourceLive, "a", "b")
		return f
	}
	changes := map[string]func(*fixture){
		"replaced": func(f *fixture) { f.signIn("x", "t2", account.PutReplace) },
		"recreated": func(f *fixture) {
			if err := f.store.Remove(f.ctx, "x", true); err != nil {
				f.t.Fatal(err)
			}
			f.signIn("x", "t", account.PutCreate)
		},
		"version": func(f *fixture) { f.runner.version = "1.0.1" },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			change(f)
			f.wantModels("x", "")
			if f.due() != 1 {
				t.Error("no refresh is due")
			}
			f.wantModels("x", model.SourceLive, "a", "b")
		})
		t.Run(name+" during a probe", func(t *testing.T) {
			f := setup(t)
			f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
				change(f)
				return &run.ModelsResult{Version: "1.0.0", Listing: model.Listing{Source: model.SourceLive, Models: entries("late")}}, nil
			})
			err := f.svc.Refresh(f.ctx, "x")
			if name != "version" && !errors.Is(err, discovery.ErrReplaced) {
				t.Errorf("err = %v", err)
			}
			f.wantModels("x", "")
		})
	}
	t.Run("token refresh", func(t *testing.T) {
		f := setup(t)
		at := f.clock.Now()
		f.clock.Advance(time.Hour)
		f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
			return &run.ModelsResult{UpdatedCredentialFiles: map[string]string{file: "rotated"}}, cli.ModelProbeFailure(cli.ModelProbeMalformed, "x")
		})
		if err := f.svc.Refresh(f.ctx, "x"); err == nil {
			t.Fatal("no error")
		}
		if got := f.token("x"); got != "rotated" {
			t.Errorf("token = %s: a failed list must not lose it", got)
		}
		if c := f.wantModels("x", model.SourceLive, "a", "b"); !c.LiveAt.Equal(at) {
			t.Error("the clock moved")
		}
	})
}

func TestRequestsShareOneProbe(t *testing.T) {
	f := newFixture(t, nil)
	f.signIn("x", "t", account.PutCreate)
	entered, release := make(chan struct{}), make(chan struct{})
	f.runner.answer(func(ctx context.Context, _ run.ModelsRequest) (*run.ModelsResult, error) {
		close(entered)
		select {
		case <-release:
			return lists(model.SourceLive, "a")(ctx, run.ModelsRequest{})
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	impatient, cancel := context.WithCancel(f.ctx)
	first := make(chan error, 1)
	go func() { first <- f.svc.Refresh(impatient, "x") }()
	<-entered
	errs := make(chan error, 5)
	for range 5 {
		go func() { errs <- f.svc.Refresh(f.ctx, "x") }()
	}
	for f.svc.Waiting() < 6 {
		time.Sleep(time.Millisecond)
	}
	cancel() // the one who started it leaves; the others still get their list
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("first: %v", err)
	}
	close(release)
	for range 5 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if n := f.runner.count(); n != 1 {
		t.Errorf("%d probes", n)
	}
}

func TestCancelledRefreshStoresTheLogin(t *testing.T) {
	f := newFixture(t, nil)
	f.signIn("x", "t", account.PutCreate)
	ctx, cancel := context.WithCancel(f.ctx)
	f.runner.answer(func(ctx context.Context, _ run.ModelsRequest) (*run.ModelsResult, error) {
		cancel()
		<-ctx.Done()
		return &run.ModelsResult{UpdatedCredentialFiles: map[string]string{file: "rotated"}}, ctx.Err()
	})
	if err := f.svc.Refresh(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	acc, _, _ := f.inner.Get(f.ctx, "x")
	if f.token("x") != "rotated" || acc.ActiveLeases != 0 || acc.Uncertain {
		t.Errorf("token %s, account %+v", f.token("x"), acc)
	}
}

func TestBusyLoginDefers(t *testing.T) {
	f := newFixture(t, nil)
	f.signIn("x", "t", account.PutCreate)
	lease, err := f.inner.Acquire(f.ctx, account.AcquireRequest{Provider: provider, AccountID: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Refresh(f.ctx, "x"); !errors.Is(err, discovery.ErrBusy) || f.runner.count() != 0 {
		t.Errorf("err = %v after %d probes", err, f.runner.count())
	}
	if f.due() != 0 {
		t.Error("a busy login was refreshed")
	}
	if err := f.inner.Release(f.ctx, "x", lease.ID, lease.Account.Revision, "", account.Outcome{Success: true}); err != nil {
		t.Fatal(err)
	}
	if f.due() != 1 {
		t.Error("the refresh was forgotten")
	}
}

// Two services over the same stores, as in two processes.
func TestCompetingWorkers(t *testing.T) {
	t.Run("one lease", func(t *testing.T) {
		f := newFixture(t, nil)
		f.signIn("x", "t", account.PutCreate)
		first := f.svc
		f.restart(nil)
		var second error
		f.runner.answer(func(ctx context.Context, r run.ModelsRequest) (*run.ModelsResult, error) {
			second = f.svc.Refresh(ctx, "x")
			return lists(model.SourceLive, "a")(ctx, r)
		})
		if err := first.Refresh(f.ctx, "x"); err != nil || !errors.Is(second, discovery.ErrBusy) {
			t.Errorf("first %v, second %v", err, second)
		}
	})
	t.Run("the newer list stays", func(t *testing.T) {
		f := newFixture(t, nil)
		// API keys can be used by two processes at once.
		acc := account.Account{ID: "k", Provider: provider, Profile: ref}
		if _, err := f.store.Put(f.ctx, acc, &account.Credentials{Env: map[string]string{"CODEX_API_KEY": "k"}}, account.PutCreate); err != nil {
			t.Fatal(err)
		}
		slow := f.svc
		f.restart(nil)
		f.runner.answer(func(ctx context.Context, r run.ModelsRequest) (*run.ModelsResult, error) {
			f.clock.Advance(time.Second)
			f.runner.answer(lists(model.SourceLive, "new"))
			f.refresh("k")
			return lists(model.SourceLive, "old")(ctx, r)
		})
		if err := slow.Refresh(f.ctx, "k"); err != nil {
			t.Fatal(err)
		}
		if c := f.wantModels("k", model.SourceLive, "new"); !c.LiveAt.Equal(f.clock.Now()) {
			t.Errorf("LiveAt = %v", c.LiveAt)
		}
	})
}

type failingSave struct{ account.Store }

func (failingSave) SaveCredentials(context.Context, string, string, uint64, account.Credentials) (uint64, error) {
	return 0, errors.New("disk full")
}

func TestLoginInDoubtPublishesNothing(t *testing.T) {
	t.Run("not stored", func(t *testing.T) {
		f := newFixture(t, nil)
		f.restart(func(c *discovery.Config) { c.Accounts = failingSave{f.inner} })
		f.signIn("x", "t", account.PutCreate)
		f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
			return &run.ModelsResult{Listing: model.Listing{Source: model.SourceLive, Models: entries("a")}, UpdatedCredentialFiles: map[string]string{file: "rotated"}}, nil
		})
		if err := f.svc.Refresh(f.ctx, "x"); !errors.Is(err, account.ErrCredentialWriteBack) {
			t.Errorf("err = %v", err)
		}
		f.wantModels("x", "")
		if acc, _, _ := f.inner.Get(f.ctx, "x"); !acc.Uncertain {
			t.Error("the login must be uncertain")
		}
	})
	t.Run("not stopped", func(t *testing.T) {
		f := newFixture(t, nil)
		f.signIn("x", "t", account.PutCreate)
		f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
			return &run.ModelsResult{}, sandbox.ErrNotStopped
		})
		if err := f.svc.Refresh(f.ctx, "x"); !errors.Is(err, sandbox.ErrNotStopped) {
			t.Errorf("err = %v", err)
		}
		if acc, _, _ := f.inner.Get(f.ctx, "x"); !acc.Uncertain {
			t.Error("the login must be uncertain")
		}
	})
	t.Run("confirmed logout", func(t *testing.T) {
		f := newFixture(t, nil)
		f.signIn("x", "t", account.PutCreate)
		f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
			return &run.ModelsResult{AuthInvalidConfirmed: true}, cli.ModelProbeFailure(cli.ModelProbeAuth, "x")
		})
		_ = f.svc.Refresh(f.ctx, "x")
		if acc, _, _ := f.inner.Get(f.ctx, "x"); !acc.AuthInvalid {
			t.Error("a confirmed logout must quarantine the login")
		}
		if err := f.svc.Refresh(f.ctx, "x"); !errors.Is(err, discovery.ErrUnavailable) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestClassificationAndEfforts(t *testing.T) {
	rules, err := model.NewRules(
		model.Rule{CLI: "codex", ID: "known", Class: model.Class{Canonical: "atlas", Tier: model.High}},
		model.Rule{CLI: "codex", ID: "hidden", Class: model.Class{Canonical: "secret", Tier: model.High}},
		model.Rule{CLI: "claude", ID: "pending", Class: model.Class{Canonical: "other", Tier: model.Low}},
	)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, func(c *discovery.Config) { c.Rules = rules })
	f.runner.evidence.Efforts = map[string]model.Effort{"low": model.EffortLow, "deep": model.EffortHigh}
	f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
		return &run.ModelsResult{Listing: model.Listing{Source: model.SourceLive, Models: []model.Entry{
			{ID: "known", Efforts: model.Observe([]string{"low", "deep", "ultra"})}, {ID: "hidden", Hidden: true}, {ID: "pending", Efforts: model.Observe([]string{})},
		}}}, nil
	})
	f.signIn("x", "t", account.PutCreate)
	f.refresh("x")
	c := f.wantModels("x", model.SourceLive, "known", "hidden", "pending")
	known, hidden, pending := c.Models[0], c.Models[1], c.Models[2]
	if !known.Routable() || known.Class.Tier != model.High || len(known.Efforts) != 2 || known.Efforts[model.EffortHigh] != "deep" {
		t.Errorf("known = %+v", known)
	}
	if hidden.Routable() || hidden.Class == nil {
		t.Errorf("hidden = %+v", hidden)
	}
	if pending.Routable() || pending.Class != nil || pending.Entry.Efforts.Origin != model.Observed || pending.Efforts != nil {
		t.Errorf("pending = %+v", pending)
	}

	acc, _, _ := f.inner.Get(f.ctx, "x")
	acc.Models = []string{"pending"}
	if _, err := f.store.Put(f.ctx, acc, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	if m := f.view("x").Models[0]; !m.Restricted || m.Routable() {
		t.Errorf("a model the account does not allow: %+v", m)
	}
}

// policyRunner is a fakeRunner whose CLI has terms of its own for some models.
type policyRunner struct{ *fakeRunner }

func (policyRunner) Adapter(string) cli.Adapter { return policyCLI{} }

type policyCLI struct{ cli.Adapter }

func (policyCLI) ModelPolicy(id string) cli.ModelPolicy {
	return cli.ModelPolicy{OnlyNamed: strings.HasPrefix(id, "dear"), QuotaGroup: map[bool]string{true: "g"}[strings.HasSuffix(id, "-g")]}
}

func TestModelPolicy(t *testing.T) {
	rules, err := model.NewRules(
		model.Rule{CLI: "codex", ID: "dear-1", Class: model.Class{Canonical: "dear-1", Tier: model.High}},
		model.Rule{CLI: "codex", ID: "dear-2", Class: model.Class{Canonical: "dear-2", Tier: model.High, OnlyNamed: false}},
		model.Rule{CLI: "codex", ID: "plain-1", Class: model.Class{Canonical: "plain-1", Tier: model.High, OnlyNamed: true}},
		model.Rule{CLI: "codex", ID: "plain-g", Class: model.Class{Canonical: "plain-g", Tier: model.High}},
	)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, func(c *discovery.Config) { c.Rules = rules })
	f.runner.answer(lists(model.SourceLive, "dear-1", "dear-2", "dear-new-g", "plain-1", "plain-g"))
	f.restart(func(c *discovery.Config) { c.Rules, c.Runner = rules, policyRunner{f.runner} })
	f.signIn("x", "t", account.PutCreate)
	f.refresh("x")
	for i, want := range []struct {
		id        string
		onlyNamed bool
		group     string
		routable  bool
	}{
		{"dear-1", true, "", false},
		{"dear-2", true, "", false}, // a rule cannot lift what the provider says
		{"dear-new-g", true, "g", false},
		{"plain-1", true, "", false}, // but it can say the same of another model
		{"plain-g", false, "g", true},
	} {
		if m := f.view("x").Models[i]; m.ID != want.id || m.OnlyNamed != want.onlyNamed || m.QuotaGroup != want.group || m.Routable() != want.routable {
			t.Errorf("model = %+v (routable %t), want %+v", m, m.Routable(), want)
		}
	}
}

func TestStaticList(t *testing.T) {
	static := func(ids ...string) func(*discovery.Config) {
		return func(c *discovery.Config) {
			c.Static = []discovery.StaticList{{CLI: "codex", Version: "1.0.0", Models: entries(ids...)}}
		}
	}
	persistent := func(t *testing.T, ids ...string) *fixture {
		cache, err := filestore.New(filepath.Join(t.TempDir(), "models"))
		if err != nil {
			t.Fatal(err)
		}
		return newFixture(t, func(c *discovery.Config) { c.Cache = cache; static(ids...)(c) })
	}

	t.Run("refused with a memory cache", func(t *testing.T) {
		f := newFixture(t, nil)
		cfg := discovery.Config{Accounts: f.inner, Cache: memstore.New(), Runner: f.runner}
		static("a")(&cfg)
		if _, err := discovery.New(cfg); !errors.Is(err, discovery.ErrInvalidConfig) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("never discovered", func(t *testing.T) {
		f := persistent(t, "a", "s")
		f.runner.answer(fails(cli.ModelProbeTimeout))
		f.signIn("x", "t", account.PutCreate)
		f.wantModels("x", model.SourceStatic, "a", "s")
		f.due()
		f.wantModels("x", model.SourceStatic, "a", "s")
		f.runner.version = "1.0.1"
		f.wantModels("x", "") // verified for another version
	})
	t.Run("no record", func(t *testing.T) {
		f := persistent(t, "a")
		creds := &account.Credentials{Files: map[string][]byte{file: []byte("t")}}
		if _, err := f.inner.Put(f.ctx, account.Account{ID: "x", Provider: provider, Profile: ref}, creds, account.PutCreate); err != nil {
			t.Fatal(err)
		}
		f.wantModels("x", "")
		f.runner.answer(fails(cli.ModelProbeTimeout))
		f.due() // a failure must not look like a sign-in
		f.wantModels("x", "")
		f.signIn("x", "t2", account.PutReplace)
		f.wantModels("x", model.SourceStatic, "a")
	})
	t.Run("what the live list restricted stays so", func(t *testing.T) {
		f := persistent(t, "a", "b")
		f.runner.evidence.Efforts = map[string]model.Effort{"low": model.EffortLow, "high": model.EffortHigh}
		f.signIn("x", "t", account.PutCreate)
		f.runner.answer(func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
			return &run.ModelsResult{Listing: model.Listing{Source: model.SourceLive, Models: []model.Entry{
				{ID: "a", Hidden: true}, {ID: "b", Efforts: model.Observe([]string{"low"})},
			}}}, nil
		})
		f.refresh("x")
		f.restart(func(c *discovery.Config) {
			c.Static = []discovery.StaticList{{CLI: "codex", Version: "1.0.0", Models: []model.Entry{
				{ID: "a"}, {ID: "b", Efforts: model.Observe([]string{"low", "high"})},
			}}}
		})
		f.runner.answer(fails(cli.ModelProbeTimeout))
		f.clock.Advance(discovery.DefaultLifetime)
		f.due()
		c := f.wantModels("x", model.SourceStatic, "a", "b")
		if a, b := c.Models[0], c.Models[1]; !a.Hidden || a.Routable() || len(b.Efforts) != 1 || b.Efforts[model.EffortLow] != "low" {
			t.Errorf("models = %+v", c.Models)
		}
	})
	for _, tt := range []struct {
		name   string
		latest []string
		want   []string
	}{
		{"dropped model stays away", []string{"b", "new"}, []string{"b"}},
		{"confirmed empty list offers nothing", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := persistent(t, "a", "b", "s")
			f.signIn("x", "t", account.PutCreate)
			f.refresh("x")
			f.runner.answer(lists(model.SourceLive, tt.latest...))
			f.refresh("x")
			f.wantModels("x", model.SourceLive, tt.latest...)
			f.restart(static("a", "b", "s"))
			f.wantModels("x", model.SourceLive, tt.latest...)
			f.runner.answer(fails(cli.ModelProbeTimeout))
			f.clock.Advance(discovery.DefaultLifetime)
			f.due()
			f.wantModels("x", model.SourceStatic, tt.want...)
			// Nor does another CLI version bring it back.
			f.runner.version = "2.0.0"
			f.restart(func(c *discovery.Config) {
				c.Static = []discovery.StaticList{{CLI: "codex", Version: "2.0.0", Models: entries("a", "b", "s")}}
			})
			f.clock.Advance(discovery.DefaultLifetime)
			f.due()
			f.wantModels("x", model.SourceStatic, tt.want...)
		})
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	cache, err := filestore.New(filepath.Join(t.TempDir(), "models"))
	if err != nil {
		t.Fatal(err)
	}
	good := discovery.StaticList{CLI: "codex", Version: "1", Models: entries("a")}
	for name, change := range map[string]func(*discovery.Config){
		"no runner":         func(c *discovery.Config) { c.Runner = nil },
		"negative interval": func(c *discovery.Config) { c.Interval = -1 },
		"no version":        func(c *discovery.Config) { c.Static = []discovery.StaticList{{CLI: "codex", Models: entries("a")}} },
		"two lists":         func(c *discovery.Config) { c.Static = []discovery.StaticList{good, good} },
		"repeated model": func(c *discovery.Config) {
			c.Static = []discovery.StaticList{{CLI: "codex", Version: "1", Models: entries("a", "a")}}
		},
	} {
		cfg := discovery.Config{Accounts: accountmock.New(nil), Cache: cache, Runner: &fakeRunner{}}
		change(&cfg)
		if _, err := discovery.New(cfg); !errors.Is(err, discovery.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAliases(t *testing.T) {
	points := func(id string) askFunc {
		return func(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
			return &run.ModelsResult{Listing: model.Listing{Source: model.SourceLive, Models: []model.Entry{{ID: id, Aliases: []string{"opus"}}}}}, nil
		}
	}
	f := newFixture(t, nil)
	f.runner.answer(points("opus-5"))
	f.signIn("x", "t", account.PutCreate)
	check := func(want error) {
		t.Helper()
		if err := f.svc.CheckAlias(f.ctx, "x", "opus", "opus-5"); !errors.Is(err, want) {
			t.Errorf("CheckAlias = %v, want %v", err, want)
		}
	}
	check(discovery.ErrCatalogUnavailable)
	f.due()
	check(nil)

	// The CLI ran another model than the list says: blocked until the next complete live list.
	f.clock.Advance(time.Minute)
	login, _ := discovery.LoginOf(mustGet(f, "x"))
	if err := f.svc.AliasMoved(f.ctx, login, "1.0.0", "opus"); err != nil {
		t.Fatal(err)
	}
	check(discovery.ErrAliasMoved)
	f.runner.answer(lists(model.SourceUnknown, "opus-5"))
	if f.due() != 1 {
		t.Error("no refresh was queued")
	}
	check(discovery.ErrAliasMoved)
	// A report that arrives during the probe outlives its list.
	f.runner.answer(func(ctx context.Context, r run.ModelsRequest) (*run.ModelsResult, error) {
		if err := f.svc.AliasMoved(ctx, login, "1.0.0", "sonnet"); err != nil {
			t.Error(err)
		}
		return points("opus-5")(ctx, r)
	})
	f.refresh("x")
	check(nil)
	rec, err := f.cache.Get(f.ctx, login)
	if err != nil || !slices.Equal(rec.Versions["1.0.0"].MovedAliases, []string{"sonnet"}) {
		t.Errorf("moved = %+v, %v", rec.Versions["1.0.0"].MovedAliases, err)
	}

	f.runner.answer(points("opus-6"))
	f.refresh("x")
	check(discovery.ErrAliasMoved)
	if c := f.wantModels("x", model.SourceLive, "opus-6"); c.Models[0].Class != nil {
		t.Error("a new target must be pending")
	}
	f.clock.Advance(discovery.DefaultLifetime)
	check(discovery.ErrCatalogUnavailable)
}

func mustGet(f *fixture, id string) account.Account {
	f.t.Helper()
	acc, _, err := f.inner.Get(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return acc
}

func TestListShowsOnlyWhatTheSubjectMayUse(t *testing.T) {
	f := newFixture(t, nil)
	for id, owner := range map[string]string{"alice": "alice", "bob": "bob"} {
		acc := account.Account{ID: id, Provider: provider, Profile: ref, Owner: owner, Scope: account.ScopePrivate}
		if _, err := f.store.Put(f.ctx, acc, &account.Credentials{Files: map[string][]byte{file: []byte(id)}}, account.PutCreate); err != nil {
			t.Fatal(err)
		}
	}
	f.due()
	for _, tt := range []struct {
		subject *account.Subject
		want    string
	}{{nil, "alice,bob"}, {&account.Subject{UserID: "alice"}, "alice"}, {&account.Subject{UserID: "carol"}, ""}} {
		list, err := f.svc.List(f.ctx, tt.subject)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, c := range list {
			ids = append(ids, c.Login.AccountID)
		}
		if got := strings.Join(ids, ","); got != tt.want {
			t.Errorf("%+v sees %s, want %s", tt.subject, got, tt.want)
		}
	}
	f.runner.version = ""
	if list, err := f.svc.List(f.ctx, nil); err != nil || len(list) != 2 || list[0].Available() {
		t.Errorf("without a CLI: %+v, %v", list, err)
	}
}
