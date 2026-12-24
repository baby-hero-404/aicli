package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/capture/wsgorilla"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// demoVersion returns the CLI version simulated for profileRef. It is the version the
// CLI's text profile is pinned to, so run.Runner's version checks pass; a CLI without a pin gets a made-up one.
func demoVersion(profileRef string) string {
	p, ok := profileset.Lookup(strings.TrimSuffix(profileRef, "_notools") + "_notools")
	if !ok || p.PinnedVersion == "" {
		return "1.0.0"
	}
	return p.PinnedVersion
}

func demoVersionOutput(cmd string) string {
	switch filepath.Base(cmd) {
	case "claude":
		return demoVersion("claude_code") + " (Claude Code)\n"
	case "codex":
		return "codex-cli " + demoVersion("openai_codex") + "\n"
	case "agy":
		return demoVersion("antigravity") + "\n"
	default:
		return "0.0.0-demo\n"
	}
}

// demoRuntime replaces only the vendor process. The normal runner still builds
// argv, stages the prompt and decodes native events for aicli.Client.
type demoRuntime struct {
	sandbox.StubRuntime
	mu       sync.Mutex
	turns    map[string]int // by session
	sessions int
}

// demoSessionID finds the session that a command resumes. It must match nothing else a command holds,
// such as the names of the demo models.
var demoSessionID = regexp.MustCompile(`demo-session-[0-9]+`)

// session returns the session that command resumes, or a new one.
func (d *demoRuntime) session(command []string) (id string, resumed bool) {
	if id = demoSessionID.FindString(strings.Join(command, " ")); id != "" {
		return id, true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions++
	return fmt.Sprintf("demo-session-%d", d.sessions), false
}

// turn returns how many turns a session has had, with the one that starts now.
func (d *demoRuntime) turn(session string, resumed bool) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.turns == nil {
		d.turns = map[string]int{}
	}
	if !resumed {
		d.turns[session] = 0
	}
	d.turns[session]++
	return d.turns[session]
}

