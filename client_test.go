package aicli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	policymem "github.com/baby-hero-404/aicli/routing/memstore"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

// fakeRunner stands in for three CLIs. The login file of an account holds the account's ID.
type fakeRunner struct {
	mu       sync.Mutex
	models   map[string][]model.Entry // by account
	evidence func(ref string) cli.Evidence
	asked    []run.OneShotRequest
	jobs     []run.Request
	before   func() // runs before an answer
	answer   func(account string) *run.OneShotResult
	job      func(run.Request) (*run.Result, error)
	probes   int
	adapter  cli.Adapter
}

func (f *fakeRunner) Adapter(string) cli.Adapter { return f.adapter }

func who(files map[string]string) string {
	for _, v := range files {
		return v
	}
	return ""
}

func (f *fakeRunner) CLIVersion(context.Context, run.CLITarget) (string, error) { return "1.0.0", nil }
func (f *fakeRunner) ModelEvidence(string, string) (cli.ModelEvidence, error) {
	return cli.ModelEvidence{Safe: true, Efforts: map[string]model.Effort{"low": model.EffortLow, "medium": model.EffortMedium, "high": model.EffortHigh}}, nil
}

func (f *fakeRunner) ListModels(_ context.Context, req run.ModelsRequest) (*run.ModelsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes++
	return &run.ModelsResult{Version: "1.0.0", Listing: model.Listing{Source: model.SourceLive, Models: f.models[who(req.CredentialFiles)]}}, nil
}

func (f *fakeRunner) Evidence(ref, version string) cli.Evidence {
	if version != "1.0.0" {
		return cli.Evidence{}
	}
	return f.evidence(ref)
}

func (f *fakeRunner) OneShot(_ context.Context, req run.OneShotRequest) (*run.OneShotResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.before != nil {
		f.before()
	}
	f.asked = append(f.asked, req)
	if f.answer != nil {
		if r := f.answer(who(req.CredentialFiles)); r != nil {
			return r, nil
		}
	}
	return &run.OneShotResult{Success: true, FinalMessage: "answer of " + req.Model, SchemaApplied: len(req.OutputSchema) > 0}, nil
}

func (f *fakeRunner) Run(_ context.Context, req run.Request) (*run.Result, error) {
	f.jobs = append(f.jobs, req)
	if f.job != nil {
		return f.job(req)
	}
	return &run.Result{Success: true, FinalMessage: "done"}, nil
}

type fixture struct {
	*testing.T
	client *Client
	runner *fakeRunner
	store  *accountmock.Store
	models *discovery.Service

	mu      sync.Mutex
	subject account.Subject
	perms   routing.Permissions
	now     time.Time
}

func (f *fixture) clock() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }

func entry(id string, efforts ...string) model.Entry {
	return model.Entry{ID: id, Name: "Label of " + id, Efforts: model.Observe(append([]string{}, efforts...))}
}

var allEfforts = []string{"low", "medium", "high", "ultra"}

// newFixture is the one of the specification: Codex (brook, atlas, reed) before Claude (spring and
// atlas-v2, which is atlas).
func newFixture(t *testing.T, change func(*Config, *fixture)) *fixture {
	t.Helper()
	f := &fixture{T: t, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), subject: account.Subject{UserID: "alice"}}
	f.store = accountmock.New(f.clock)
	f.runner = &fakeRunner{
		models: map[string][]model.Entry{
			"x": {entry("brook", allEfforts...), entry("atlas", allEfforts...), entry("reed", allEfforts...)},
			"c": {entry("spring", allEfforts...), entry("atlas-v2", allEfforts...)},
		},
		evidence: func(ref string) cli.Evidence {
			return cli.Evidence{Text: strings.HasSuffix(ref, "_notools"), Agent: !strings.HasSuffix(ref, "_notools"), Stream: true}
		},
	}
	var err error
	if f.models, err = newModels(f, f.runner); err != nil {
		t.Fatal(err)
	}
	f.perms = routing.Permissions{Providers: []routing.ProviderPermission{{Name: "codex"}, {Name: "claude"}}}
	cfg := Config{
		Runner: f.runner, Accounts: f.store, Models: f.models, Now: f.clock, Policy: policymem.New(),
		Providers: []Provider{{Name: "codex", Text: "openai_codex_notools", Agent: "openai_codex"}, {Name: "claude", Text: "claude_code_notools", Agent: "claude_code"}},
		Identity: func(context.Context) (account.Subject, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.subject, nil
		},
		Permissions: func(context.Context, account.Subject) (routing.Permissions, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.perms, nil
		},
		BusyGrace: time.Nanosecond,
	}
	if change != nil {
		change(&cfg, f)
	}
	if f.client, err = NewClient(cfg); err != nil {
		t.Fatal(err)
	}
	f.signIn("x", "cli:codex", "openai_codex", nil)
	f.signIn("c", "cli:claude", "claude_code", nil)
	f.refresh()
	return f
}

