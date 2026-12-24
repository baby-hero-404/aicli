// Package aiclimock provides an aicli.Client whose CLIs are fakes, for tests of code that uses a Client.
// Nothing runs and nothing is asked over the network.
package aiclimock

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/conversation"
	convmem "github.com/baby-hero-404/aicli/conversation/memstore"
	"github.com/baby-hero-404/aicli/discovery"
	cachemem "github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/routing"
	policymem "github.com/baby-hero-404/aicli/routing/memstore"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

// Version is the version of every fake CLI.
const Version = "1.0.0"

// Runner is an aicli.Runner that answers "re: <prompt>". The zero value works; change the fields only
// while nothing runs.
type Runner struct {
	// Models are what each account offers, by account ID.
	Models map[string][]model.Entry
	// Ask and Job, if set, decide the outcome of a call; nil results mean the default answer.
	Ask func(run.OneShotRequest) *run.OneShotResult
	Job func(run.Request) *run.Result

	mu       sync.Mutex
	sessions int
	asked    []run.OneShotRequest
	jobs     []run.Request
}

var _ aicli.Runner = (*Runner)(nil)

// Asked and Jobs return the calls so far.
func (r *Runner) Asked() []run.OneShotRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]run.OneShotRequest(nil), r.asked...)
}

// Jobs returns the jobs and conversation turns so far.
func (r *Runner) Jobs() []run.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]run.Request(nil), r.jobs...)
}

// CLIVersion implements aicli.Runner.
func (*Runner) CLIVersion(context.Context, run.CLITarget) (string, error) { return Version, nil }

// ModelEvidence implements aicli.Runner.
func (*Runner) ModelEvidence(string, string) (cli.ModelEvidence, error) {
	return cli.ModelEvidence{Safe: true, Efforts: map[string]model.Effort{"low": model.EffortLow, "high": model.EffortHigh}}, nil
}

// ListModels implements aicli.Runner. The login file holds the account's ID.
func (r *Runner) ListModels(_ context.Context, req run.ModelsRequest) (*run.ModelsResult, error) {
	id := ""
	for _, v := range req.CredentialFiles {
		id = v
	}
	return &run.ModelsResult{Version: Version, Listing: model.Listing{Source: model.SourceLive, Models: r.Models[id]}}, nil
}

// Evidence implements aicli.Runner: everything is recorded, except that sessions go to other logins.
func (*Runner) Evidence(ref, _ string) cli.Evidence {
	if p, _ := profileset.Lookup(ref); p.Role == profile.RoleText {
		return cli.Evidence{Text: true, Schema: true}
	}
	return cli.Evidence{Agent: true, Stream: true, Schema: true, Resume: true, ResumeModel: true, ResumeEffort: true}
}

// Adapter implements aicli.Runner.
func (*Runner) Adapter(string) cli.Adapter { return nil }

// OneShot implements aicli.Runner.
func (r *Runner) OneShot(_ context.Context, req run.OneShotRequest) (*run.OneShotResult, error) {
	r.mu.Lock()
	r.asked = append(r.asked, req)
	r.mu.Unlock()
	if r.Ask != nil {
		if res := r.Ask(req); res != nil {
			return res, nil
		}
	}
	return &run.OneShotResult{Success: true, FinalMessage: "re: " + req.Prompt, SchemaApplied: len(req.OutputSchema) > 0}, nil
}

// Run implements aicli.Runner.
func (r *Runner) Run(_ context.Context, req run.Request) (*run.Result, error) {
	r.mu.Lock()
	r.jobs = append(r.jobs, req)
	id := req.ResumeSessionID
	if id == "" {
		r.sessions++
		id = fmt.Sprintf("native-%d", r.sessions)
	}
	r.mu.Unlock()
	if req.OnSession != nil {
		req.OnSession(id)
	}
	if r.Job != nil {
		if res := r.Job(req); res != nil {
			return res, nil
		}
	}
	answer := "re: " + req.Prompt
	if req.OnEvent != nil {
		req.OnEvent(stream.Event{Kind: stream.KindAssistantText, Text: answer})
	}
	return &run.Result{Success: true, SessionID: id, FinalMessage: answer}, nil
}

