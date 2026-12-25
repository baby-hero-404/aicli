package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/aiclimock"
	"github.com/baby-hero-404/aicli/conversation"
	convstore "github.com/baby-hero-404/aicli/conversation/filestore"
	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// host is a configuration whose CLIs are fakes. Every command opens it again, as another process would.
type host struct {
	*testing.T
	runner   *aiclimock.Runner
	accounts account.Store
	config   string
	stderr   string
	tools    map[string]string // host-installed CLIs
}

const testConfig = `{
	"subject": {"user": "alice", "admin": ADMIN},
	"account_store": "DIR/accounts", "state": "DIR/state",
	"providers": [{"name": "codex", "raw_efforts": {"brook": ["high"]}}, {"name": "claude"}],
	"tasks": {"repo": {"workspace": "DIR/work", "timeout": "5m"}},
	"switch_to": ["claude"],
	"model_rules": [
		{"cli": "codex", "id": "brook", "canonical": "brook", "tier": "medium"},
		{"cli": "codex", "id": "atlas", "canonical": "atlas", "tier": "high"},
		{"cli": "claude", "id": "atlas-v2", "canonical": "atlas", "tier": "high"}
	]
}`

func newHost(t *testing.T, admin string) *host {
	t.Helper()
	dir := t.TempDir()
	entry := func(id string) model.Entry {
		return model.Entry{ID: id, Efforts: model.Observe([]string{"low", "high"})}
	}
	h := &host{T: t, config: filepath.Join(dir, "config.json"), runner: &aiclimock.Runner{Models: map[string][]model.Entry{
		"x": {entry("brook"), entry("atlas")}, "c": {entry("atlas-v2")},
	}}}
	if err := os.WriteFile(h.config, []byte(strings.NewReplacer("DIR", dir, "ADMIN", admin).Replace(testConfig)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := filestore.New(filepath.Join(dir, "accounts"), nil)
	if err != nil {
		t.Fatal(err)
	}
	h.accounts = store
	h.put("x", "cli:codex", "openai_codex")
	h.put("c", "cli:claude", "claude_code")
	return h
}

func (h *host) put(id, provider, profile string) {
	h.Helper()
	if _, err := h.accounts.Put(h.Context(), account.Account{ID: id, Provider: provider, Profile: profile},
		&account.Credentials{Files: map[string][]byte{"login": []byte(id)}}, account.PutCreate); err != nil {
		h.Fatal(err)
	}
}

// signIn adds a login with the models of another one.
func (h *host) signIn(id, provider, profile, like string) {
	h.Helper()
	h.runner.Models[id] = h.runner.Models[like]
	h.put(id, provider, profile)
	h.want(exitOK, "", "", "models", "refresh", id)
}

func (h *host) run(line ...string) (int, string) {
	h.Helper()
	return h.runIn(h.Context(), "", line...)
}

func (h *host) runIn(ctx context.Context, stdin string, line ...string) (int, string) {
	h.Helper()
	name, rest, ok := findCommand(line)
	if !ok {
		h.Fatalf("%q is no command", line)
	}
	var stdout, stderr bytes.Buffer
	code := runTerminal(ctx, name, rest, strings.NewReader(stdin), &stdout, &stderr, deps{
		getenv:           func(n string) (string, bool) { return h.config, n == configEnv },
		newRuntime:       func(dockerrt.Config) (sandbox.Runtime, error) { return &sandboxmock.Runtime{}, nil },
		openAccountStore: func(dir string) (account.Store, error) { return filestore.New(dir, nil) },
		newRunner:        func(sandbox.Runtime) aicli.Runner { return h.runner },
		hostTools:        func() (map[string]string, error) { return h.tools, nil },
	})
	h.stderr = stderr.String()
	return code, stdout.String()
}

func (h *host) want(code int, stdout, stderr string, line ...string) {
	h.Helper()
	got, out := h.run(line...)
	if got != code || !strings.Contains(out, stdout) || !strings.Contains(h.stderr, stderr) {
		h.Errorf("%q: exit %d, stdout %q, stderr %q; want %d, %q, %q", line, got, out, h.stderr, code, stdout, stderr)
	}
}

// A CLI installed on the machine replaces the one of the image, and an old one has no record. The error
// does not know, so the terminal says which ones are used.
func TestTerminalNamesInstalledTools(t *testing.T) {
	const note = "note: codex 0.175.0, installed on this machine"
	h := newHost(t, "true")
	h.tools = map[string]string{"codex": "0.175.0"}
	h.want(exitRunFail, "", note, "ask", "hi") // catalog_unavailable
	h.want(exitUsageErr, "", "invalid_request", "ask", "--effort", "extreme", "hi")
	if strings.Contains(h.stderr, "note:") {
		t.Errorf("the note is beside an error that has nothing to do with it: %q", h.stderr)
	}
	h.tools = nil
	h.want(exitRunFail, "", "catalog_unavailable", "ask", "hi")
	if strings.Contains(h.stderr, "note:") {
		t.Errorf("a note without an installed tool: %q", h.stderr)
	}
}

func TestTerminalCommands(t *testing.T) {
	h := newHost(t, "true")
	h.want(exitRunFail, "", "catalog_unavailable", "ask", "hi")
	h.want(exitOK, "", "", "models", "refresh", "x")
	h.want(exitOK, "", "", "models", "refresh", "c")
	h.want(exitOK, "atlas-v2", "", "models", "list")
	h.want(exitOK, `"raw_id": "brook"`, "", "models", "list", "--json", "--for", "jobs")
	h.want(exitOK, "atlas-v2", "", "models", "list", "--for", "chat")
	h.want(exitUsageErr, "", "ask jobs chat", "models", "list", "--for", "all")

	h.want(exitOK, "re: hi", "codex brook", "ask", "hi")
	h.want(exitOK, "re: hi", "codex atlas", "ask", "--tier", "high", "hi")
	h.want(exitOK, "re: hi", "claude atlas-v2 (atlas), high, effort high", "ask", "--provider", "claude", "--model", "atlas", "--effort", "high", "hi")
	h.want(exitOK, "re: hi", "effort high", "ask", "--provider", "codex", "--raw-model", "brook", "--raw-effort", "high", "hi")
	h.want(exitOK, `"raw_model": "atlas-v2"`, "", "ask", "--json", "--profile", "claude_code_notools", "hi")
	if code, out := h.runIn(t.Context(), "from stdin", "ask"); code != exitOK || !strings.Contains(out, "re: from stdin") {
		t.Errorf("%d %q", code, out)
	}

	h.want(exitUsageErr, "", "invalid_request", "ask", "--effort", "extreme", "hi")
	h.want(exitUsageErr, "", "invalid_request", "ask", "two", "words")
	h.want(exitUsageErr, "", "selection_conflict", "ask", "--provider", "codex", "--profile", "claude_code_notools", "hi")
	h.want(exitUsageErr, "", "flag provided but not defined", "ask", "--args", "--dangerous", "hi")
	h.want(exitRunFail, "", "no_eligible_route", "ask", "--provider", "codex", "--raw-model", "atlas", "--raw-effort", "high", "hi")
	h.want(exitRunFail, "", "forbidden", "run", "--task", "other", "hi")
	h.want(exitOK, "re: fix", "", "run", "--task", "repo", "fix")
	h.want(exitUsageErr, "", "unknown command", "conversation", "steal")
	h.want(exitUsageErr, "", "unknown command", "sing")
}

func TestTerminalMarksModelsThatRunOnlyWhenNamed(t *testing.T) {
	h := newHost(t, "true")
	b, err := os.ReadFile(h.config)
	if err != nil {
		t.Fatal(err)
	}
	rule := `"id": "brook", "canonical": "brook", "tier": "medium"`
	if err := os.WriteFile(h.config, []byte(strings.Replace(string(b), rule, rule+`, "only_named": true`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	h.want(exitOK, "", "", "models", "refresh", "x")
	h.want(exitOK, "only when named", "", "models", "list")
	h.want(exitOK, "re: hi", "codex atlas", "ask", "hi")
	h.want(exitOK, "re: hi", "codex brook", "ask", "--model", "brook", "hi")
}

func TestTerminalListsTheAttemptsOfAFailedCall(t *testing.T) {
	h := newHost(t, "true")
	h.run("models", "refresh", "x")
	h.run("models", "refresh", "c")
	h.runner.Ask = func(run.OneShotRequest) *run.OneShotResult {
		return &run.OneShotResult{ErrorKind: run.ErrorKindQuota}
	}
	h.want(exitRunFail, "", "quota_exhausted", "ask", "hi")
	for _, want := range []string{"attempt 1: codex brook: quota_exhausted", "attempt 2: codex atlas: quota_exhausted", "attempt 3: claude atlas-v2: quota_exhausted"} {
		if !strings.Contains(h.stderr, want) {
			t.Errorf("no %q in\n%s", want, h.stderr)
		}
	}
}

func TestTerminalLogsAttemptsWithV(t *testing.T) {
	h := newHost(t, "true")
	h.run("models", "refresh", "x")
	h.want(exitOK, "re: hi", "dispatch: attempt", "ask", "-v", "hi")
	if h.want(exitOK, "re: hi", "", "ask", "hi"); strings.Contains(h.stderr, "dispatch: attempt") {
		t.Errorf("logged without -v: %s", h.stderr)
	}
}

func TestTerminalConversation(t *testing.T) {
	h := newHost(t, "true")
	h.run("models", "refresh", "x")
	h.run("models", "refresh", "c")
	code, out := h.run("conversation", "create", "--task", "repo", "--title", "t")
	id := strings.TrimSpace(out)
	if code != exitOK || id == "" {
		t.Fatalf("%d %q %s", code, out, h.stderr)
	}
	h.want(exitOK, "re: one", "codex brook", "conversation", "send", "--message-id", "m1", id, "one")
	h.want(exitOK, "re: one", "", "conversation", "send", "--message-id", "m1", id, "one")
	h.want(exitOK, `"text": "re: two"`, "", "conversation", "send", "--json", id, "two")
	jobs := h.runner.Jobs()
	if len(jobs) != 2 || jobs[1].ResumeSessionID != "native-1" {
		t.Fatalf("%d jobs, second resumes %q", len(jobs), jobs[len(jobs)-1].ResumeSessionID)
	}
	h.want(exitUsageErr, "", "invalid_request", "conversation", "send")
	h.want(exitRunFail, "", "not_found", "conversation", "send", "nope", "x")

	h.want(exitOK, "", "next message goes to claude", "conversation", "switch", "--provider", "claude", id)
	h.want(exitOK, "", "claude atlas-v2", "conversation", "send", id, "three")
	if last := h.runner.Jobs()[2]; last.ResumeSessionID != "" || !strings.Contains(last.Prompt, "three") || strings.Contains(last.Prompt, "native-") {
		t.Errorf("sent %+v", last)
	}
	h.want(exitRunFail, "", "forbidden", "conversation", "switch", "--provider", "codex", id)

	h.want(exitUsageErr, "", "invalid_request", "conversation", "switch", "--provider", "codex", "--login", "other", id)
	h.want(exitRunFail, "", "no other login", "conversation", "switch", "--login", "other", id)
	h.want(exitRunFail, "", "login_unavailable", "conversation", "switch", "--login", "x", id) // of another provider
	h.signIn("c2", "cli:claude", "claude_code", "c")
	h.want(exitOK, "", "next message goes to another login of claude", "conversation", "switch", "--login", "c2", id)
	h.want(exitOK, `"anotherLogin": true`, "", "conversation", "switch", "--json", "--login", "other", id)
	h.want(exitOK, "", "told the whole conversation", "conversation", "send", id, "on another login")
	if last := h.runner.Jobs()[3]; string(last.CredentialFiles["login"]) != "c2" || last.ResumeSessionID != "" || !strings.Contains(last.Prompt, "> three\n") {
		t.Errorf("sent %+v", last)
	}
	h.want(exitOK, `"text": "re: again"`, "", "conversation", "send", "--json", id, "again")

	h.runner.Job = func(run.Request) *run.Result {
		return &run.Result{ErrorKind: run.ErrorKindExit, Error: "secret detail"}
	}
	h.want(exitRunFail, "", "cli_failed", "conversation", "send", id, "four")
	if strings.Contains(h.stderr, "secret detail") {
		t.Error("CLI output in the error")
	}
}

func TestInterruptedMessage(t *testing.T) {
	h := newHost(t, "true")
	h.run("models", "refresh", "x")
	_, out := h.run("conversation", "create", "--task", "repo")
	id := strings.TrimSpace(out)
	ctx, stop := context.WithCancel(t.Context())
	h.runner.Job = func(run.Request) *run.Result { stop(); return nil }
	code, _ := h.runIn(ctx, "", "conversation", "send", id, "one")
	if code != exitOK && !strings.Contains(h.stderr, "cancelled") {
		t.Errorf("exit %d: %s", code, h.stderr)
	}
	h.runner.Job = nil
	h.want(exitOK, "re: two", "", "conversation", "send", id, "two") // nothing is left running
}

func TestTerminalSettings(t *testing.T) {
	h := newHost(t, "true")
	var s settingsOutput
	show := func(line ...string) {
		t.Helper()
		code, out := h.run(line...)
		s = settingsOutput{}
		if err := json.Unmarshal([]byte(out), &s); code != exitOK || err != nil {
			t.Fatalf("%q: %d %v %s", line, code, err, h.stderr)
		}
	}
	show("policy", "set", `provider_order=["claude","codex"]`, "tier=high", "tier_fallback=true")
	if s.Revision != 1 || s.Settings.ProviderOrder[0] != "claude" || *s.Settings.Tier != model.High || !*s.Settings.TierFallback {
		t.Errorf("%+v", s)
	}
	show("preferences", "set", "tier=medium")
	show("preferences", "show")
	if *s.Effective.Tier != model.Medium || s.Sources["tier"] != "personal" || s.Sources["provider_order"] != "administrator" {
		t.Errorf("%+v", s)
	}
	show("preferences", "set", "--reset", "tier")
	if *s.Effective.Tier != model.High {
		t.Errorf("%+v", s)
	}
	h.want(exitRunFail, "", "conflict", "policy", "set", "--revision", "0", "tier=low")
	h.want(exitUsageErr, "", "invalid_request", "policy", "set", "speed=9")
	h.want(exitUsageErr, "", "invalid_request", "policy", "set")
	h.want(exitUsageErr, "", "invalid_request", "policy", "set", "tier")

	u := newHost(t, "false")
	u.want(exitRunFail, "", "forbidden", "policy", "set", "tier=low")
	u.want(exitRunFail, "", "forbidden", "models", "refresh", "x")
	u.want(exitOK, "", "", "preferences", "set", "effort=low")
}

// What a CLI says before and after a tool are two messages.
func TestTerminalSeparatesTextAroundATool(t *testing.T) {
	h := newHost(t, "true")
	h.run("models", "refresh", "x")
	h.runner.Job = func(req run.Request) *run.Result {
		tool := &stream.Tool{Name: "shell", Summary: "ls"}
		for _, e := range []stream.Event{
			{Kind: stream.KindToolUse, Tool: tool}, {Kind: stream.KindAssistantText, Text: "I will "}, {Kind: stream.KindAssistantText, Text: "look."},
			{Kind: stream.KindToolUse, Tool: tool}, {Kind: stream.KindToolResult, Tool: tool}, {Kind: stream.KindToolUse, Tool: tool},
			{Kind: stream.KindAssistantText, Text: "ok"}, {Kind: stream.KindToolUse, Tool: tool},
		} {
			req.OnEvent(e)
		}
		return &run.Result{Success: true, SessionID: "s", FinalMessage: "ok"}
	}
	_, id := h.run("conversation", "create", "--task", "repo")
	id = strings.TrimSpace(id)
	if code, out := h.run("conversation", "send", id, "one"); code != exitOK || out != "I will look.\n\nok\n" {
		t.Errorf("exit %d, %q", code, out)
	}
	h.want(exitOK, `"text": "I will look.\n\nok"`, "", "conversation", "send", "--json", id, "two")
}

func TestReadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	for name, tt := range map[string]struct{ content, want string }{
		"no subject":   {`{"account_store":"/a","state":"/s"}`, "subject is required"},
		"relative":     {`{"subject":{},"account_store":"a","state":"/s"}`, "absolute"},
		"unknown":      {`{"subject":{},"account_store":"/a","state":"/s","args":["-x"]}`, "unknown field"},
		"relative job": {`{"subject":{},"account_store":"/a","state":"/s","tasks":{"t":{"workspace":"."}}}`, "absolute"},
		"duration":     {`{"subject":{},"account_store":"/a","state":"/s","text_timeout":5}`, "30m"},
		"two":          {`{"subject":{},"account_store":"/a","state":"/s"}{}`, "follows"},
	} {
		if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readConfig(path); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"subject":{},"account_store":"/a","state":"/s","providers":[{"name":"codex"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := readConfig(path)
	if err != nil || len(c.Providers) != 1 || c.Providers[0].Text != "openai_codex_notools" {
		t.Errorf("%+v %v", c, err)
	}
}

// Nothing was ever listed: only the configuration's own list says what the login has.
func TestStaticModels(t *testing.T) {
	h := newHost(t, "false")
	data, err := os.ReadFile(h.config)
	if err != nil {
		t.Fatal(err)
	}
	static := `"static_models": [{"cli": "codex", "version": "1.0.0", "models": [{"id": "brook"}]}], "model_rules"`
	if err := os.WriteFile(h.config, []byte(strings.Replace(string(data), `"model_rules"`, static, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	h.want(exitRunFail, "", "catalog_unavailable", "ask", "hi") // the sign-in was not noted
	dir := filepath.Dir(h.config)
	store, err := filestore.New(filepath.Join(dir, "accounts"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := modelstore.New(filepath.Join(dir, "state", "models"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := discovery.New(discovery.Config{Accounts: store, Cache: cache, Runner: h.runner})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SignedIn(t.Context(), "x"); err != nil { // what aicli-auth --models does
		t.Fatal(err)
	}
	h.want(exitOK, "re: hi", "codex brook", "ask", "hi")
	h.want(exitOK, "static", "", "models", "list")
}

// The process that ran a message died and its turn expires only after the message is repeated.
func TestRepeatedMessageOfADeadProcess(t *testing.T) {
	h := newHost(t, "true")
	h.run("models", "refresh", "x")
	_, out := h.run("conversation", "create", "--task", "repo")
	id := strings.TrimSpace(out)
	store, err := convstore.New(filepath.Join(filepath.Dir(h.config), "state", "conversations"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.LoadRoute(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	dead := conversation.Turn{ID: "dead", ConversationID: id, ClientMessageID: "m1", LeaseUntil: time.Now().Add(time.Second)}
	if _, err := store.ClaimRoutedTurn(t.Context(), dead, r.Revision); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	code, _ := h.runIn(ctx, "", "conversation", "send", "--message-id", "m1", id, "one")
	if ctx.Err() != nil || code != exitRunFail || !strings.Contains(h.stderr, "interrupted") {
		t.Errorf("exit %d, %v: %s", code, ctx.Err(), h.stderr)
	}
	h.want(exitOK, "re: two", "", "conversation", "send", id, "two")
}