func (d *demoRuntime) Run(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	if req.InternalProbe && len(req.Command) >= 2 && req.Command[len(req.Command)-1] == "--version" {
		return &sandbox.CommandResult{Stdout: demoVersionOutput(req.Command[0]), NetworkMode: req.NetworkMode}, nil
	}
	if err := sandbox.ValidateRequest(req, sandbox.NetworkModeBridge); err != nil {
		return nil, err
	}
	var prompt string
	if req.Stdin != nil {
		prompt = strings.TrimSpace(string(req.Stdin))
	} else {
		b, err := os.ReadFile(filepath.Join(req.StateDir, "prompt.md"))
		if err != nil {
			return nil, err
		}
		prompt = strings.TrimSpace(string(b))
	}
	id, resumed := d.session(req.Command)
	if prompt == "/expire" && resumed {
		id = "expired"
	}
	answer := "First turn"
	if resumed {
		answer = "Session resumed"
	}
	if isText(req.Profile) {
		answer = "Simulated reply"
	}
	answer += " · " + req.Profile + "\n"
	switch prompt {
	case "/slow":
		answer += "This reply takes 15 seconds. Cancel it to test interruption.\n"
	case "/tools":
		answer += "The simulated read returned one file."
	case "/denied":
		answer += "The simulated tool request was denied."
	case "/quota", "/auth", "/broken":
		answer += "Simulating " + prompt + "…"
	default:
		answer += "Echo: " + prompt
	}
	lines := demoLines(req.Profile, id, answer, prompt, d.turn(id, resumed))
	res := &sandbox.CommandResult{NetworkMode: sandbox.NetworkModeBridge}
	var stdout strings.Builder
	for i, line := range lines {
		if i == len(lines)-1 {
			switch prompt {
			case "/quota":
				res.ExitCode, res.Stderr = 1, "429 rate limit exceeded: RESOURCE_EXHAUSTED"
				continue
			case "/auth":
				res.ExitCode, res.Stderr = 1, "401 Unauthorized: not logged in"
				continue
			case "/broken":
				line = `{"incomplete":`
			}
		}
		delay := 120 * time.Millisecond
		if i == 0 {
			delay = 0
		}
		if prompt == "/slow" && i == len(lines)-1 {
			delay = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		stdout.WriteString(line + "\n")
		if req.Output != nil {
			if _, err := io.WriteString(req.Output, line+"\n"); err != nil {
				return nil, err
			}
		}
	}
	res.Stdout = stdout.String()
	return res, nil
}

func isText(ref string) bool {
	p, _ := profileset.Lookup(ref)
	return p.Role == profile.RoleText
}

// demoLines is the output of a CLI for the given turn of a session. Every turn costs 12 + 8 tokens; Codex
// reports the running total of its session, the other two CLIs only the turn.
func demoLines(ref, id, answer, scenario string, turn int) []string {
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	usage := func(turns int) string {
		return fmt.Sprintf(`{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d}`, 12*turns, 8*turns, 20*turns)
	}
	tools := scenario == "/tools"
	switch strings.TrimSuffix(ref, "_notools") {
	case "openai_codex":
		lines := []string{`{"type":"thread.started","thread_id":` + quote(id) + `}`}
		if tools {
			lines = append(lines, `{"type":"item.started","item":{"type":"command_execution","command":"ls"}}`, `{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"README.md","exit_code":0}}`)
		}
		return append(lines, `{"type":"item.completed","item":{"type":"agent_message","text":`+quote(answer)+`}}`, `{"type":"turn.completed","usage":`+usage(turn)+`}`)
	case "claude_code":
		lines := []string{`{"type":"system","subtype":"init","session_id":` + quote(id) + `}`}
		if tools {
			lines = append(lines, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"1","name":"Read","input":{"file":"README.md"}}]}}`, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"1","content":"README.md"}]}}`)
		}
		denied := "[]"
		if scenario == "/denied" {
			denied = `[{"tool_name":"Read","tool_input":{"file":"private.txt"}}]`
		}
		return append(lines, `{"type":"assistant","message":{"content":[{"type":"text","text":`+quote(answer)+`}]}}`, `{"type":"result","subtype":"success","session_id":`+quote(id)+`,"permission_denials":`+denied+`,"usage":`+usage(1)+`}`)
	default:
		lines := []string{`{"event":"init","conversation_id":` + quote(id) + `}`}
		if tools {
			lines = append(lines, `{"event":"step_update","step_update":{"step_type":"tool","state":"ACTIVE","tool_name":"Read"}}`, `{"event":"step_update","step_update":{"step_type":"tool","state":"DONE","tool_name":"Read","tool_info":{"output":"README.md"}}}`)
		}
		return append(lines, `{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":`+quote(answer)+`}}`, `{"event":"result","result":{"status":"SUCCESS","conversation_id":`+quote(id)+`,"usage":`+usage(1)+`}}`)
	}
}

type checkResult struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

