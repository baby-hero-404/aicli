package aicli

import (
	"context"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/pintest"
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
	for _, tt := range []struct {
		name    string
		version string
		onEvent func(stream.Event)
		opts    []Option
		allow   bool
		want    routing.Kind
	}{
		{"without a callback", "0.179.0", nil, nil, false, ""},
		{"with a callback", "0.179.0", func(stream.Event) {}, nil, false, ""},
		{"with a schema", "0.179.0", nil, []Option{schema}, false, ""},
		{"on the version of the base image", pintest.Version("openai_codex_notools"), func(stream.Event) {}, []Option{schema}, false, ""},
		{"no record of the version", "0.178.0", nil, nil, false, routing.KindUnsupportedCapability},
		{"no record, allowed", "0.178.0", nil, []Option{schema}, true, ""},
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
	for _, version := range []string{"0.179.0", "0.178.0"} {
		f, rt := newRealFixture(t, version, nil)
		_, err := f.ask()
		kind(t, err, routing.KindUnsupportedCapability)
		if len(rt.Requests()) != 0 {
			t.Errorf("%s: a CLI was started", version)
		}
		if cat, err := f.client.Catalog(t.Context(), routing.OpAsk); err != nil || len(cat.Providers[0].Models) != 0 {
			t.Errorf("%s: %+v, %v", version, cat, err)
		}
	}
	f, rt := newRealFixture(t, pintest.Version("openai_codex_notools"), nil)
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
