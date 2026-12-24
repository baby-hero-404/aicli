package aicli

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// realRunner is the *run.Runner of a host, with its records, adapters and profiles; only the sandbox and
// the model lists are made up.
type realRunner struct {
	*run.Runner
	lists   *fakeRunner
	version string
}

func (r realRunner) CLIVersion(context.Context, run.CLITarget) (string, error) { return r.version, nil }

func (r realRunner) ModelEvidence(ref, version string) (cli.ModelEvidence, error) {
	return r.lists.ModelEvidence(ref, version)
}

func (r realRunner) ListModels(ctx context.Context, req run.ModelsRequest) (*run.ModelsResult, error) {
	if len(req.CredentialEnv) > 0 {
		req.CredentialFiles = map[string]string{"": "x"}
	}
	res, err := r.lists.ListModels(ctx, req)
	res.Version = r.version
	return res, err
}

const codexAnswer = `{"type":"thread.started","thread_id":"0199a213-81c0-7800-8aa1-bbab2a035a53"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"pong"}}
{"type":"turn.completed","usage":{"input_tokens":5,"cached_input_tokens":0,"output_tokens":1}}`

// newRealFixture has the Codex login x alone, on one CLI version.
func newRealFixture(t *testing.T, version string, change func(*Config)) (*fixture, *sandboxmock.Runtime) {
	t.Helper()
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "codex-cli " + version}, {Stdout: codexAnswer}}}
	f := newFixture(t, func(cfg *Config, f *fixture) {
		lists := &fakeRunner{models: f.runner.models}
		runner := realRunner{&run.Runner{Runtime: rt}, lists, version}
		cfg.Runner = runner
		svc, err := newModels(f, runner)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Models, f.models = svc, svc
		if change != nil {
			change(cfg)
		}
	})
	if err := f.store.Remove(t.Context(), "c", true); err != nil {
		t.Fatal(err)
	}
	return f, rt
}

func TestJobsOnTheRealRunner(t *testing.T) {
	schema := WithSchema([]byte(`{"type":"object"}`))
	pinned := pintest.Version("openai_codex_notools") // the version of the base image
	for _, tt := range []struct {
		name    string
		version string
		onEvent func(stream.Event)
		opts    []Option
		allow   bool
		want    routing.Kind
	}{
		{"without a callback", pinned, nil, nil, false, ""},
		{"with a callback", pinned, func(stream.Event) {}, nil, false, ""},
		{"with a schema", pinned, func(stream.Event) {}, []Option{schema}, false, ""},
		{"no record of the version", "0.179.0", nil, nil, false, routing.KindUnsupportedCapability},
		{"no record, allowed", "0.179.0", nil, []Option{schema}, true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, rt := newRealFixture(t, tt.version, func(c *Config) { c.AllowUnverifiedJobs = tt.allow })
			res, err := f.client.Run(t.Context(), Task{Prompt: "ping", Workspace: t.TempDir(), OnEvent: tt.onEvent}, tt.opts...)
			kind(t, err, tt.want)
			calls := rt.Requests()
			if tt.want != "" {
				if len(calls) != 0 {
					t.Error("a CLI was started")
				}
				return
			}
			if err != nil {
				return // reported by kind
			}
			args := strings.Join(calls[len(calls)-1].Command, " ")
			if res.Text != "pong" || !strings.Contains(args, "--json") {
				t.Errorf("text %q from %s", res.Text, args)
			}
			if want := len(tt.opts) > 0; res.SchemaDelivered != want || strings.Contains(args, "--output-schema") != want {
				t.Errorf("schema delivered: %v, %s", res.SchemaDelivered, args)
			}
		})
	}
}