func mountChecks(mux *http.ServeMux, origins []string) {
	mux.HandleFunc("POST /api/demo/checks", func(w http.ResponseWriter, r *http.Request) {
		if !wsgorilla.OriginAllowed(r, origins) {
			http.Error(w, "origin not allowed", 403)
			return
		}
		if _, err := subjectOf(r); err != nil {
			http.Error(w, "sign in first", 401)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(exampleChecks(ctx))
	})
}

// Only synthetic CLI responses enter these checks. Keep raw results and
// credentials out of the HTTP response, even when a check fails.
func exampleChecks(ctx context.Context) []checkResult {
	var rows []checkResult
	add := func(name, want, got string) { rows = append(rows, checkResult{name, want, got}) }
	const key = "demo-opaque-credential"
	text := func(s string) *sandbox.CommandResult { return &sandbox.CommandResult{Stdout: s} }
	probe := text(strings.TrimSpace(demoVersionOutput("codex")))
	ok := text(strings.Join(demoLines("openai_codex", "demo", "Done "+key, "", 1), "\n"))
	for _, tc := range []struct {
		name, want string
		result     *sandbox.CommandResult
	}{
		{"One-shot · model, schema & redaction", "redacted", ok},
		{"No-tools · unexpected tool", "error", text(strings.Join(demoLines("openai_codex", "demo", "done", "/tools", 1), "\n"))},
		{"Truncated stream", "error", text(`{"type":"turn.started"}`)},
		{"Output limit", "error", &sandbox.CommandResult{Killed: true, OutputLimitExceeded: true, KillReason: sandbox.KillReasonOutputLimit}},
		{"Idle watchdog", "timeout", &sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonIdleTimeout}},
		{"Invalid login", "auth", &sandbox.CommandResult{ExitCode: 1, Stderr: "not logged in"}},
		{"Quota exhausted", "quota", &sandbox.CommandResult{ExitCode: 1, Stderr: "rate limit exceeded"}},
	} {
		rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{probe, tc.result}}
		res, err := (&run.Runner{Runtime: rt}).OneShot(ctx, run.OneShotRequest{Profile: "openai_codex_notools", Prompt: "Example", Model: "demo-model", OutputSchema: json.RawMessage(`{"type":"object"}`), CredentialEnv: map[string]string{"CODEX_API_KEY": key}})
		got := "unexpected result"
		if err == nil && res != nil {
			if !res.Success {
				got = string(res.ErrorKind)
			} else if calls := rt.Requests(); len(calls) == 2 && res.SchemaApplied && res.FinalMessage == "Done [REDACTED]" && res.ToolVersions["codex"] == demoVersion("openai_codex") {
				args := " " + strings.Join(calls[1].Command, " ") + " "
				if strings.Contains(args, " -m demo-model ") && strings.Contains(args, " --output-schema /run/aicli/schema.json ") {
					got = "redacted"
				}
			}
		}
		add(tc.name, tc.want, got)
	}
	unverified := &sandboxmock.Runtime{}
	_, err := (&run.Runner{Runtime: unverified}).OneShot(ctx, run.OneShotRequest{Profile: "antigravity_notools", Prompt: "Example"})
	blocked := func(ok bool) string {
		if ok {
			return "blocked"
		}
		return "unexpected result"
	}
	add("Unverified no-tools profile", "blocked", blocked(errors.Is(err, run.ErrInvalidRequest) && len(unverified.Requests()) == 0))
	_, err = (&run.Runner{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{text("codex-cli 0.0.1")}}}).OneShot(ctx, run.OneShotRequest{Profile: "openai_codex_notools", Prompt: "Example"})
	add("Version mismatch", "blocked", blocked(errors.Is(err, run.ErrVersionMismatch)))
	req := sandbox.CommandRequest{Command: []string{"demo"}, SecretEnv: map[string]string{"EXAMPLE": key}}
	add("Network with secret environment", "blocked", blocked(sandbox.ValidateRequest(req, sandbox.NetworkModeBridge) != nil && sandbox.ValidateRequest(req, sandbox.NetworkModeNone) == nil))
	add("Account rotation & cooldown", "primary → backup", rotationCheck(ctx))
	return rows
}

func rotationCheck(ctx context.Context) string {
	store := accountmock.New(nil)
	const ref = "claude_code_notools"
	p, _ := profileset.Lookup(ref)
	for i, id := range []string{"primary", "backup"} {
		_, err := store.Put(ctx, account.Account{ID: id, Provider: p.CredentialProvider, Profile: ref, Priority: i}, &account.Credentials{Env: map[string]string{"ANTHROPIC_API_KEY": "fixture-" + id}}, account.PutCreate)
		if err != nil {
			return "setup failed"
		}
	}
	claudeProbe := &sandbox.CommandResult{Stdout: demoVersionOutput("claude")}
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{
		claudeProbe,
		{ExitCode: 1, Stderr: "usage limit reached"},
		claudeProbe,
		{Stdout: strings.Join(demoLines("claude_code", "demo", "ok", "", 1), "\n")},
	}}
	var accounts []string
	pool := account.Pool{Store: store, Runner: &run.Runner{Runtime: rt}, Targets: []account.Target{{Profile: ref}}, OnLease: func(l *account.Lease) { accounts = append(accounts, l.Account.ID) }}
	res, err := pool.OneShot(ctx, account.OneShotRequest{Prompt: "test", Timeout: time.Second})
	a, _, getErr := store.Get(ctx, "primary")
	if err != nil || getErr != nil || res == nil || !res.Success || !a.CooldownUntil.After(time.Now()) || a.ActiveLeases != 0 {
		return fmt.Sprintf("%d attempts, failed", len(accounts))
	}
	return strings.Join(accounts, " → ")
}