func newModels(f *fixture, runner discovery.Runner) (*discovery.Service, error) {
	rules, err := model.NewRules(
		model.Rule{CLI: "codex", ID: "brook", Class: model.Class{Canonical: "brook", Tier: model.Medium}},
		model.Rule{CLI: "codex", ID: "atlas", Class: model.Class{Canonical: "atlas", Tier: model.High}},
		model.Rule{CLI: "codex", ID: "reed", Class: model.Class{Canonical: "reed", Tier: model.Low}},
		model.Rule{CLI: "claude", ID: "spring", Class: model.Class{Canonical: "spring", Tier: model.Medium}},
		model.Rule{CLI: "claude", ID: "atlas-v2", Class: model.Class{Canonical: "atlas", Tier: model.High}},
	)
	if err != nil {
		return nil, err
	}
	return discovery.New(discovery.Config{Accounts: f.store, Cache: memstore.New(), Runner: runner, Rules: rules, Now: f.clock, Logger: slog.New(slog.DiscardHandler)})
}

func (f *fixture) signIn(id, domain, profile string, change func(*account.Account)) {
	f.Helper()
	a := account.Account{ID: id, Provider: domain, Profile: profile}
	if change != nil {
		change(&a)
	}
	if _, err := f.store.Put(context.Background(), a, &account.Credentials{Files: map[string][]byte{"login": []byte(id)}}, account.PutCreate); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) refresh() {
	f.Helper()
	accs, _ := f.store.List(context.Background(), account.Filter{})
	for _, a := range accs {
		if err := f.models.Refresh(context.Background(), a.ID); err != nil {
			f.Fatal(err)
		}
	}
	f.runner.probes = 0
}

func (f *fixture) ask(opts ...Option) (Result, error) {
	return f.client.Ask(f.Context(), "hello", opts...)
}

func kind(t *testing.T, err error, want routing.Kind) {
	t.Helper()
	var e *routing.Error
	if routing.KindOf(err) != want || (err != nil && !errors.As(err, &e)) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestAsk(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts []Option
		want string // provider/raw model@effort
		kind routing.Kind
	}{
		{"nothing but a prompt", nil, "codex/brook@", ""},
		{"high", []Option{WithTier(model.High)}, "codex/atlas@", ""},
		{"medium", []Option{WithTier(model.Medium)}, "codex/brook@", ""},
		{"low", []Option{WithTier(model.Low)}, "codex/reed@", ""},
		{"exact", []Option{WithProvider("claude"), WithModel("atlas"), WithEffort(model.EffortHigh)}, "claude/atlas-v2@high", ""},
		{"provider", []Option{WithProvider("claude")}, "claude/spring@", ""},
		{"model", []Option{WithModel("atlas")}, "codex/atlas@", ""},
		{"quality with little effort", []Option{WithTier(model.High), WithEffort(model.EffortLow)}, "codex/atlas@low", ""},
		{"raw pair", []Option{WithRawModel("claude", "atlas-v2")}, "claude/atlas-v2@", ""},
		{"as data", []Option{WithSelection(routing.Selection{Provider: "claude"})}, "claude/spring@", ""},
		{"raw name as canonical", []Option{WithModel("atlas-v2")}, "", routing.KindNoEligibleRoute},
		{"twice", []Option{WithTier(model.High), WithTier(model.High)}, "", routing.KindInvalidRequest},
		{"empty", []Option{WithModel("")}, "", routing.KindInvalidRequest},
		{"nil", []Option{nil}, "", routing.KindInvalidRequest},
		{"data and options", []Option{WithSelection(routing.Selection{}), WithTier(model.High)}, "", routing.KindInvalidRequest},
		{"options and data", []Option{WithTier(model.High), WithSelection(routing.Selection{})}, "", routing.KindInvalidRequest},
		{"conflict", []Option{WithTier(model.High), WithModel("brook")}, "", routing.KindSelectionConflict},
		{"conflict, other order", []Option{WithModel("brook"), WithTier(model.High)}, "", routing.KindSelectionConflict},
		{"bad schema", []Option{WithSchema(json.RawMessage(`[1]`))}, "", routing.KindInvalidRequest},
		{"schema without a record", []Option{WithSchema(json.RawMessage(`{}`))}, "", routing.KindUnsupportedCapability},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, nil)
			res, err := f.ask(tt.opts...)
			kind(t, err, tt.kind)
			if tt.kind != "" {
				if len(f.runner.asked) != 0 || res.Text != "" {
					t.Error("the prompt was sent")
				}
				return
			}
			got := fmt.Sprintf("%s/%s@%s", res.Route.Provider, res.Route.RawModel, res.Route.RawEffort)
			if got != tt.want || res.Dispatches != 1 || len(f.runner.asked) != 1 || res.Text == "" || f.runner.probes != 0 {
				t.Errorf("got %s, result %+v", got, res)
			}
			if req := f.runner.asked[0]; req.Effort != res.Route.RawEffort || req.CLIVersion != "1.0.0" || req.Prompt != "hello" || !strings.HasSuffix(req.Profile, "_notools") {
				t.Errorf("request = %+v", req)
			}
			if res.Usage != nil || res.Route.ReportedModel != "" {
				t.Errorf("invented values: %+v", res)
			}
		})
	}
	t.Run("blank prompt", func(t *testing.T) {
		_, err := newFixture(t, nil).client.Ask(t.Context(), " \n")
		kind(t, err, routing.KindInvalidRequest)
	})
}

