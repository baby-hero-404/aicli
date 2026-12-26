package cli_test

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/agy"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/cli/claude"
	"github.com/baby-hero-404/aicli/cli/codex"
	"github.com/baby-hero-404/aicli/internal/sealed"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
)

func registry(t *testing.T) *cli.Registry {
	t.Helper()
	reg, err := builtin.New()
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// as returns a's capability T, failing the test when the adapter lacks it.
func as[T any](t *testing.T, a cli.Adapter) T {
	t.Helper()
	c, ok := a.(T)
	if !ok {
		t.Fatalf("%s lacks the capability %T", a.Name(), *new(T))
	}
	return c
}

// The vendor signatures moved here from package rules; these are the corpus that pinned them.
func TestRegistry_DetectAuthInvalid(t *testing.T) {
	reg := registry(t)
	cases := []struct {
		name     string
		ref      string
		combined string
		want     rules.AuthInvalidConfidence
	}{
		{"claude_code not logged in", "claude_code", "Not logged in · Please run /login\n", rules.AuthInvalidConfirmed},
		{"claude_code revoked oauth token", "claude_code", "Failed to authenticate. API Error: 401 OAuth access token has been revoked.\n", rules.AuthInvalidConfirmed},
		{"claude_code auth status loggedIn false", "claude_code", `{"loggedIn": false}`, rules.AuthInvalidConfirmed},
		{"claude_code unrelated failure", "claude_code", "SyntaxError: unexpected token", rules.AuthInvalidNone},
		{"antigravity models logged out", "antigravity", "Fetching available models...\nError: Please sign in to view available models. Launch the CLI without arguments to sign in.", rules.AuthInvalidConfirmed},
		{"antigravity print logged out", "antigravity", "Error: authentication interrupted.\nerror: authentication failed or timed out\n" + `{"conversation_id":"","status":"ERROR","error":"authentication failed or timed out"}`, rules.AuthInvalidConfirmed},
		{"antigravity login refused by the server", "antigravity", `error: Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": oauth2: "invalid_grant" "Bad Request"`, rules.AuthInvalidConfirmed},
		{"antigravity refused login inside a JSON summary", "antigravity", `{"status":"ERROR","error":"Eligibility check failed: Post \"https://example.invalid\": oauth2: \"invalid_grant\" \"Bad Request\""}`, rules.AuthInvalidConfirmed},
		{"antigravity reply about invalid_grant", "antigravity", `I fixed the handler so that oauth2: "invalid_grant" is retried once.`, rules.AuthInvalidNone},
		{"antigravity reply quoting the whole error", "antigravity", `{"status":"SUCCESS","response":"You saw: Eligibility check failed: Post x: oauth2: \"invalid_grant\" \"Bad Request\""}`, rules.AuthInvalidNone},
		{"antigravity reply quoting the error summary", "antigravity", `{"status":"SUCCESS","response":"{\"status\":\"ERROR\",\"error\":\"Eligibility check failed: oauth2: \\\"invalid_grant"}`, rules.AuthInvalidNone},
		{"antigravity auth check refused", "antigravity", "Fetching available models...\nError: Eligibility check failed: Post \"https://example.invalid\": oauth2: \"invalid_grant\" \"Bad Request\"", rules.AuthInvalidConfirmed},
		{"codex refresh token refused, plain output", "openai_codex", "ERROR: Your access token could not be refreshed. Please log out and sign in again.", rules.AuthInvalidConfirmed},
		{"codex refresh token refused, turn error", "openai_codex", `{"message":"Your access token could not be refreshed. Please log out and sign in again."}`, rules.AuthInvalidConfirmed},
		{"codex reply quoting the refusal", "openai_codex", "The CLI said: Your access token could not be refreshed. Please log out and sign in again.", rules.AuthInvalidNone},
		{"openai_codex not logged in", "openai_codex", "Error: not logged in, please run codex login", rules.AuthInvalidConfirmed},
		{"codex stdin needs login", "openai_codex_notools", "Please run codex login", rules.AuthInvalidConfirmed},
		{"notools shares its CLI's signatures", "claude_code_notools", "Not logged in", rules.AuthInvalidConfirmed},
		{"known ref, generic phrase only (suspected)", "claude_code", "request failed: 401 unauthorized", rules.AuthInvalidSuspected},
		{"unknown ref matches generic 401 (suspected)", "some_future_tool", "request failed: 401 unauthorized", rules.AuthInvalidSuspected},
		{"unknown ref, no match", "some_future_tool", "panic: nil pointer dereference", rules.AuthInvalidNone},
		{"empty ref matches generic (suspected)", "", "authentication required", rules.AuthInvalidSuspected},
		{"all good, task complete", "claude_code", "all good, task complete", rules.AuthInvalidNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := reg.DetectAuthInvalid(tc.ref, tc.combined); got != tc.want {
				t.Errorf("DetectAuthInvalid(%q, %q) = %v, want %v", tc.ref, tc.combined, got, tc.want)
			}
		})
	}
}