// demoStore is an in-memory account store with disposable logins for the demo identities:
// a private account each for alice and bob, a group account of their team, and a global pool.
// The demo runtime never reads the logins.
func demoStore(ctx context.Context) (account.Store, error) {
	store := accountmock.New(nil)
	seed := []account.Account{
		{ID: "alice-claude", Profile: "claude_code", Owner: "alice", Scope: account.ScopePrivate, Label: "Alice · personal"},
		{ID: "bob-codex", Profile: "openai_codex", Owner: "bob", Scope: account.ScopePrivate, Label: "Bob · personal"},
		{ID: "team-agy", Profile: "antigravity", Scope: account.ScopeGroup, Groups: []string{"team"}, Label: "Team"},
		{ID: "pool-claude-1", Profile: "claude_code", Scope: account.ScopeGlobal, Priority: 10, Label: "Shared Claude 1"},
		{ID: "pool-claude-2", Profile: "claude_code", Scope: account.ScopeGlobal, Priority: 20, Label: "Shared Claude 2"},
		{ID: "pool-codex", Profile: "openai_codex", Scope: account.ScopeGlobal, Priority: 10, Label: "Shared Codex"},
		{ID: "pool-agy", Profile: "antigravity", Scope: account.ScopeGlobal, Priority: 10, Label: "Shared Antigravity"},
	}
	for _, acc := range seed {
		p, ok := profileset.Lookup(acc.Profile)
		if !ok || len(p.CredentialFiles) == 0 {
			return nil, fmt.Errorf("demo: profile %q has no login file", acc.Profile)
		}
		acc.Provider = p.CredentialProvider
		creds := &account.Credentials{Files: map[string][]byte{p.CredentialFiles[0]: []byte("demo-login-" + acc.ID)}}
		if _, err := store.Put(ctx, acc, creds, account.PutCreate); err != nil {
			return nil, fmt.Errorf("demo: seed %s: %w", acc.ID, err)
		}
	}
	return store, nil
}

// demoRunner wraps *run.Runner to supply simulated CLI version, evidence and model lists for
// -demo mode only. It is never used with real CLIs or real credentials.
type demoRunner struct {
	runner *run.Runner
}

var _ aicli.Runner = (*demoRunner)(nil)

func (d *demoRunner) Run(ctx context.Context, req run.Request) (*run.Result, error) {
	return d.runner.Run(ctx, req)
}

func (d *demoRunner) OneShot(ctx context.Context, req run.OneShotRequest) (*run.OneShotResult, error) {
	return d.runner.OneShot(ctx, req)
}

func (d *demoRunner) Adapter(profileRef string) cli.Adapter {
	return d.runner.Adapter(profileRef)
}

func (*demoRunner) CLIVersion(_ context.Context, t run.CLITarget) (string, error) {
	return demoVersion(t.Profile), nil
}

func (*demoRunner) Evidence(profileRef, version string) cli.Evidence {
	if version != demoVersion(profileRef) {
		return cli.Evidence{}
	}
	if isText(profileRef) {
		return cli.Evidence{Text: true, Schema: true}
	}
	return cli.Evidence{Agent: true, Stream: true, Schema: true, Resume: true, ResumeModel: true, ResumeEffort: true}
}