// A prompt goes only to the version its profile is pinned to: the runner refuses every other one, so the
// planner must not offer it, whatever is recorded.
func TestPromptsOnTheRealRunnerNeedThePinnedVersion(t *testing.T) {
	f, rt := newRealFixture(t, "0.179.0", nil)
	_, err := f.ask()
	kind(t, err, routing.KindUnsupportedCapability)
	if len(rt.Requests()) != 0 {
		t.Error("a CLI was started")
	}
	if cat, err := f.client.Catalog(t.Context(), routing.OpAsk); err != nil || len(cat.Providers[0].Models) != 0 {
		t.Errorf("%+v, %v", cat, err)
	}
	f, rt = newRealFixture(t, pintest.Version("openai_codex_notools"), nil)
	rt.Results = append([]*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}}, rt.Results...) // the pin is checked as well as the plan
	if res, err := f.ask(); err != nil || res.Text != "pong" {
		t.Errorf("the pinned version: %+v, %v", res, err)
	}
	r := &run.Runner{}
	for _, tt := range []struct {
		ref, version string
		want         bool
	}{{"claude_code_notools", pintest.Version("claude_code_notools"), true}, {"claude_code_notools", "2.1.353", false}, {"openai_codex_notools", pintest.Version("openai_codex_notools"), true}, {"openai_codex_notools", "0.179.0", false}} {
		if got := r.Evidence(tt.ref, tt.version).Text; got != tt.want {
			t.Errorf("%s on %s: %v", tt.ref, tt.version, got)
		}
	}
}

// The records are of runs with login files, so they say nothing about an API key.
func TestRecordsDoNotCoverAPIKeys(t *testing.T) {
	for _, tt := range []struct {
		name          string
		allow, record bool
		job, ask      routing.Kind
	}{
		{"no record", false, false, routing.KindUnsupportedCapability, routing.KindUnsupportedCapability},
		{"a record", false, true, "", ""},
		{"unverified jobs allowed", true, false, "", routing.KindUnsupportedCapability},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(c *Config, f *fixture) {
				c.AllowUnverifiedJobs = tt.allow
				f.runner.models[""] = f.runner.models["x"]
				known := f.runner.evidence
				f.runner.evidence = func(ref string) cli.Evidence {
					e := known(ref)
					e.APIKey = tt.record
					return e
				}
			})
			for _, id := range []string{"x", "c"} {
				if err := f.store.Remove(t.Context(), id, true); err != nil {
					t.Fatal(err)
				}
			}
			a := account.Account{ID: "k", Provider: "cli:codex", Profile: "openai_codex"}
			if _, err := f.store.Put(t.Context(), a, &account.Credentials{Env: map[string]string{"CODEX_API_KEY": "k"}}, account.PutCreate); err != nil {
				t.Fatal(err)
			}
			f.refresh()
			_, err := f.client.Run(t.Context(), Task{Prompt: "p", Workspace: t.TempDir()})
			kind(t, err, tt.job)
			_, err = f.ask()
			kind(t, err, tt.ask)
		})
	}
}

// A CLI whose agent profile has no schema flag never gets a job with a schema, also when unverified jobs
// are allowed.
func TestSchemaNeedsAFlag(t *testing.T) {
	for _, allow := range []bool{false, true} {
		c := &Client{cfg: Config{Runner: &fakeRunner{evidence: func(string) cli.Evidence { return cli.Evidence{Agent: true, Stream: true, Schema: true} }}, AllowUnverifiedJobs: allow}}
		for _, ref := range []string{"openai_codex", "claude_code", "antigravity"} {
			prof, _ := profileset.Lookup(ref)
			got := c.features(Provider{Agent: ref}, "1.0.0", true, routing.OpJob)
			if want := ref != "antigravity"; got.Schema != want || !got.Agent || (prof.OutputSchemaFlag != "") != want {
				t.Errorf("%s, unverified allowed %v: %+v", ref, allow, got)
			}
		}
	}
}

// agyRuntime answers as agy 1.6.3 does: with the recorded refusal for every Claude model, and for the
// others with an answer until geminiUsedUp, then with theirs.
type agyRuntime struct {
	sandboxmock.Runtime
	t            *testing.T
	started      []string
	geminiUsedUp bool
}