// A genuine failure sits at the end of the output; a phrase in the middle of a long, successful
// transcript must not quarantine a good login.
func TestRegistry_DetectAuthInvalid_TailWindow(t *testing.T) {
	reg := registry(t)
	filler := strings.Repeat("tool_call: read_file(\"src/auth.go\")\n", 200)

	if got := reg.DetectAuthInvalid("claude_code", "Failed to authenticate is what this test asserts: 401 unauthorized.\n"+filler+"Done. All tests pass.\n"); got != rules.AuthInvalidNone {
		t.Errorf("mid-transcript mention flagged: %v", got)
	}
	if got := reg.DetectAuthInvalid("claude_code", filler+"Not logged in · Please run /login\n"); got != rules.AuthInvalidConfirmed {
		t.Errorf("real failure at the tail missed: %v", got)
	}
}

func TestRegistry_DetectQuotaExceeded(t *testing.T) {
	reg := registry(t)
	cases := []struct {
		name     string
		ref      string
		combined string
		exitCode int
		want     bool
		wantDur  time.Duration
	}{
		{"claude_code usage limit", "claude_code", "Error: usage limit reached, please try again later", 1, true, 0},
		{"claude_code session limit no parse", "claude_code", "You've hit your session limit · resets 7:10pm", 1, true, 0},
		{"claude_code unrelated failure", "claude_code", "SyntaxError: unexpected token", 1, false, 0},
		{"openai_codex rate limit", "openai_codex", "OpenAI API error: rate limit exceeded", 1, true, 0},
		{"openai_codex 429", "openai_codex", "request failed with status 429", 1, true, 0},
		{"openai_codex too many requests", "openai_codex", "HTTP 429 Too Many Requests", 1, true, 0},
		{"codex stdin 429", "openai_codex_notools", "HTTP 429 Too Many Requests", 1, true, 0},
		{"antigravity quota", "antigravity", "quota exceeded for this account", 1, true, 0},
		{"antigravity quota reached", "antigravity", `{"error":"Individual quota reached. Please upgrade your subscription"}`, 1, true, 0},
		{"antigravity quota with duration", "antigravity", `{"error":"Individual quota reached. Resets in 17h40m33s."}`, 1, true, 17*time.Hour + 40*time.Minute + 33*time.Second},
		{"antigravity resource exhausted", "antigravity", "RESOURCE_EXHAUSTED: quota exceeded", 1, true, 0},
		{"known ref does not use the generic fallback", "claude_code", "please try again later", 1, false, 0},
		{"unknown ref falls back to generic", "some_future_tool", "please try again later", 1, true, 0},
		{"unknown ref, no match", "some_future_tool", "panic: nil pointer dereference", 1, false, 0},
		{"empty ref (legacy fallback) matches generic", "", "Rate Limit hit", 1, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, dur := reg.DetectQuotaExceeded(tc.ref, tc.combined, tc.exitCode)
			if got != tc.want {
				t.Errorf("DetectQuotaExceeded(%q, %q) = %v, want %v", tc.ref, tc.combined, got, tc.want)
			}
			if tc.wantDur > 0 && dur != tc.wantDur {
				t.Errorf("cooldown = %v, want %v", dur, tc.wantDur)
			}
		})
	}
}

func TestRegistry_ResumeInvocation(t *testing.T) {
	reg := registry(t)
	prompt := "do the task"
	tests := []struct {
		name, ref, id string
		args          []string
		want          []string
		wantErr       error
	}{
		{"claude appends --resume", "claude_code", "s1", []string{"-p", prompt}, []string{"-p", prompt, "--resume", "s1"}, nil},
		{"antigravity appends --conversation", "antigravity", "s1", []string{"-p", prompt}, []string{"-p", prompt, "--conversation", "s1"}, nil},
		{"codex stdin prompt", "openai_codex", "T1", []string{"exec", "--json", "-m", "M", "-"}, []string{"exec", "resume", "--json", "-m", "M", "T1", "-"}, nil},
		{"codex file-prompt instruction stays last", "openai_codex", "T1", []string{"exec", "--sandbox", "workspace-write", prompt}, []string{"exec", "resume", "--sandbox", "workspace-write", "T1", prompt}, nil},
		{"codex args without exec", "openai_codex", "T1", []string{"--json", "-"}, nil, cli.ErrInvalidArgs},
		{"codex args already resuming", "openai_codex", "T1", []string{"exec", "resume", "x", "-"}, nil, cli.ErrInvalidArgs},
		{"empty id", "claude_code", "", []string{"-p", prompt}, nil, cli.ErrInvalidArgs},
		{"id that looks like a flag", "claude_code", "--evil", []string{"-p", prompt}, nil, cli.ErrInvalidArgs},
		{"no-tools profile is stateless", "claude_code_notools", "s1", []string{"-p", prompt}, nil, cli.ErrResumeUnsupported},
		{"unverified no-tools profile is stateless", "antigravity_notools", "s1", []string{"-p", prompt}, nil, cli.ErrResumeUnsupported},
		{"codex no-tools profile is stateless", "openai_codex_notools", "s1", []string{"exec", "-"}, nil, cli.ErrResumeUnsupported},
		{"unknown ref", "custom", "s1", []string{"-p", prompt}, nil, cli.ErrResumeUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := slices.Clone(tt.args)
			got, err := reg.ResumeInvocation(tt.ref, tt.id, tt.args)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResumeInvocation: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			if !slices.Equal(tt.args, in) {
				t.Errorf("input was modified: %q", tt.args)
			}
		})
	}
}