func TestAskReportsTheRoute(t *testing.T) {
	f := newFixture(t, nil)
	f.runner.answer = func(acc string) *run.OneShotResult {
		if acc == "x" {
			return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, QuotaScope: cli.QuotaScopeLogin}
		}
		return &run.OneShotResult{Success: true, FinalMessage: "ok", ReportedModel: "atlas-v2", Telemetry: &run.Telemetry{TokensUsed: 7}}
	}
	res, err := f.ask(WithModel("atlas"), WithProvider("codex"), WithProviderFallback(true))
	if err != nil {
		t.Fatal(err)
	}
	if res.Dispatches != 2 || res.Route.Model != "atlas" || res.Route.RawModel != "atlas-v2" || !res.Route.Relaxed.Provider || res.Route.ReportedModel != "atlas-v2" || res.Usage.Tokens != 7 {
		t.Errorf("result = %+v", res)
	}
	b, _ := json.Marshal(res)
	for _, secret := range []string{`"x"`, `"c"`, "hello", "lease"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the result shows %s: %s", secret, b)
		}
	}
	// Without the fallback the same call stops at the named provider.
	_, err = f.ask(WithModel("atlas"), WithProvider("codex"))
	kind(t, err, routing.KindQuotaExhausted)
}

func TestAskNeedsItsRecord(t *testing.T) {
	f := newFixture(t, func(c *Config, f *fixture) { c.AllowUnverifiedJobs = true })
	f.runner.evidence = func(string) cli.Evidence { return cli.Evidence{Agent: true} }
	_, err := f.ask()
	kind(t, err, routing.KindUnsupportedCapability)
	f.runner.evidence = func(ref string) cli.Evidence { return cli.Evidence{Text: ref == "claude_code_notools"} }
	if res, err := f.ask(); err != nil || res.Route.Provider != "claude" {
		t.Errorf("%+v, %v", res, err)
	}
}

func TestHostEffortDefaultsAndPriority(t *testing.T) {
	f := newFixture(t, func(c *Config, _ *fixture) {
		c.Settings = routing.Settings{
			TierEffort: map[model.Tier]model.Effort{model.High: model.EffortHigh, model.Medium: model.EffortLow}, ModelEffort: map[string]model.Effort{"atlas": model.EffortMedium},
			ProviderOrder: []string{"claude"},
		}
	})
	res, err := f.ask()
	if err != nil || res.Route.RawModel != "spring" || res.Route.Effort != model.EffortLow || res.Route.EffortFrom != routing.SourceHost {
		t.Errorf("%+v, %v", res.Route, err)
	}
	res, _ = f.ask(WithTier(model.High))
	if res.Route.Effort != model.EffortMedium {
		t.Errorf("%+v", res.Route)
	}
	res, _ = f.ask(WithTier(model.High), WithEffort(model.EffortLow))
	if res.Route.Effort != model.EffortLow || res.Route.EffortFrom != routing.SourceRequest {
		t.Errorf("%+v", res.Route)
	}
}

func TestAccess(t *testing.T) {
	private := func(owner string) func(*account.Account) {
		return func(a *account.Account) { a.Owner, a.Scope = owner, account.ScopePrivate }
	}
	f := newFixture(t, nil)
	f.runner.models["b"] = []model.Entry{entry("atlas"), entry("brook")}
	f.signIn("b", "cli:codex", "openai_codex", private("bob"))
	f.refresh()
	if err := f.store.Remove(t.Context(), "x", true); err != nil {
		t.Fatal(err)
	}
	_, err := f.ask(WithModel("brook")) // only bob has it
	kind(t, err, routing.KindNoEligibleRoute)
	_, unknown := f.ask(WithModel("nonsense"))
	if err.Error() != unknown.Error() {
		t.Errorf("the answer tells that the model exists: %v / %v", err, unknown)
	}
	kind(t, f.client.Refresh(t.Context(), "b"), routing.KindNotFound)
	kind(t, f.client.Refresh(t.Context(), "nobody"), routing.KindNotFound)
	kind(t, f.client.Refresh(t.Context(), "c"), routing.KindForbidden) // usable, not alice's to manage
	_, err = f.client.Quota(t.Context(), "b")
	kind(t, err, routing.KindNotFound)
	f.subject = account.Subject{UserID: "bob"}
	if res, err := f.ask(WithModel("brook")); err != nil || res.Text == "" {
		t.Errorf("bob: %v", err)
	}
	kind(t, f.client.Refresh(t.Context(), "b"), "")
	_, err = f.client.Quota(t.Context(), "b")
	kind(t, err, routing.KindUnsupportedCapability) // this runner has no reading
}

func TestIdentityAndRevocation(t *testing.T) {
	t.Run("no identity", func(t *testing.T) {
		f := newFixture(t, func(c *Config, _ *fixture) {
			c.Identity = func(context.Context) (account.Subject, error) { return account.Subject{}, errors.New("no session") }
		})
		_, err := f.ask()
		kind(t, err, routing.KindUnauthenticated)
	})
	t.Run("revoked after planning", func(t *testing.T) {
		calls := 0
		f := newFixture(t, func(c *Config, f *fixture) {
			c.Permissions = func(context.Context, account.Subject) (routing.Permissions, error) {
				if calls++; calls > 1 {
					return routing.Permissions{Providers: []routing.ProviderPermission{{Name: "claude"}}}, nil
				}
				return f.perms, nil
			}
		})
		_, err := f.ask()
		kind(t, err, routing.KindForbidden)
		if len(f.runner.asked) != 0 {
			t.Error("the prompt was sent")
		}
	})
	t.Run("a provider the client does not have", func(t *testing.T) {
		f := newFixture(t, nil)
		f.perms.Providers = append(f.perms.Providers, routing.ProviderPermission{Name: "agy"})
		_, err := f.ask(WithProvider("agy"))
		kind(t, err, routing.KindNoEligibleRoute)
	})
}