func (r *agyRuntime) Run(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	_, rest, ok := strings.Cut(strings.Join(req.Command, " "), "'--model' '") // a shell runs the CLI
	name, _, _ := strings.Cut(rest, "'")
	if !ok {
		return &sandbox.CommandResult{Stdout: "1.6.3"}, nil
	}
	recorded := func(name string) string {
		b, err := os.ReadFile("cli/agy/agystream/testdata/agy-1.6.3-" + name)
		if err != nil {
			r.t.Error(err)
		}
		return string(b)
	}
	r.started = append(r.started, name)
	out := &sandbox.CommandResult{Stdout: recorded("basic.jsonl")}
	switch {
	case strings.HasPrefix(name, "claude-"):
		out = &sandbox.CommandResult{ExitCode: 3, Stdout: recorded("quota.jsonl"), Stderr: recorded("quota.stderr")}
	case r.geminiUsedUp:
		out = &sandbox.CommandResult{ExitCode: 3, Stdout: recorded("quota-gemini.jsonl"), Stderr: recorded("quota-gemini.stderr")}
	}
	if req.Output != nil {
		if _, err := io.WriteString(req.Output, out.Stdout); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Nobody names a model here: automatic selection picks Opus, agy refuses it for its group, and the login
// goes on with Gemini. A model of the group that is listed only later rests with it. The Gemini models are
// a group of their own, with their own reset.
func TestAgyGroupQuotaOnTheRealRunner(t *testing.T) {
	const opus, sonnet, later, gemini = "claude-opus-5-5-medium", "claude-sonnet-5-5-medium", "claude-next-1", "gemini-helium-medium"
	const hydrogen = "gemini-4-hydrogen-medium"
	rt := &agyRuntime{t: t}
	var lists *fakeRunner
	f := newFixture(t, func(cfg *Config, f *fixture) {
		lists = &fakeRunner{models: f.runner.models}
		runner := realRunner{&run.Runner{Runtime: rt}, lists, "1.6.3"}
		var rules []model.Rule
		for i, id := range []string{opus, sonnet, later, gemini, hydrogen} {
			rules = append(rules, model.Rule{CLI: "agy", ID: id, Class: model.Class{Canonical: id, Tier: model.Medium, Priority: i}})
		}
		set, err := model.NewRules(rules...)
		if err != nil {
			t.Fatal(err)
		}
		svc, err := discovery.New(discovery.Config{Accounts: f.store, Cache: memstore.New(), Runner: runner, Rules: set, Now: f.clock, Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Runner, cfg.Models, f.models, cfg.AllowUnverifiedJobs = runner, svc, svc, true
		cfg.Providers = []Provider{{Name: "agy", Agent: "antigravity"}}
		f.perms.Providers = []routing.ProviderPermission{{Name: "agy"}}
	})
	lists.models["g"] = []model.Entry{entry(opus), entry(sonnet), entry(gemini), entry(hydrogen)}
	f.signIn("g", "cli:antigravity", "antigravity", nil)
	f.refresh()
	job := func(opts ...Option) (Result, error) {
		return f.client.Run(t.Context(), Task{Prompt: "ping", Workspace: t.TempDir()}, opts...)
	}

	_, err := job()
	kind(t, err, routing.KindQuotaExhausted)
	a, _, err := f.store.Get(t.Context(), "g")
	if want := f.now.Add(23*time.Hour + 53*time.Minute + 46*time.Second); err != nil || !a.GroupCooldowns["third-party"].Equal(want) || !a.CooldownUntil.IsZero() {
		t.Errorf("account = %+v, %v; want the group resting until %v", a, err, want)
	}
	res, err := job()
	if err != nil || res.Route.RawModel != gemini {
		t.Errorf("the next job: %+v, %v", res.Route, err)
	}

	lists.models["g"] = append(lists.models["g"], entry(later))
	f.refresh()
	_, err = job(WithRawModel("agy", later))
	kind(t, err, routing.KindQuotaExhausted)

	rt.geminiUsedUp = true
	for _, id := range []string{gemini, hydrogen} {
		_, err = job(WithRawModel("agy", id))
		kind(t, err, routing.KindQuotaExhausted)
	}
	a, _, err = f.store.Get(t.Context(), "g")
	want := map[string]time.Time{
		"third-party": f.now.Add(23*time.Hour + 53*time.Minute + 46*time.Second),
		"gemini":      f.now.Add(22*time.Hour + 11*time.Minute + 47*time.Second),
	}
	if err != nil || !maps.EqualFunc(a.GroupCooldowns, want, time.Time.Equal) || !a.CooldownUntil.IsZero() {
		t.Errorf("account = %+v, %v; want the groups resting until %v", a, err, want)
	}
	if want := []string{opus, gemini, gemini}; !slices.Equal(rt.started, want) {
		t.Errorf("started %v, want %v", rt.started, want)
	}
}