func TestAdapter_StreamingArgs(t *testing.T) {
	reg := registry(t)
	prompt := "Read and follow the complete task instructions in the file {prompt_file}, then carry them out."
	tests := []struct {
		name    string
		ref     string
		args    []string
		want    []string
		wantErr bool
	}{
		{"antigravity: trailing pair replaced, -p keeps its value", "antigravity",
			[]string{"--dangerously-skip-permissions", "-p", prompt, "--output-format", "json"},
			[]string{"--dangerously-skip-permissions", "-p", prompt, "--output-format", "stream-json"}, false},
		{"antigravity_notools: leading pair replaced in place", "antigravity_notools",
			[]string{"--disable-slash-commands", "--output-format", "json", "-p", prompt},
			[]string{"--disable-slash-commands", "--output-format", "stream-json", "-p", prompt}, false},
		{"no pair: streaming flags appended after the prompt", "antigravity", []string{"-p", prompt},
			[]string{"-p", prompt, "--output-format", "stream-json"}, false},
		{"dangling flag at the end is replaced, not duplicated", "antigravity", []string{"-p", prompt, "--output-format"},
			[]string{"-p", prompt, "--output-format", "stream-json"}, false},
		{"claude: json replaced by stream-json with --verbose", "claude_code",
			[]string{"--allowedTools", "Read", "-p", prompt, "--output-format", "json"},
			[]string{"--allowedTools", "Read", "-p", prompt, "--output-format", "stream-json", "--verbose"}, false},
		{"codex: --json inserted after exec", "openai_codex", []string{"exec", "--full-auto", prompt},
			[]string{"exec", "--json", "--full-auto", prompt}, false},
		{"codex: --json already present stays single", "openai_codex_notools", []string{"exec", "--json", "-"},
			[]string{"exec", "--json", "-"}, false},
		{"codex: arguments must start with exec", "openai_codex", []string{"--full-auto", prompt}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, a, ok := reg.Lookup(tt.ref)
			if !ok {
				t.Fatalf("unknown ref %s", tt.ref)
			}
			in := slices.Clone(tt.args)
			got, err := as[cli.Streamer](t, a).StreamingArgs(p, tt.args)
			if tt.wantErr {
				if !errors.Is(err, cli.ErrUnsupported) && !errors.Is(err, cli.ErrInvalidArgs) {
					t.Fatalf("err = %v, want ErrUnsupported or ErrInvalidArgs", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("StreamingArgs: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			if !slices.Equal(tt.args, in) {
				t.Errorf("input was modified: %q", tt.args)
			}
		})
	}
}

func TestAdapter_BuiltinProfilesKeepPromptNextToDashP(t *testing.T) {
	reg := registry(t)
	for _, ref := range []string{"antigravity", "antigravity_notools"} {
		p, a, _ := reg.Lookup(ref)
		got, err := as[cli.Streamer](t, a).StreamingArgs(p, p.Args)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		i := slices.Index(got, "-p")
		if i < 0 || i+1 >= len(got) || !strings.Contains(got[i+1], "{prompt_file}") {
			t.Errorf("%s: -p must be immediately followed by the prompt instruction: %q", ref, got)
		}
		if !slices.Contains(got, "stream-json") || slices.Contains(got, "json") {
			t.Errorf("%s: output format not swapped: %q", ref, got)
		}
	}
}

func TestAdapter_StdinPrompt(t *testing.T) {
	reg := registry(t)

	t.Run("agy no-tools sends one stream-json turn with its session args", func(t *testing.T) {
		p, a, _ := reg.Lookup("antigravity_notools")
		argv, stdin, err := as[cli.StdinPrompter](t, a).StdinPrompt("antigravity_notools", p, p.Args, "hi \"x\"\nline2")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(argv, p.SessionArgs) {
			t.Errorf("argv = %q, want SessionArgs %q", argv, p.SessionArgs)
		}
		if want := `{"event":"user","message":{"content":"hi \"x\"\nline2"}}` + "\n"; string(stdin) != want {
			t.Errorf("stdin = %q, want %q", stdin, want)
		}
	})
	t.Run("agy's agent profile takes the prompt as one stream-json turn too", func(t *testing.T) {
		p, a, _ := reg.Lookup("antigravity")
		argv, stdin, err := as[cli.StdinPrompter](t, a).StdinPrompt("antigravity", p, p.Args, "/usage of water")
		want := []string{"--dangerously-skip-permissions", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json", "-p", ""}
		if err != nil || !slices.Equal(argv, want) {
			t.Errorf("argv = %q, err = %v, want %q", argv, err, want)
		}
		if want := `{"event":"user","message":{"content":"/usage of water"}}` + "\n"; string(stdin) != want {
			t.Errorf("stdin = %q, want %q", stdin, want)
		}
	})
	t.Run("claude no-tools drops the prompt-file argument and keeps the boolean -p", func(t *testing.T) {
		p, a, _ := reg.Lookup("claude_code_notools")
		argv, stdin, err := as[cli.StdinPrompter](t, a).StdinPrompt("claude_code_notools", p, p.Args, "text")
		if err != nil {
			t.Fatal(err)
		}
		for _, arg := range argv {
			if strings.Contains(arg, "{prompt_file}") {
				t.Errorf("prompt-file argument kept: %q", argv)
			}
		}
		if !slices.Contains(argv, "-p") || !slices.Contains(argv, "--tools") || string(stdin) != "text" {
			t.Errorf("argv = %q, stdin = %q", argv, stdin)
		}
	})
	t.Run("claude does not take a message for one of its commands", func(t *testing.T) {
		for _, ref := range []string{"claude_code", "claude_code_notools"} {
			p, a, _ := reg.Lookup(ref)
			_, stdin, err := as[cli.StdinPrompter](t, a).StdinPrompt(ref, p, p.Args, "/cost of living")
			if err != nil || string(stdin) != "\n/cost of living" {
				t.Errorf("%s: stdin = %q, err = %v", ref, stdin, err)
			}
		}
	})
	t.Run("a profile that is not built in keeps its args and sends the text", func(t *testing.T) {
		for _, ref := range []string{"claude_code", "openai_codex"} {
			p, a, _ := reg.Lookup(ref)
			argv, stdin, err := as[cli.StdinPrompter](t, a).StdinPrompt("mine", p, p.Args, "text")
			if err != nil || !slices.Equal(argv, p.Args) || string(stdin) != "text" {
				t.Errorf("%s: argv = %q, stdin = %q, err = %v", ref, argv, stdin, err)
			}
		}
	})
	t.Run("codex reads stdin where its last argument is a dash", func(t *testing.T) {
		for _, ref := range []string{"openai_codex", "openai_codex_notools"} {
			p, a, _ := reg.Lookup(ref)
			argv, stdin, err := as[cli.StdinPrompter](t, a).StdinPrompt(ref, p, p.Args, "text")
			if err != nil || len(argv) != len(p.Args) || argv[len(argv)-1] != "-" || string(stdin) != "text" {
				t.Errorf("%s: argv = %q, stdin = %q, err = %v", ref, argv, stdin, err)
			}
		}
	})
}

func TestAdapter_EncodeTurnAndResultLines(t *testing.T) {
	reg := registry(t)
	_, agyCLI, _ := reg.Lookup("antigravity")
	_, claudeCLI, _ := reg.Lookup("claude_code")
	_, codexCLI, _ := reg.Lookup("openai_codex")
	agy, claude := as[cli.WarmStarter](t, agyCLI), as[cli.WarmStarter](t, claudeCLI)

	if line, err := agy.EncodeTurn("p"); err != nil || string(line) != `{"event":"user","message":{"content":"p"}}` {
		t.Errorf("agy turn = %s, %v", line, err)
	}
	if line, err := claude.EncodeTurn("p"); err != nil || string(line) != `{"message":{"content":[{"text":"p","type":"text"}],"role":"user"},"type":"user"}` {
		t.Errorf("claude turn = %s, %v", line, err)
	}
	if _, ok := codexCLI.(cli.WarmStarter); ok {
		t.Error("codex has no warm start and must not declare one")
	}
	if !agy.ResultLine([]byte(`{"event":"result"}`)) || agy.ResultLine([]byte(`{"event":"step_update"}`)) || agy.ResultLine([]byte("not json")) {
		t.Error("agy result detection")
	}
	if !claude.ResultLine([]byte(`{"type":"result"}`)) || claude.ResultLine([]byte(`{"type":"assistant"}`)) {
		t.Error("claude result detection")
	}
	if !as[cli.ReadySignaler](t, agyCLI).IsReadyLine([]byte(`{"event":"init"}`)) {
		t.Error("agy waits for init")
	}
	if _, ok := claudeCLI.(cli.ReadySignaler); ok {
		t.Error("claude prints nothing before its first turn and must not declare readiness")
	}
}

func TestAdapter_OutputFormatAndDecoder(t *testing.T) {
	reg := registry(t)
	_, agy, _ := reg.Lookup("antigravity")
	_, claude, _ := reg.Lookup("claude_code")
	_, codex, _ := reg.Lookup("openai_codex")

	if agy.OutputFormat([]string{"--output-format", "stream-json"}) != cli.FormatJSONL ||
		agy.OutputFormat([]string{"--output-format", "json"}) != cli.FormatJSON ||
		agy.OutputFormat([]string{"-p", "x"}) != cli.FormatText {
		t.Error("agy output format")
	}
	if claude.OutputFormat([]string{"--output-format", "json"}) != cli.FormatJSON {
		t.Error("claude output format")
	}
	if codex.OutputFormat([]string{"exec", "--json", "-"}) != cli.FormatJSONL || codex.OutputFormat([]string{"exec", "-"}) != cli.FormatText {
		t.Error("codex output format")
	}
	if _, ok := as[cli.OutputDecoder](t, agy).Decoder(cli.FormatJSONL); !ok {
		t.Error("agy stream-json has a decoder")
	}
	if _, ok := as[cli.OutputDecoder](t, agy).Decoder(cli.FormatJSON); ok {
		t.Error("agy single-object json has no decoder in this release")
	}
}

func TestAdapter_CodexModelAndSchemaAndState(t *testing.T) {
	reg := registry(t)
	p, codex, _ := reg.Lookup("openai_codex")
	got, err := as[cli.ModelSelector](t, codex).WithModel([]string{"exec", "--json", "-"}, "gpt-x")
	if err != nil || !slices.Equal(got, []string{"exec", "-m", "gpt-x", "--json", "-"}) {
		t.Errorf("WithModel = %q, %v", got, err)
	}
	if _, err := as[cli.ModelSelector](t, codex).WithModel([]string{"--json"}, "gpt-x"); !errors.Is(err, cli.ErrInvalidArgs) {
		t.Errorf("WithModel without exec: %v", err)
	}
	p.OutputSchemaFlag = ""
	if _, err := as[cli.SchemaDeliverer](t, codex).WithOutputSchema(p, []string{"exec", "-"}, "{}"); !errors.Is(err, cli.ErrUnsupported) {
		t.Errorf("profile without OutputSchemaFlag: %v", err)
	}
	p.OutputSchemaFlag = "--output-schema"
	if got, err := as[cli.SchemaDeliverer](t, codex).WithOutputSchema(p, []string{"exec", "-"}, "/s/schema.json"); err != nil || !slices.Equal(got, []string{"exec", "--output-schema", "/s/schema.json", "-"}) {
		t.Errorf("WithOutputSchema = %q, %v", got, err)
	}
}

func TestFirstVersion(t *testing.T) {
	cases := map[string]string{
		"codex-cli 0.179.0\n": "0.179.0", "2.1.312 (Claude Code)": "2.1.312", "agy version 1.4.10": "1.4.10",
	}
	for in, want := range cases {
		if got, ok := cli.FirstVersion([]byte(in)); !ok || got != want {
			t.Errorf("FirstVersion(%q) = %q, %v", in, got, ok)
		}
	}
	if _, ok := cli.FirstVersion([]byte("no version here 1.2")); ok {
		t.Error("two-part number accepted")
	}
}

// Every adapter that can be installed describes a spec toolchain accepts, and the registry
// lists them by name.
func TestRegistry_Tools(t *testing.T) {
	reg := registry(t)
	var names []string
	for _, spec := range reg.Tools() {
		if err := spec.Validate(); err != nil {
			t.Errorf("%s: %v", spec.Name, err)
		}
		names = append(names, spec.Name)
	}
	if !slices.Equal(names, []string{"agy", "claude", "codex"}) {
		t.Errorf("tools = %v", names)
	}
}

// fakeAdapter has only the mandatory part: no optional capability at all.
type fakeAdapter struct{ name string }

func (f fakeAdapter) Name() string                       { return f.name }
func (fakeAdapter) OutputFormat([]string) cli.Format     { return cli.FormatText }
func (fakeAdapter) ParseVersion(b []byte) (string, bool) { return cli.FirstVersion(b) }

func TestNewRegistry_Validation(t *testing.T) {
	key := sealed.New()
	fake := fakeAdapter{name: "fake"}
	plain := profile.Profile{CLI: "fake", Command: "fake", Role: profile.RoleAgent, Args: []string{"-"}}
	with := func(change func(*profile.Profile)) map[string]profile.Profile {
		p := plain.Clone()
		change(&p)
		return map[string]profile.Profile{"fake": p}
	}
	tests := []struct {
		name     string
		key      sealed.Key
		adapters []cli.Adapter
		profiles map[string]profile.Profile
		wantErr  string
	}{
		{"a bare adapter and profile", key, []cli.Adapter{fake}, with(func(*profile.Profile) {}), ""},
		{"a key not made by this module", sealed.Key{}, []cli.Adapter{fake}, nil, "closed"},
		{"nil adapter", key, []cli.Adapter{nil}, nil, "empty name"},
		{"adapter without a name", key, []cli.Adapter{fakeAdapter{}}, nil, "empty name"},
		{"duplicate adapter name", key, []cli.Adapter{fake, fake}, nil, "duplicate"},
		{"profile whose adapter is missing", key, builtin.Adapters(), with(func(*profile.Profile) {}), "not registered"},
		{"no role", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.Role = "" }), "role"},
		{"unknown role", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.Role = "chat" }), "role"},
		{"free of tools, but for jobs", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.NoTools = true }), "role"},
		{"image profile", key, []cli.Adapter{fake}, with(func(p *profile.Profile) {
			p.Role, p.OnlyTools, p.ImageDir = profile.RoleImage, []string{"paint"}, ".fake/pictures"
		}), ""},
		{"image profile without its tools", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.Role, p.ImageDir = profile.RoleImage, ".fake/pictures" }), "OnlyTools"},
		{"image profile without its directory", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.Role, p.OnlyTools = profile.RoleImage, []string{"paint"} }), "ImageDir"},
		{"a job profile with only some tools", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.OnlyTools = []string{"paint"} }), "OnlyTools"},
		{"stream args without streaming", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.StreamArgs = []string{"-s"} }), "streaming"},
		{"session args without warm start", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.SessionArgs = []string{"-s"} }), "warm start"},
		{"schema flag without schema delivery", key, []cli.Adapter{fake}, with(func(p *profile.Profile) { p.OutputSchemaFlag = "--schema" }), "schema delivery"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := cli.NewRegistry(tt.key, tt.adapters, tt.profiles)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want one naming %q", err, tt.wantErr)
			}
		})
	}
}