func TestRawEffortAndHiddenModels(t *testing.T) {
	f := newFixture(t, nil)
	hidden := entry("secret-model")
	hidden.Hidden = true
	f.runner.models["x"] = append(f.runner.models["x"], hidden)
	f.refresh()
	ultra := []Option{WithRawModel("codex", "brook"), WithRawEffort("ultra"), WithEffortFallback(true)}
	raw := WithRawModel("codex", "secret-model")
	_, err := f.ask(ultra...)
	kind(t, err, routing.KindNoEligibleRoute)
	_, err = f.ask(raw)
	kind(t, err, routing.KindNoEligibleRoute)
	has := func() bool {
		cat, err := f.client.Catalog(t.Context(), routing.OpAsk)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(cat.Providers[0].Models, func(m CatalogModel) bool { return m.RawID == "secret-model" && m.Hidden })
	}
	if has() {
		t.Error("the hidden model is listed for a caller who may not use it")
	}
	f.perms.Providers[0].RawEfforts = map[string][]string{"brook": {"ultra"}}
	f.perms.Providers[0].Hidden = []string{"secret-model"}
	res, err := f.ask(ultra...)
	if err != nil || res.Route.RawEffort != "ultra" || res.Route.Effort != "" || !f.runner.asked[0].EffortListed {
		t.Errorf("%+v, %v", res.Route, err)
	}
	if res, err = f.ask(raw); err != nil || res.Route.RawModel != "secret-model" || res.Route.Model != "" || !has() {
		t.Errorf("%+v, %v", res.Route, err)
	}
}

// termsCLI has terms of its own: some models run only when named, and some share a limit.
type termsCLI struct {
	describingCLI
	onlyNamed, group []string
}

func (c termsCLI) ModelPolicy(id string) cli.ModelPolicy {
	p := cli.ModelPolicy{OnlyNamed: slices.Contains(c.onlyNamed, id)}
	if slices.Contains(c.group, id) {
		p.QuotaGroup = "g"
	}
	return p
}

// Such a model needs no rule of the host. It can be seen and chosen, and nothing else starts it.
func TestModelsThatRunOnlyWhenNamed(t *testing.T) {
	yes := true
	f := newFixture(t, func(c *Config, _ *fixture) {
		c.Settings = routing.Settings{ModelFallback: &yes, TierFallback: &yes}
	})
	f.runner.adapter = termsCLI{onlyNamed: []string{"reed", "unheard-of"}}
	f.perms.Providers = f.perms.Providers[:1] // codex
	f.runner.models["x"] = []model.Entry{entry("brook", "low"), entry("atlas", "low"), entry("reed", "low"), entry("unheard-of", allEfforts...)}
	f.refresh()

	cat, err := f.client.Catalog(t.Context(), routing.OpAsk)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.client.ChoiceList(t.Context(), routing.OpAsk)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for i, m := range list.Providers[0].Models {
		want := m.RawID == "reed" || m.RawID == "unheard-of"
		if m.OnlyNamed != want || cat.Providers[0].Models[i].OnlyNamed != want || cat.Providers[0].Models[i].Hidden {
			t.Errorf("model = %+v, %+v; want only named: %t", m, cat.Providers[0].Models[i], want)
		}
		keys[m.RawID] = m.Key
	}
	// reed is the only model of low quality, and nothing of that quality can be had without its name.
	names := func(list []Choice) (out []string) {
		for _, c := range list {
			out = append(out, c.Name)
		}
		return out
	}
	if got := names(list.Tiers); !slices.Equal(got, []string{"medium", "high"}) {
		t.Errorf("tiers = %v", got)
	}
	if got := names(list.Efforts); !slices.Equal(got, []string{"low", "medium", "high"}) {
		t.Errorf("efforts = %v, want those of a named model too", got)
	}
	if got := names(list.Models); !slices.Equal(got, []string{"atlas", "brook", "reed"}) || keys["unheard-of"] == "" {
		t.Errorf("models = %v, keys = %v", got, keys)
	}

	for name, opts := range map[string][]Option{
		"reed": {WithModel("reed")}, "unheard-of": {WithRawModel("codex", "unheard-of")}, "unheard-of ": {WithChoices(keys["unheard-of"])},
	} {
		if res, err := f.ask(opts...); err != nil || res.Route.RawModel != strings.TrimSpace(name) {
			t.Errorf("%s: %+v, %v", name, res.Route, err)
		}
	}

	f.runner.asked = nil
	f.runner.answer = func(string) *run.OneShotResult { return &run.OneShotResult{ErrorKind: run.ErrorKindQuota} }
	_, err = f.ask()
	kind(t, err, routing.KindQuotaExhausted)
	for _, r := range f.runner.asked {
		if r.Model == "reed" || r.Model == "unheard-of" {
			t.Errorf("%s ran without being named", r.Model)
		}
	}
	if len(f.runner.asked) != 2 {
		t.Errorf("asked %d models, want brook and atlas", len(f.runner.asked))
	}
}