// Host is a Client with the stores behind it.
type Host struct {
	Client *aicli.Client
	Runner *Runner
	// Accounts holds "x", a Codex login with the models brook (medium), atlas (high) and reed (low), and
	// "c", a Claude login with spring (medium) and atlas-v2, which is atlas.
	Accounts *accountmock.Store
	Models   *discovery.Service
}

// New returns a Host. The caller is whoever aicli.SubjectFromContext finds, "repo" is the only task, and
// every provider may be switched to. change, if not nil, edits the configuration first.
func New(t testing.TB, change func(*aicli.Config)) *Host {
	t.Helper()
	fatal := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	entry := func(id string) model.Entry {
		return model.Entry{ID: id, Name: "Label of " + id, Efforts: model.Observe([]string{"low", "high"})}
	}
	h := &Host{Accounts: accountmock.New(nil), Runner: &Runner{Models: map[string][]model.Entry{
		"x": {entry("brook"), entry("atlas"), entry("reed")}, "c": {entry("spring"), entry("atlas-v2")},
	}}}
	rule := func(cliName, id, canonical string, tier model.Tier) model.Rule {
		return model.Rule{CLI: cliName, ID: id, Class: model.Class{Canonical: canonical, Tier: tier}}
	}
	rules, err := model.NewRules(
		rule("codex", "brook", "brook", model.Medium), rule("codex", "atlas", "atlas", model.High), rule("codex", "reed", "reed", model.Low),
		rule("claude", "spring", "spring", model.Medium), rule("claude", "atlas-v2", "atlas", model.High),
	)
	fatal(err)
	h.Models, err = discovery.New(discovery.Config{Accounts: h.Accounts, Cache: cachemem.New(), Runner: h.Runner, Rules: rules, Logger: slog.New(slog.DiscardHandler)})
	fatal(err)
	for id, ref := range map[string][2]string{"x": {"cli:codex", "openai_codex"}, "c": {"cli:claude", "claude_code"}} {
		_, err := h.Accounts.Put(context.Background(), account.Account{ID: id, Provider: ref[0], Profile: ref[1]},
			&account.Credentials{Files: map[string][]byte{"login": []byte(id)}}, account.PutCreate)
		fatal(err)
		fatal(h.Models.Refresh(context.Background(), id))
	}
	work, state := t.TempDir(), filepath.Join(t.TempDir(), "sessions")
	cfg := aicli.Config{
		Runner: h.Runner, Accounts: h.Accounts, Models: h.Models, Identity: aicli.SubjectFromContext, Policy: policymem.New(),
		Providers: []aicli.Provider{{Name: "codex", Text: "openai_codex_notools", Agent: "openai_codex"}, {Name: "claude", Text: "claude_code_notools", Agent: "claude_code"}},
		BusyGrace: time.Millisecond,
		Workspace: func(_ context.Context, _ account.Subject, task, _ string) (aicli.Task, error) {
			if task != "repo" {
				return aicli.Task{}, routing.Fail(routing.KindForbidden, "you may not work on this task")
			}
			return aicli.Task{Workspace: work}, nil
		},
		Conversations: &conversation.Config{
			Store: convmem.New(), CancelPoll: 10 * time.Millisecond, EventPoll: 10 * time.Millisecond,
			Routing: &conversation.Routing{StateRoot: state, Transfer: &conversation.Transfer{
				Grant: func(context.Context, conversation.Principal, conversation.Conversation, string) (bool, error) {
					return true, nil
				},
			}},
		},
	}
	if change != nil {
		change(&cfg)
	}
	h.Client, err = aicli.NewClient(cfg)
	fatal(err)
	t.Cleanup(func() {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := h.Client.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return h
}