// A CLI without an optional capability is refused, never served by a stand-in.
func TestRegistry_MissingCapabilities(t *testing.T) {
	reg, err := cli.NewRegistry(sealed.New(), []cli.Adapter{fakeAdapter{name: "fake"}},
		map[string]profile.Profile{"fake": {CLI: "fake", Command: "fake", Role: profile.RoleAgent}})
	if err != nil {
		t.Fatal(err)
	}
	if caps, ok := reg.Capabilities("fake"); !ok || caps.Model || caps.Efforts != nil {
		t.Errorf("Capabilities = %+v, %v", caps, ok)
	}
	if _, err := reg.ResumeInvocation("fake", "s1", []string{"-p", "x"}); !errors.Is(err, cli.ErrResumeUnsupported) {
		t.Errorf("resume: %v", err)
	}
	if tools := reg.Tools(); len(tools) != 0 {
		t.Errorf("Tools = %v", tools)
	}
	if hit, _ := reg.DetectQuotaExceeded("fake", "please try again later", 1); !hit {
		t.Error("a CLI without its own quota signatures falls back to the generic ones")
	}
	if got := reg.DetectAuthInvalid("fake", "401 unauthorized"); got != rules.AuthInvalidSuspected {
		t.Errorf("auth = %v, want suspected at most", got)
	}
}