// That a model runs only when named replaces the reviewed rule and nothing else: a hidden one still needs
// its permission, and what the host or the account does not allow stays out.
func TestOnlyNamedGrantsNothing(t *testing.T) {
	for _, tt := range []struct {
		name    string
		hidden  bool
		perm    routing.ProviderPermission
		account []string // the models it is restricted to
		want    routing.Kind
	}{
		{"nothing against it", false, routing.ProviderPermission{}, nil, ""},
		{"hidden", true, routing.ProviderPermission{}, nil, routing.KindNoEligibleRoute},
		{"hidden, listed as a normal model", true, routing.ProviderPermission{Models: []string{"dear"}}, nil, routing.KindNoEligibleRoute},
		{"hidden and permitted", true, routing.ProviderPermission{Hidden: []string{"dear"}}, nil, ""},
		{"not among the host's models", false, routing.ProviderPermission{Models: []string{"brook"}}, nil, routing.KindNoEligibleRoute},
		{"not among the account's models", false, routing.ProviderPermission{}, []string{"brook"}, routing.KindNoEligibleRoute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, nil)
			f.runner.adapter = termsCLI{onlyNamed: []string{"dear"}}
			tt.perm.Name = "codex"
			f.perms.Providers = []routing.ProviderPermission{tt.perm}
			dear := entry("dear")
			dear.Hidden = tt.hidden
			f.runner.models["x"] = append(f.runner.models["x"], dear)
			f.refresh()
			a, _, err := f.store.Get(t.Context(), "x")
			if err != nil {
				t.Fatal(err)
			}
			a.Models = tt.account
			if _, err := f.store.Put(t.Context(), a, nil, account.PutUpdate); err != nil {
				t.Fatal(err)
			}
			cat, err := f.client.Catalog(t.Context(), routing.OpAsk)
			if err != nil {
				t.Fatal(err)
			}
			listed := slices.ContainsFunc(cat.Providers[0].Models, func(m CatalogModel) bool { return m.RawID == "dear" })
			if listed != (tt.want == "") {
				t.Errorf("listed = %t", listed)
			}
			_, err = f.ask(WithRawModel("codex", "dear"))
			kind(t, err, tt.want)
			if started := len(f.runner.asked) > 0; started != (tt.want == "") {
				t.Errorf("started = %t", started)
			}
		})
	}
}

// Like a hidden model's, its permission is looked at again right before the CLI starts.
func TestOnlyNamedModelWithdrawnAfterPlanning(t *testing.T) {
	armed, calls := false, 0
	f := newFixture(t, func(c *Config, f *fixture) {
		f.runner.adapter = termsCLI{onlyNamed: []string{"dear"}}
		c.Permissions = func(context.Context, account.Subject) (routing.Permissions, error) {
			p := routing.ProviderPermission{Name: "codex", Models: []string{"brook", "dear"}}
			if calls++; armed && calls > 1 {
				p.Models = p.Models[:1]
			}
			return routing.Permissions{Providers: []routing.ProviderPermission{p}}, nil
		}
	})
	f.runner.models["x"] = []model.Entry{entry("brook"), entry("dear")}
	f.refresh()
	if _, err := f.ask(WithRawModel("codex", "dear")); err != nil {
		t.Fatal(err)
	}
	armed, calls = true, 0
	_, err := f.ask(WithRawModel("codex", "dear"))
	kind(t, err, routing.KindForbidden)
	if len(f.runner.asked) != 1 {
		t.Error("the prompt was sent")
	}
}

// A hidden model stays out of the catalog of a caller who may not use it, whatever may stand in for it.
func TestHiddenModelsAndFallback(t *testing.T) {
	yes := true
	f := newFixture(t, func(c *Config, _ *fixture) {
		c.Settings = routing.Settings{ProviderFallback: &yes, ModelFallback: &yes, EffortFallback: &yes, TierFallback: &yes}
	})
	hidden := entry("secret-model")
	hidden.Hidden = true
	f.runner.models["x"] = append(f.runner.models["x"], hidden)
	f.refresh()
	listed := func() bool {
		cat, err := f.client.Catalog(t.Context(), routing.OpAsk)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(cat.Providers[0].Models, func(m CatalogModel) bool { return m.RawID == "secret-model" })
	}
	if listed() {
		t.Error("the hidden model is listed without permission")
	}
	f.perms.Providers[0].Hidden = []string{"secret-model"}
	if !listed() {
		t.Error("the hidden model is not listed with permission")
	}
}

// A permission for a hidden model that is withdrawn between the plan and the start stops the call, also
// for a model that a reviewed rule names.
func TestHiddenModelWithdrawnAfterPlanning(t *testing.T) {
	for _, id := range []string{"secret-model", "atlas"} {
		t.Run(id, func(t *testing.T) {
			var f *fixture
			armed, calls := false, 0
			f = newFixture(t, func(c *Config, f *fixture) {
				c.Permissions = func(context.Context, account.Subject) (routing.Permissions, error) {
					p := routing.ProviderPermission{Name: "codex", Hidden: []string{id}}
					if calls++; armed && calls > 1 {
						p.Hidden = nil
					}
					return routing.Permissions{Providers: []routing.ProviderPermission{p}}, nil
				}
			})
			hidden := entry(id)
			hidden.Hidden = true
			f.runner.models["x"] = []model.Entry{hidden}
			f.refresh()
			if _, err := f.ask(WithRawModel("codex", id)); err != nil {
				t.Fatal(err)
			}
			armed, calls = true, 0
			_, err := f.ask(WithRawModel("codex", id))
			kind(t, err, routing.KindForbidden)
			if len(f.runner.asked) != 1 {
				t.Error("the prompt was sent")
			}
		})
	}
}