func (*demoRunner) ModelEvidence(profileRef, version string) (cli.ModelEvidence, error) {
	if version != demoVersion(profileRef) {
		return cli.ModelEvidence{}, nil
	}
	return cli.ModelEvidence{
		Safe: true,
		Efforts: map[string]model.Effort{
			"low":    model.EffortLow,
			"medium": model.EffortMedium,
			"high":   model.EffortHigh,
			"xhigh":  model.EffortXHigh,
			"max":    model.EffortMax,
		},
	}, nil
}

func (*demoRunner) ListModels(_ context.Context, req run.ModelsRequest) (*run.ModelsResult, error) {
	models := demoModelsForProfile(req.Profile)
	if models == nil {
		return nil, cli.ModelProbeFailure(cli.ModelProbeUnsupported, "no simulated model list for this profile")
	}
	return &run.ModelsResult{
		Version: demoVersion(req.Profile),
		Listing: model.Listing{
			Source: model.SourceLive,
			Models: models,
		},
	}, nil
}

func demoRules() (model.Rules, error) {
	return model.NewRules(
		model.Rule{CLI: "claude", ID: "demo-claude-sonnet", Class: model.Class{Canonical: "demo-sonnet", Tier: model.Medium}},
		model.Rule{CLI: "claude", ID: "demo-claude-opus", Class: model.Class{Canonical: "demo-opus", Tier: model.High}},
		model.Rule{CLI: "codex", ID: "demo-codex-standard", Class: model.Class{Canonical: "demo-standard", Tier: model.Medium}},
		model.Rule{CLI: "codex", ID: "demo-codex-mini", Class: model.Class{Canonical: "demo-mini", Tier: model.Low}},
		model.Rule{CLI: "agy", ID: "demo-agy-default", Class: model.Class{Canonical: "demo-agy", Tier: model.Medium}},
	)
}

func demoModelsForProfile(profile string) []model.Entry {
	switch strings.TrimSuffix(profile, "_notools") {
	case "claude_code":
		return []model.Entry{
			{
				ID:            "demo-claude-sonnet",
				Name:          "Demo Sonnet (simulated)",
				Efforts:       model.Observe([]string{"low", "medium", "high"}),
				DefaultEffort: model.Observe("medium"),
				ContextWindow: model.Observe(int64(200000)),
				InputTypes:    model.Observe([]string{"text"}),
			},
			{
				ID:            "demo-claude-opus",
				Name:          "Demo Opus (simulated)",
				Efforts:       model.Observe([]string{"low", "medium", "high", "max"}),
				DefaultEffort: model.Observe("high"),
				ContextWindow: model.Observe(int64(200000)),
				InputTypes:    model.Observe([]string{"text"}),
			},
			{
				ID:     "demo-claude-hidden",
				Name:   "Demo Hidden Claude (simulated)",
				Hidden: true,
			},
		}
	case "openai_codex":
		return []model.Entry{
			{
				ID:            "demo-codex-standard",
				Name:          "Demo Codex Standard (simulated)",
				Efforts:       model.Observe([]string{"low", "medium", "high"}),
				DefaultEffort: model.Observe("medium"),
				ContextWindow: model.Observe(int64(128000)),
				InputTypes:    model.Observe([]string{"text"}),
			},
			{
				ID:            "demo-codex-mini",
				Name:          "Demo Codex Mini (simulated)",
				Efforts:       model.Observe([]string{"low", "medium"}),
				DefaultEffort: model.Observe("low"),
				ContextWindow: model.Observe(int64(128000)),
				InputTypes:    model.Observe([]string{"text"}),
			},
			{
				ID:     "demo-codex-hidden",
				Name:   "Demo Hidden Codex (simulated)",
				Hidden: true,
			},
		}
	case "antigravity":
		return []model.Entry{
			{
				ID:            "demo-agy-default",
				Name:          "Demo Antigravity (simulated)",
				ContextWindow: model.Observe(int64(128000)),
				InputTypes:    model.Observe([]string{"text"}),
			},
		}
	default:
		return nil
	}
}