func TestRegistry_LookupReturnsCopies(t *testing.T) {
	reg := registry(t)
	p, _, _ := reg.Lookup("claude_code")
	p.Args[0], p.StateEnv["CLAUDE_CONFIG_DIR"] = "changed", "changed"
	again, _, _ := reg.Lookup("claude_code")
	if again.Args[0] == "changed" || again.StateEnv["CLAUDE_CONFIG_DIR"] == "changed" {
		t.Error("a Lookup result shares state with the registry")
	}
}

func TestReplaceFlagPair(t *testing.T) {
	in := []string{"-p", "x", "--output-format", "json", "--verbose"}
	got := cli.ReplaceFlagPair(in, "--output-format", []string{"--output-format", "stream-json"})
	if !slices.Equal(got, []string{"-p", "x", "--output-format", "stream-json", "--verbose"}) {
		t.Errorf("got %q", got)
	}
	if !slices.Equal(in, []string{"-p", "x", "--output-format", "json", "--verbose"}) {
		t.Errorf("input modified: %q", in)
	}
}

// S1.1-S1.3, S1.5: model and effort per CLI, and agy's -p keeps its value.
func TestAdapter_ModelAndEffort(t *testing.T) {
	reg := registry(t)
	tests := []struct {
		name, ref     string
		args          []string
		model, effort string
		want          []string
	}{
		{"claude", "claude_code", []string{"-p", "prompt", "--output-format", "json"}, "sonnet", "high",
			[]string{"-p", "prompt", "--output-format", "json", "--model", "sonnet", "--effort", "high"}},
		{"claude replaces", "claude_code", []string{"--model", "opus", "-p", "x"}, "sonnet", "",
			[]string{"--model", "sonnet", "-p", "x"}},
		{"agy before -p", "antigravity", []string{"--dangerously-skip-permissions", "-p", "prompt", "--output-format", "json"}, "m1", "max",
			[]string{"--dangerously-skip-permissions", "--model", "m1", "--effort", "max", "-p", "prompt", "--output-format", "json"}},
		{"agy without -p", "antigravity", []string{"--output-format", "json"}, "m1", "",
			[]string{"--output-format", "json", "--model", "m1"}},
		{"codex", "openai_codex", []string{"exec", "--json", "-"}, "gpt-x", "low",
			[]string{"exec", "-c", `model_reasoning_effort="low"`, "-m", "gpt-x", "--json", "-"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, a, ok := reg.Lookup(tc.ref)
			if !ok {
				t.Fatal("unknown ref")
			}
			args := tc.args
			var err error
			if tc.model != "" {
				if args, err = as[cli.ModelSelector](t, a).WithModel(args, tc.model); err != nil {
					t.Fatal(err)
				}
			}
			if tc.effort != "" {
				if args, err = as[cli.EffortSelector](t, a).WithEffort(args, tc.effort); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(args, tc.want) {
				t.Errorf("args = %q, want %q", args, tc.want)
			}
		})
	}
	caps, ok := reg.Capabilities("antigravity")
	if !ok || !caps.Model || !slices.Equal(caps.Efforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Errorf("agy capabilities = %+v, %v", caps, ok)
	}
	caps.Efforts[0] = "changed"
	if again, _ := reg.Capabilities("antigravity"); again.Efforts[0] != "low" {
		t.Error("Capabilities must return a copy")
	}
	if _, ok := reg.Capabilities("nope"); ok {
		t.Error("unknown ref has no capabilities")
	}
}

func TestInsertBeforeFlag(t *testing.T) {
	in := []string{"a", "-p", "x"}
	got := cli.InsertBeforeFlag(in, "-p", []string{"--k", "v"})
	if !slices.Equal(got, []string{"a", "--k", "v", "-p", "x"}) || !slices.Equal(in, []string{"a", "-p", "x"}) {
		t.Errorf("got %q, input %q", got, in)
	}
}

// The records of the versions in the base image (docs/openspecs/aicli-v0.4/evidence.md), which are the
// only ones: a version that is no longer the pin loses its record. They must not claim what was not run.
func TestEvidenceOfTheBaseImage(t *testing.T) {
	r := registry(t)
	for _, tt := range []struct {
		ref, version string
		want         cli.Evidence
	}{
		{"openai_codex_notools", "0.180.0", cli.Evidence{Text: true}},
		{"openai_codex_notools", "0.179.0", cli.Evidence{}},
		{"openai_codex", "0.180.0", cli.Evidence{Agent: true, Stream: true, Schema: true, Resume: true, ResumeModel: true, ResumeEffort: true}},
		{"openai_codex", "0.177.3", cli.Evidence{}},
		{"openai_codex", "0.179.0", cli.Evidence{}},
		{"claude_code_notools", "2.1.357", cli.Evidence{Text: true}},
		{"claude_code_notools", "2.1.353", cli.Evidence{}},
		{"claude_code", "2.1.357", cli.Evidence{Agent: true, Stream: true, Schema: true, Resume: true, ResumeModel: true, ResumeEffort: true}},
		{"claude_code", "2.1.348", cli.Evidence{}},
		{"claude_code", "2.1.353", cli.Evidence{}},
		{"antigravity", "1.6.3", cli.Evidence{Agent: true, Stream: true, Resume: true, ResumeModel: true}},
		{"antigravity", "1.6.1", cli.Evidence{}},
		{"antigravity_notools", "1.6.3", cli.Evidence{}},
	} {
		if got := r.Evidence(tt.ref, tt.version); got != tt.want {
			t.Errorf("%s on %s: %+v, want %+v", tt.ref, tt.version, got, tt.want)
		}
		// The text profile of a CLI holds its pin; agy's has none.
		p, _, _ := r.Lookup(strings.TrimSuffix(tt.ref, "_notools") + "_notools")
		if recorded := tt.want != (cli.Evidence{}); recorded && p.PinnedVersion != "" && p.PinnedVersion != tt.version {
			t.Errorf("%s: the record is of %s, the pin is %q", tt.ref, tt.version, p.PinnedVersion)
		}
	}
}

// Every level of the shared scale is recorded for the CLIs with an effort of their own, and it is part of the
// command of a first and of a resumed run. agy names it in its models instead.
func TestEffortsOfTheBaseImage(t *testing.T) {
	reg := registry(t)
	for ref, tt := range map[string]struct {
		version string
		adapter cli.Adapter
		in      func(level string) string
	}{
		"openai_codex": {"0.180.0", codex.Adapter{}, func(l string) string { return `model_reasoning_effort="` + l + `"` }},
		"claude_code":  {"2.1.357", claude.Adapter{}, func(l string) string { return l }},
	} {
		efforts := tt.adapter.(cli.ModelLister).ModelEvidence(tt.version).Efforts
		if other := tt.adapter.(cli.ModelLister).ModelEvidence("0.0.1").Efforts; len(efforts) != len(model.Efforts()) || len(other) != 0 {
			t.Errorf("%s: %v, and %v on another version", ref, efforts, other)
		}
		p, _, _ := reg.Lookup(ref)
		for level, canonical := range efforts {
			if string(canonical) != level {
				t.Errorf("%s: %q means %q", ref, level, canonical)
			}
			args, err := tt.adapter.(cli.EffortSelector).WithEffort(p.Args, level)
			if err != nil {
				t.Fatal(err)
			}
			resumed, err := reg.ResumeInvocation(ref, "T1", args)
			if err != nil || !slices.Contains(args, tt.in(level)) || !slices.Contains(resumed, tt.in(level)) {
				t.Errorf("%s, %s: %q, resumed %q, %v", ref, level, args, resumed, err)
			}
		}
	}
	if e := (agy.Adapter{}).ModelEvidence("1.6.3"); len(e.Efforts) != 0 {
		t.Errorf("agy: %v", e.Efforts)
	}
}

// A signed-in Codex offers the apps that are connected to the ChatGPT account, which act outside the
// sandbox, and downloads plugins that nobody here chose. No built-in profile may load either, in a first
// run or in a resumed one.
func TestCodexProfilesLeaveAppsAndPluginsOff(t *testing.T) {
	reg := registry(t)
	off := func(args []string) bool {
		for _, feature := range []string{"apps", "plugins"} {
			if i := slices.Index(args, feature); i < 1 || args[i-1] != "--disable" {
				return false
			}
		}
		return true
	}
	for _, ref := range []string{"openai_codex", "openai_codex_notools"} {
		p, _, ok := reg.Lookup(ref)
		if !ok || !off(p.Args) {
			t.Errorf("%s: %q", ref, p.Args)
		}
	}
	p, _, _ := reg.Lookup("openai_codex")
	args, err := reg.ResumeInvocation("openai_codex", "T1", p.Args)
	if err != nil || !off(args) || args[len(args)-1] != p.Args[len(p.Args)-1] {
		t.Errorf("resumed: %q, %v", args, err)
	}
}

// Asking about a login is allowed by default only on the versions it was recorded on.
func TestRecordedLoginQuestions(t *testing.T) {
	reg := registry(t)
	tests := []struct {
		ref, version  string
		models, quota bool
	}{
		{"antigravity", "1.6.3", true, true},
		{"antigravity", "1.6.1", false, false},
		{"openai_codex", "0.180.0", true, true},
		{"openai_codex", "0.177.3", false, false},
	}
	for _, tt := range tests {
		l, err := reg.Models(tt.ref)
		if err != nil {
			t.Fatal(err)
		}
		q, err := reg.Quota(tt.ref)
		if err != nil {
			t.Fatal(err)
		}
		if safe, verified := l.ModelEvidence(tt.version).Safe, q.QuotaVerified(tt.version); safe != tt.models || verified != tt.quota {
			t.Errorf("%s %s: models %v, quota %v; want %v, %v", tt.ref, tt.version, safe, verified, tt.models, tt.quota)
		}
	}
}

func TestPolicyOf(t *testing.T) {
	reg := registry(t)
	named := cli.ModelPolicy{OnlyNamed: true}
	thirdParty, gemini := cli.ModelPolicy{QuotaGroup: "third-party"}, cli.ModelPolicy{QuotaGroup: "gemini"}
	for _, tt := range []struct {
		ref, id string
		want    cli.ModelPolicy
	}{
		{"claude_code", "claude-fable-5-2", named},
		{"claude_code_notools", "claude-fable-9", named},
		{"claude_code", "claude-opus-5-6", cli.ModelPolicy{}},
		{"claude_code", "fable", cli.ModelPolicy{}}, // not an ID that the CLI lists
		{"claude_code", "", cli.ModelPolicy{}},
		{"antigravity", "gemini-helium-low", gemini},
		{"antigravity", "gemini-4-hydrogen-high", gemini},
		{"antigravity", "gemini-pro-orchestrator", gemini},
		{"antigravity", "claude-opus-5-5-low", thirdParty},
		{"antigravity", "claude-fable-5-2", thirdParty}, // each provider has its own terms
		{"antigravity", "gpt-oss-120b", thirdParty},
		{"antigravity", "new-model", cli.ModelPolicy{}},
		{"antigravity", "", cli.ModelPolicy{}},
		{"openai_codex", "gpt-6", cli.ModelPolicy{}},
		{"unknown", "claude-fable-5-2", cli.ModelPolicy{}},
	} {
		_, a, _ := reg.Lookup(tt.ref)
		if got := cli.PolicyOf(a, tt.id); got != tt.want {
			t.Errorf("%s %q = %+v, want %+v", tt.ref, tt.id, got, tt.want)
		}
	}
}

func TestRegistry_QuotaScope(t *testing.T) {
	reg := registry(t)
	recorded := func(name string) string {
		b, err := os.ReadFile("agy/agystream/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, want := range map[string]time.Duration{
		"agy-1.6.3-quota":        23*time.Hour + 53*time.Minute + 46*time.Second,
		"agy-1.6.3-quota-gemini": 22*time.Hour + 11*time.Minute + 47*time.Second,
	} {
		for _, ext := range []string{".jsonl", ".stderr"} {
			if quota, wait := reg.DetectQuotaExceeded("antigravity", recorded(name+ext), 3); !quota || wait != want {
				t.Errorf("%s: quota %t for %v", name+ext, quota, wait)
			}
		}
	}
	for _, tt := range []struct {
		name, ref, out string
		want           cli.QuotaScope
	}{
		{"recorded result", "antigravity", recorded("agy-1.6.3-quota.jsonl"), cli.QuotaScopeGroup},
		{"recorded stderr", "antigravity", recorded("agy-1.6.3-quota.stderr"), cli.QuotaScopeGroup},
		{"recorded result of a Gemini model", "antigravity", recorded("agy-1.6.3-quota-gemini.jsonl"), cli.QuotaScopeGroup},
		{"recorded stderr of a Gemini model", "antigravity", recorded("agy-1.6.3-quota-gemini.stderr"), cli.QuotaScopeGroup},
		{"too many requests", "antigravity", "error: Too many requests", cli.QuotaScopeUnknown},
		{"bare status", "antigravity", `AGY_ERROR: {"status":"RESOURCE_EXHAUSTED","error_code":429}`, cli.QuotaScopeUnknown},
		{"another wording", "antigravity", "error: Quota exceeded", cli.QuotaScopeUnknown},
		{"another limit", "antigravity", "error: Quota reached. Resets in 1h0m0s.", cli.QuotaScopeUnknown},
		{"a CLI that says nothing", "claude_code", "Claude usage limit reached", cli.QuotaScopeUnknown},
	} {
		if got := reg.QuotaScope(tt.ref, tt.out); got != tt.want {
			t.Errorf("%s: scope = %q, want %q", tt.name, got, tt.want)
		}
	}
}