func TestCatalog(t *testing.T) {
	f := newFixture(t, nil)
	first, err := f.client.Catalog(t.Context(), routing.OpAsk)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Providers) != 2 || first.Providers[0].Name != "codex" || len(first.Providers[0].Models) != 3 || first.Providers[0].Unavailable != "" {
		t.Fatalf("catalog = %+v", first)
	}
	if m := first.Providers[1].Models[0]; m.ID != "atlas" || m.RawID != "atlas-v2" || m.Tier != model.High || len(m.Efforts) != 3 || m.RawEfforts != nil || m.Name != "Label of atlas-v2" {
		t.Errorf("model = %+v", m)
	}
	if again, _ := f.client.Catalog(t.Context(), routing.OpAsk); again.Revision != first.Revision {
		t.Error("the revision changes by itself")
	}
	for name, change := range map[string]func(){
		"another subject": func() { f.subject.UserID = "bob" },
		"a new list":      func() { f.now = f.now.Add(time.Minute); f.refresh() },
		"a preference": func() {
			tier := model.High
			if _, err := f.client.UpdatePreferences(t.Context(), routing.Patch{Set: routing.Settings{Tier: &tier}}, 0); err != nil {
				t.Fatal(err)
			}
		},
		"a permission": func() { f.perms.Providers = f.perms.Providers[:1] },
	} {
		before, _ := f.client.Catalog(t.Context(), routing.OpAsk)
		change()
		if after, _ := f.client.Catalog(t.Context(), routing.OpAsk); after.Revision == before.Revision {
			t.Errorf("%s keeps the revision", name)
		}
	}
	f.now = f.now.Add(discovery.DefaultLifetime)
	late, err := f.client.Catalog(t.Context(), routing.OpAsk)
	if err != nil || late.Providers[0].Unavailable != routing.KindCatalogUnavailable || len(late.Providers[0].Models) != 0 {
		t.Errorf("expired: %+v, %v", late, err)
	}
	_, err = f.ask()
	kind(t, err, routing.KindCatalogUnavailable)
}

func TestSettingsOfCallers(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	claude, high, yes := "claude", model.High, true
	prefs, err := f.client.Preferences(ctx)
	if err != nil || prefs.Revision != 0 || !slices.Equal(prefs.Editable, routing.DefaultPreferences()) {
		t.Fatalf("%+v, %v", prefs, err)
	}
	if prefs, err = f.client.UpdatePreferences(ctx, routing.Patch{Set: routing.Settings{Provider: &claude, Tier: &high}}, 0); err != nil {
		t.Fatal(err)
	}
	if prefs.Origin[routing.FieldProvider] != routing.SourcePersonal || prefs.Revision == 0 {
		t.Errorf("%+v", prefs)
	}
	if res, err := f.ask(); err != nil || res.Route.RawModel != "atlas-v2" {
		t.Errorf("%+v, %v", res.Route, err)
	}
	if res, _ := f.ask(WithTier(model.Medium)); res.Route.RawModel != "spring" || !slices.Equal(res.Dropped, []routing.Field{routing.FieldTier}) {
		t.Errorf("%+v", res)
	}
	_, err = f.client.UpdatePreferences(ctx, routing.Patch{Reset: []routing.Field{routing.FieldTier}}, 0)
	kind(t, err, routing.KindConflict)
	_, err = f.client.UpdatePreferences(ctx, routing.Patch{Set: routing.Settings{Provider: &claude, TierFallback: &yes}}, prefs.Revision)
	kind(t, err, routing.KindForbidden)
	bad := model.Tier("best")
	_, err = f.client.UpdatePreferences(ctx, routing.Patch{Set: routing.Settings{Provider: &claude, Tier: &bad}}, prefs.Revision)
	kind(t, err, routing.KindInvalidRequest)

	f.subject.UserID = "bob"
	if res, _ := f.ask(); res.Route.Provider != "codex" {
		t.Error("bob got alice's preferences")
	}
	f.subject = account.Subject{}
	_, err = f.client.UpdatePreferences(ctx, routing.Patch{Set: routing.Settings{Provider: &claude}}, 0)
	kind(t, err, routing.KindForbidden)
}

func TestPolicyIsForAdministratorsTheHostTrusts(t *testing.T) {
	f := newFixture(t, func(c *Config, _ *fixture) { c.Settings = routing.Settings{ProviderOrder: []string{"claude", "codex"}} })
	ctx := t.Context()
	patch := routing.Patch{Set: routing.Settings{ProviderOrder: []string{"codex", "claude"}}}
	for _, tt := range []struct {
		admin, edit bool
		want        routing.Kind
	}{{false, false, routing.KindForbidden}, {true, false, routing.KindForbidden}, {false, true, routing.KindForbidden}, {true, true, ""}} {
		f.subject.IsAdmin, f.perms.EditPolicy = tt.admin, tt.edit
		_, err := f.client.UpdatePolicy(ctx, patch, 0)
		kind(t, err, tt.want)
	}
	p, err := f.client.Policy(ctx)
	if err != nil || p.Origin[routing.FieldProviderOrder] != routing.SourceAdmin || len(p.Editable) != len(routing.Fields()) {
		t.Errorf("%+v, %v", p, err)
	}
	if res, _ := f.ask(); res.Route.Provider != "codex" {
		t.Errorf("%+v", res.Route)
	}
	if p, err = f.client.UpdatePolicy(ctx, routing.Patch{Reset: []routing.Field{routing.FieldProviderOrder}}, p.Revision); err != nil || p.Origin[routing.FieldProviderOrder] != routing.SourceHost {
		t.Errorf("%+v, %v", p, err)
	}
	if res, _ := f.ask(); res.Route.Provider != "claude" {
		t.Errorf("%+v", res.Route)
	}
}

