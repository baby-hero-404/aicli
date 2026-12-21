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
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/capture/wsgorilla"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// demoRuntime replaces only the vendor process. The normal runner still builds
// argv, stages the prompt and decodes native events for the conversation API.
type demoRuntime struct{ sandbox.StubRuntime }

func (demoRuntime) Run(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	if err := sandbox.ValidateRequest(req, sandbox.NetworkModeBridge); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(req.StateDir, "prompt.md"))
	if err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(string(b))
	id := "demo-" + req.TaskID
	resumed := strings.Contains(strings.Join(req.Command, " "), id)
	if prompt == "/expire" && resumed {
		id = "expired"
	}
	answer := "First turn"
	if resumed {
		answer = "Session resumed"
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
	lines := demoLines(req.Profile, id, answer, prompt)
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

func demoLines(ref, id, answer, scenario string) []string {
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	usage := `{"input_tokens":12,"output_tokens":8,"total_tokens":20}`
	tools := scenario == "/tools"
	switch ref {
	case "openai_codex":
		lines := []string{`{"type":"thread.started","thread_id":` + quote(id) + `}`}
		if tools {
			lines = append(lines, `{"type":"item.started","item":{"type":"command_execution","command":"ls"}}`, `{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"README.md","exit_code":0}}`)
		}
		return append(lines, `{"type":"item.completed","item":{"type":"agent_message","text":`+quote(answer)+`}}`, `{"type":"turn.completed","usage":`+usage+`}`)
	case "claude_code":
		lines := []string{`{"type":"system","subtype":"init","session_id":` + quote(id) + `}`}
		if tools {
			lines = append(lines, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"1","name":"Read","input":{"file":"README.md"}}]}}`, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"1","content":"README.md"}]}}`)
		}
		denied := "[]"
		if scenario == "/denied" {
			denied = `[{"tool_name":"Read","tool_input":{"file":"private.txt"}}]`
		}
		return append(lines, `{"type":"assistant","message":{"content":[{"type":"text","text":`+quote(answer)+`}]}}`, `{"type":"result","subtype":"success","session_id":`+quote(id)+`,"permission_denials":`+denied+`,"usage":`+usage+`}`)
	default:
		lines := []string{`{"event":"init","conversation_id":` + quote(id) + `}`}
		if tools {
			lines = append(lines, `{"event":"step_update","step_update":{"step_type":"tool","state":"ACTIVE","tool_name":"Read"}}`, `{"event":"step_update","step_update":{"step_type":"tool","state":"DONE","tool_name":"Read","tool_info":{"output":"README.md"}}}`)
		}
		return append(lines, `{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":`+quote(answer)+`}}`, `{"event":"result","result":{"status":"SUCCESS","conversation_id":`+quote(id)+`,"usage":`+usage+`}}`)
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
		if r.Header.Get("X-Demo-User") == "" {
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
	probe := text("codex-cli 0.177.3")
	ok := text(strings.Join(demoLines("openai_codex", "demo", "Done "+key, ""), "\n"))
	for _, tc := range []struct {
		name, want string
		result     *sandbox.CommandResult
	}{
		{"One-shot · model, schema & redaction", "redacted", ok},
		{"No-tools · unexpected tool", "error", text(strings.Join(demoLines("openai_codex", "demo", "done", "/tools"), "\n"))},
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
			} else if calls := rt.Requests(); len(calls) == 2 && res.SchemaApplied && res.FinalMessage == "Done [REDACTED]" && res.ToolVersions["codex"] == "0.177.3" {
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
	p, _ := profile.Lookup(ref)
	for i, id := range []string{"primary", "backup"} {
		_, err := store.Put(ctx, account.Account{ID: id, Provider: p.CredentialProvider, Profile: ref, Priority: i}, &account.Credentials{Env: map[string]string{"ANTHROPIC_API_KEY": "fixture-" + id}}, account.PutCreate)
		if err != nil {
			return "setup failed"
		}
	}
	claudeProbe := &sandbox.CommandResult{Stdout: "2.1.348 (Claude Code)"}
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{
		claudeProbe,
		{ExitCode: 1, Stderr: "usage limit reached"},
		claudeProbe,
		{Stdout: strings.Join(demoLines("claude_code", "demo", "ok", ""), "\n")},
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
		p, ok := profile.Lookup(acc.Profile)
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