// brokenPolicy fails to read.
type brokenPolicy struct{ routing.PolicyStore }

func (brokenPolicy) Load(context.Context, routing.Scope) (routing.Stored, error) {
	return routing.Stored{}, routing.ErrCorruptSettings
}

func TestUnreadablePolicyStopsTheCall(t *testing.T) {
	f := newFixture(t, func(c *Config, _ *fixture) { c.Policy = brokenPolicy{} })
	_, err := f.ask()
	kind(t, err, routing.KindInternal)
	if len(f.runner.asked) != 0 {
		t.Error("the prompt was sent")
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("in the workspace", func(t *testing.T) {
		f := newFixture(t, nil)
		res, err := f.client.Run(t.Context(), Task{Prompt: "do it", Workspace: dir, OnEvent: func(stream.Event) {}}, WithTier(model.High))
		if err != nil || res.Text != "done" || res.Route.RawModel != "atlas" {
			t.Fatalf("%+v, %v", res, err)
		}
		if req := f.runner.jobs[0]; req.Profile != "openai_codex" || req.Command != "codex" || len(req.Args) == 0 || req.Workspace != dir || req.Prompt != "do it" || req.OnEvent == nil {
			t.Errorf("request = %+v", req)
		}
	})
	t.Run("read-only", func(t *testing.T) {
		f := newFixture(t, nil)
		var scratch string
		f.runner.job = func(req run.Request) (*run.Result, error) {
			scratch = req.Workspace
			if scratch == dir || req.ReadOnlyMounts[SourceDir] != dir || !strings.Contains(req.Prompt, SourceDir) {
				t.Errorf("request = %+v", req)
			}
			return &run.Result{Success: true}, nil
		}
		if _, err := f.client.Run(t.Context(), Task{Prompt: "look", Workspace: dir, ReadOnly: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(scratch); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the scratch directory is left: %v", err)
		}
	})
	t.Run("a runtime without isolation", func(t *testing.T) {
		f := newFixture(t, nil)
		f.runner.job = func(run.Request) (*run.Result, error) { return nil, errors.New("unsupported mount") }
		_, err := f.client.Run(t.Context(), Task{Prompt: "look", Workspace: dir, ReadOnly: true})
		if err == nil || len(f.runner.jobs) != 1 {
			t.Errorf("%v after %d jobs", err, len(f.runner.jobs))
		}
	})
	t.Run("a failed job is not repeated", func(t *testing.T) {
		f := newFixture(t, nil)
		f.runner.job = func(run.Request) (*run.Result, error) { return &run.Result{QuotaExceeded: true}, nil }
		res, err := f.client.Run(t.Context(), Task{Prompt: "p", Workspace: dir}, WithProviderFallback(true))
		kind(t, err, routing.KindQuotaExhausted)
		if len(f.runner.jobs) != 1 || res.Dispatches != 1 {
			t.Errorf("%d jobs", len(f.runner.jobs))
		}
	})
	t.Run("the preferred provider cannot stream", func(t *testing.T) {
		f := newFixture(t, nil)
		f.runner.evidence = func(ref string) cli.Evidence { return cli.Evidence{Agent: true, Stream: ref == "claude_code"} }
		res, err := f.client.Run(t.Context(), Task{Prompt: "p", Workspace: dir, OnEvent: func(stream.Event) {}})
		if err != nil || res.Route.Provider != "claude" {
			t.Errorf("%+v, %v", res.Route, err)
		}
	})
	t.Run("versions without a record", func(t *testing.T) {
		none := func(string) cli.Evidence { return cli.Evidence{} }
		f := newFixture(t, nil)
		f.runner.evidence = none
		_, err := f.client.Run(t.Context(), Task{Prompt: "p", Workspace: dir})
		kind(t, err, routing.KindUnsupportedCapability)
		f = newFixture(t, func(c *Config, _ *fixture) { c.AllowUnverifiedJobs = true })
		f.runner.evidence = none
		_, err = f.client.Run(t.Context(), Task{Prompt: "p", Workspace: dir})
		kind(t, err, "")
	})
}

func TestNewClientRefuses(t *testing.T) {
	good := newFixture(t, nil).client.cfg
	for name, change := range map[string]func(*Config){
		"no identity":       func(c *Config) { c.Identity = nil },
		"no providers":      func(c *Config) { c.Providers = nil },
		"unknown profile":   func(c *Config) { c.Providers[0].Text = "mine" },
		"another CLI":       func(c *Config) { c.Providers[0].Text = "claude_code_notools" },
		"repeated provider": func(c *Config) { c.Providers = append(c.Providers, c.Providers[0]) },
		"no profile":        func(c *Config) { c.Providers = []Provider{{Name: "codex"}} },
		"bad settings":      func(c *Config) { c.Settings.ProviderOrder = []string{"gemini"} },
		"negative limit":    func(c *Config) { c.Text.Timeout = -1 },
	} {
		cfg := good
		cfg.Providers = slices.Clone(good.Providers)
		change(&cfg)
		if _, err := NewClient(cfg); routing.KindOf(err) != routing.KindInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewClient(good); err != nil {
		t.Error(err)
	}
}

// Two logins offer the same model, and only one of them hides it. Each keeps its own rule.
func TestHiddenOnOneLoginOnly(t *testing.T) {
	var f *fixture
	armed, calls := false, 0
	f = newFixture(t, func(c *Config, _ *fixture) {
		c.Permissions = func(context.Context, account.Subject) (routing.Permissions, error) {
			p := routing.ProviderPermission{Name: "codex", Hidden: []string{"brook"}}
			if calls++; armed && calls > 1 {
				p.Hidden = nil
			}
			return routing.Permissions{Providers: []routing.ProviderPermission{p}}, nil
		}
	})
	hidden := entry("brook")
	hidden.Hidden = true
	f.runner.models["x"], f.runner.models["y"] = []model.Entry{entry("brook")}, []model.Entry{hidden}
	f.signIn("y", "cli:codex", "openai_codex", nil)
	f.refresh()
	l, err := f.store.Acquire(t.Context(), account.AcquireRequest{AccountID: "x", Provider: "cli:codex"}) // so y is next
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ask(WithRawModel("codex", "brook")); err != nil {
		t.Fatalf("with permission: %v", err)
	}
	armed, calls = true, 0
	_, err = f.ask(WithRawModel("codex", "brook"))
	kind(t, err, routing.KindForbidden)
	if len(f.runner.asked) != 1 {
		t.Error("the prompt was sent")
	}
	if err := f.store.Release(t.Context(), "x", l.ID, l.Account.Revision, "", account.Outcome{Success: true, FilesStored: true}); err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, err := f.ask(WithRawModel("codex", "brook")); err != nil {
		t.Errorf("the login that shows it: %v", err)
	}
}

// The planner decides "hidden" per login, so the merged catalog may call a model hidden only when
// every login does, whichever login comes first.
func TestCatalogModelHiddenOnOneLoginOnly(t *testing.T) {
	for name, hiddenOn := range map[string]string{"first login hides it": "x", "second login hides it": "y"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			for _, login := range []string{"x", "y"} {
				reed := entry("reed", allEfforts...)
				reed.Hidden = login == hiddenOn
				f.runner.models[login] = []model.Entry{reed}
			}
			f.signIn("y", "cli:codex", "openai_codex", nil)
			f.refresh()
			f.perms.Providers[0].Hidden = []string{"reed"}
			cat, err := f.client.Catalog(t.Context(), routing.OpAsk)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(cat.Providers[0].Models, func(m CatalogModel) bool { return m.RawID == "reed" })
			if i < 0 || cat.Providers[0].Models[i].Hidden {
				t.Errorf("model %d of %+v, want listed and not hidden", i, cat.Providers[0].Models)
			}
		})
	}
}

// A saved setting that allows a fallback applies to a call that says nothing; one call can refuse it.
func TestFallbackChoices(t *testing.T) {
	yes := true
	key := func(name string, of func(FallbackChoice) string) func(ChoiceList) []string {
		return func(l ChoiceList) []string {
			i := slices.IndexFunc(l.Fallbacks, func(f FallbackChoice) bool { return f.Name == name })
			return []string{of(l.Fallbacks[i])}
		}
	}
	allow, deny := func(f FallbackChoice) string { return f.Key }, func(f FallbackChoice) string { return f.DenyKey }
	for name, tt := range map[string]struct {
		saved *bool
		keys  func(ChoiceList) []string
		want  routing.Kind // empty: another provider answers
	}{
		"default follows a setting that allows": {&yes, func(ChoiceList) []string { return nil }, ""},
		"never beats a setting that allows":     {&yes, key("provider", deny), routing.KindQuotaExhausted},
		"default without a setting":             {nil, func(ChoiceList) []string { return nil }, routing.KindQuotaExhausted},
		"allow without a setting":               {nil, key("provider", allow), ""},
		"never for another choice only":         {&yes, key("model", deny), ""},
		"allow and never together": {nil, func(l ChoiceList) []string {
			return append(key("provider", allow)(l), key("provider", deny)(l)...)
		}, routing.KindInvalidRequest},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(c *Config, _ *fixture) { c.Settings = routing.Settings{ProviderFallback: tt.saved} })
			f.runner.answer = func(acc string) *run.OneShotResult {
				if acc == "x" {
					return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, QuotaScope: cli.QuotaScopeLogin}
				}
				return nil
			}
			list, err := f.client.ChoiceList(t.Context(), routing.OpAsk)
			if err != nil {
				t.Fatal(err)
			}
			atlas := slices.IndexFunc(list.Models, func(c Choice) bool { return c.Name == "atlas" })
			keys := append([]string{list.Providers[0].Key, list.Models[atlas].Key}, tt.keys(list)...)
			res, err := f.ask(WithChoices(keys...))
			kind(t, err, tt.want)
			if err == nil && res.Route.Provider != "claude" {
				t.Errorf("provider = %q, want claude", res.Route.Provider)
			}
		})
	}
}
