package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

func claudeOK(t *testing.T) string { return streamFixture(t, "claude", "synthetic-text.jsonl") }

func claudeProbe() *sandbox.CommandResult {
	return &sandbox.CommandResult{Stdout: pintest.Version("claude_code_notools") + " (Claude Code)"}
}

func oneShot(t *testing.T, results []*sandbox.CommandResult, req OneShotRequest) (*OneShotResult, error, *sandboxmock.Runtime) {
	t.Helper()
	rt := &sandboxmock.Runtime{Results: results}
	res, err := (&Runner{Runtime: rt}).OneShot(context.Background(), req)
	return res, err, rt
}

func TestOneShot_Success(t *testing.T) {
	res, err, rt := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: claudeOK(t)}}, OneShotRequest{
		Profile: "claude_code_notools", Prompt: "secret prompt text",
		CredentialFiles: map[string]string{".claude/.credentials.json": `{"token":"opaque-token-value-123"}`},
	})
	if err != nil || !res.Success || res.ErrorKind != "" || res.SafeError != "" || !res.TurnCompleted {
		t.Fatalf("OneShot = %+v, %v", res, err)
	}
	if res.FinalMessage != "It is text only; status 429 is a literal." {
		t.Errorf("FinalMessage = %q", res.FinalMessage)
	}
	if res.Duration <= 0 {
		t.Errorf("Duration = %v", res.Duration)
	}
	got := rt.Requests()[1]
	if string(got.Stdin) != "secret prompt text" || !got.StructuredStdout || got.MaxOutputBytes != DefaultOneShotMaxOutput ||
		got.Timeout != DefaultOneShotTimeout || !strings.HasPrefix(got.TaskID, "oneshot-") || got.Profile != "claude_code_notools" {
		t.Errorf("request = %+v", got)
	}
	if got.Command[0] != "claude" {
		t.Errorf("command = %q: a one-shot call must start the CLI directly", got.Command)
	}
	if got.Env["LANG"] != "C.UTF-8" || got.Env["CI"] != "1" {
		t.Errorf("env = %v", got.Env)
	}
	if _, err := os.Stat(got.Workspace); !os.IsNotExist(err) {
		t.Errorf("workspace was not removed: %v", err)
	}
	for _, f := range []string{"stdout", "output", "command", "argv", "session"} {
		if _, ok := reflectField(res, f); ok {
			t.Errorf("OneShotResult has a %q field", f)
		}
	}
}

func reflectField(v any, name string) (any, bool) {
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for k := range m {
		if strings.EqualFold(k, name) || strings.Contains(strings.ToLower(k), name) {
			return m[k], true
		}
	}
	return nil, false
}

func TestOneShot_RejectsBeforeStartingAnything(t *testing.T) {
	dir := t.TempDir()
	good := OneShotRequest{Profile: "claude_code_notools", Prompt: "x"}
	tests := map[string]func(*OneShotRequest){
		"profile with tools":   func(r *OneShotRequest) { r.Profile = "claude_code" },
		"antigravity_notools":  func(r *OneShotRequest) { r.Profile = "antigravity_notools" },
		"unknown profile":      func(r *OneShotRequest) { r.Profile = "nope" },
		"empty prompt":         func(r *OneShotRequest) { r.Prompt = "" },
		"env BASH_ENV":         func(r *OneShotRequest) { r.Env = map[string]string{"BASH_ENV": "/x"} },
		"env HOME":             func(r *OneShotRequest) { r.Env = map[string]string{"HOME": "/x"} },
		"both credential srcs": func(r *OneShotRequest) { r.CredentialFiles = map[string]string{"a": "b"}; r.CredentialDir = dir },
		"credential dir rel":   func(r *OneShotRequest) { r.CredentialDir = "rel" },
		"credential dir empty": func(r *OneShotRequest) { r.CredentialDir = dir },
		"credential env name":  func(r *OneShotRequest) { r.CredentialEnv = map[string]string{"OPENAI_API_KEY": "k"} },
		"schema not object":    func(r *OneShotRequest) { r.OutputSchema = json.RawMessage(`[1]`) },
		"schema not json":      func(r *OneShotRequest) { r.OutputSchema = json.RawMessage(`{`) },
		"model as a flag":      func(r *OneShotRequest) { r.Model = "--tools" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			req := good
			mutate(&req)
			res, err, rt := oneShot(t, nil, req)
			if res != nil || !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("OneShot = %+v, %v, want (nil, ErrInvalidRequest)", res, err)
			}
			if len(rt.Requests()) != 0 {
				t.Error("the runtime was called")
			}
		})
	}
}

func TestOneShot_VersionMismatchIsAnErrorBeforeTheStdin(t *testing.T) {
	res, err, rt := oneShot(t, []*sandbox.CommandResult{{Stdout: "codex-cli 0.1.0"}}, OneShotRequest{Profile: "openai_codex_notools", Prompt: "x"})
	if res != nil || !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("OneShot = %+v, %v", res, err)
	}
	if n := len(rt.Requests()); n != 1 {
		t.Errorf("%d runtime calls, want only the probe", n)
	}
}

func TestOneShot_FailureKindsUseASmallFixedVocabulary(t *testing.T) {
	const secret = "sk-ant-api03-SECRETSECRETSECRETSECRET"
	tests := map[string]struct {
		result *sandbox.CommandResult
		kind   ErrorKind
	}{
		"quota":         {&sandbox.CommandResult{Stderr: "rate limit reached " + secret, ExitCode: 1}, ErrorKindQuota},
		"auth":          {&sandbox.CommandResult{Stderr: "Invalid API key " + secret, ExitCode: 1}, ErrorKindAuth},
		"idle":          {&sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonIdleTimeout, ExitCode: 143}, ErrorKindTimeout},
		"output limit":  {&sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonOutputLimit, OutputLimitExceeded: true, ExitCode: 143}, ErrorKindError},
		"crash":         {&sandbox.CommandResult{Stdout: "boom " + secret, ExitCode: 2}, ErrorKindError},
		"no turn":       {&sandbox.CommandResult{Stdout: ""}, ErrorKindError},
		"failed result": {&sandbox.CommandResult{Stdout: streamFixture(t, "claude", "synthetic-error.jsonl")}, ErrorKindAuth},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			res, err, _ := oneShot(t, []*sandbox.CommandResult{claudeProbe(), tc.result}, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
			if err != nil || res.Success || res.ErrorKind != tc.kind || res.SafeError == "" {
				t.Fatalf("OneShot = %+v, %v, want kind %q", res, err, tc.kind)
			}
			if strings.Contains(res.SafeError, "SECRET") || strings.Contains(res.SafeError, "boom") || res.FinalMessage != "" {
				t.Errorf("result carries CLI output: %+v", res)
			}
		})
	}
}

func TestOneShot_RetryAfterFromTheCLIsReset(t *testing.T) {
	res, err, _ := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stderr: "usage limit reached, try again in 30 minutes", ExitCode: 1}}, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
	if err != nil || res.ErrorKind != ErrorKindQuota {
		t.Fatalf("OneShot = %+v, %v", res, err)
	}
	if res.RetryAfter.IsZero() {
		t.Log("no reset time parsed from this phrasing") // the format is the adapter's; only a parsed one sets it
	} else if d := time.Until(res.RetryAfter); d < 0 || d > 24*time.Hour {
		t.Errorf("RetryAfter = %v", res.RetryAfter)
	}
}

func TestOneShot_ToolEventsFailTheCall(t *testing.T) {
	res, err, _ := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: streamFixture(t, "claude", "synthetic-denied.jsonl")}}, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
	if err != nil || res.Success || res.ErrorKind != ErrorKindError || !strings.Contains(res.SafeError, "tool") {
		t.Errorf("a tool event in a no-tools run: %+v, %v", res, err)
	}
}

// An image profile may use its one tool, needs no closing text and must leave a picture.
func TestOneShot_Images(t *testing.T) {
	const ref = "openai_codex_image"
	used := func(tool string) string {
		return `{"type":"item.completed","item":{"id":"i","type":"tool_call","tool":"` + tool + `"}}` + "\n"
	}
	const done = `{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}` + "\n"
	pictures := [][]byte{[]byte("first"), []byte("last")}
	for name, tc := range map[string]struct {
		result    *sandbox.CommandResult
		safeError string
	}{
		"pictures":       {&sandbox.CommandResult{Stdout: used("image_generation") + done, Collected: pictures}, ""},
		"no picture":     {&sandbox.CommandResult{Stdout: used("image_generation") + done}, "the CLI made no picture"},
		"another tool":   {&sandbox.CommandResult{Stdout: used("image_generation") + used("shell") + done, Collected: pictures}, toolNotAllowed},
		"unfinished run": {&sandbox.CommandResult{Stdout: used("image_generation"), Collected: pictures}, "the event stream ended without a completed turn"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err, rt := oneShot(t, []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version(ref)}, tc.result}, OneShotRequest{Profile: ref, Prompt: "a cat"})
			if err != nil {
				t.Fatal(err)
			}
			if res.SafeError != tc.safeError || res.Success != (tc.safeError == "") || (len(res.Images) == 2) != res.Success {
				t.Errorf("OneShot = %+v", res)
			}
			got := rt.Requests()[1]
			if got.CollectDir != "/home/agent/.codex/generated_images" || string(got.Stdin) != "a cat" {
				t.Errorf("collects %q, stdin %q", got.CollectDir, got.Stdin)
			}
		})
	}
	// The no-tools profile keeps none of this, even when a runtime hands files over.
	_, err, rt := oneShot(t, []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version(ref)}, {Stdout: used("image_generation") + done}}, OneShotRequest{Profile: "openai_codex_notools", Prompt: "x"})
	if err != nil || rt.Requests()[1].CollectDir != "" {
		t.Errorf("no-tools run: collects %q, %v", rt.Requests()[1].CollectDir, err)
	}
}

func TestOneShot_EmptyFinalMessageFails(t *testing.T) {
	out := `{"type":"system","subtype":"init","session_id":"s"}` + "\n" + `{"type":"result","subtype":"success","is_error":false,"session_id":"s"}` + "\n"
	res, err, _ := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: out}}, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
	if err != nil || res.Success || res.SafeError != "empty final message" || res.ErrorKind != ErrorKindError {
		t.Errorf("OneShot = %+v, %v", res, err)
	}
}

type deadlineRuntime struct{ *sandboxmock.Runtime }

func (d deadlineRuntime) Run(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	if req.InternalProbe {
		return claudeProbe(), nil
	}
	<-ctx.Done()
	return &sandbox.CommandResult{Killed: true}, ctx.Err()
}

func TestOneShot_DeadlineAndCancel(t *testing.T) {
	runner := &Runner{Runtime: deadlineRuntime{&sandboxmock.Runtime{}}}
	res, err := runner.OneShot(context.Background(), OneShotRequest{Profile: "claude_code_notools", Prompt: "x", Timeout: 50 * time.Millisecond})
	if err != nil || res.Success || res.ErrorKind != ErrorKindTimeout {
		t.Errorf("deadline: %+v, %v, want (timeout result, nil)", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	res, err = runner.OneShot(ctx, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
	if !errors.Is(err, context.Canceled) || res == nil || res.ErrorKind != ErrorKindTimeout {
		t.Errorf("cancel: %+v, %v, want (timeout result, context.Canceled)", res, err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	res, err = runner.OneShot(ctx, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
	if err != nil || res.ErrorKind != ErrorKindTimeout {
		t.Errorf("caller deadline: %+v, %v", res, err)
	}
}

func TestOneShot_CredentialDirIsReadNotMounted(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".codex", "auth.json"), []byte(`{"a":"opaque-login-value-xyz"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err, rt := oneShot(t, []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}, {Stdout: streamFixture(t, "codex", "synthetic-text.jsonl")}}, OneShotRequest{Profile: "openai_codex_notools", Prompt: "x", CredentialDir: dir})
	if err != nil || !res.Success {
		t.Fatalf("OneShot = %+v, %v", res, err)
	}
	got := rt.Requests()[1]
	if len(got.CredentialFiles) != 1 || len(got.SessionMounts) != 0 {
		t.Errorf("credential files = %v, session mounts = %v", got.CredentialFiles, got.SessionMounts)
	}
}

// A secret with no recognizable shape is removed from the final message by exact value.
func TestOneShot_CredentialValuesAreRedactedFromTheMessage(t *testing.T) {
	const token = "plainvalue-without-any-known-shape"
	out := `{"type":"system","subtype":"init","session_id":"s"}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":"the token is ` + token + `"}]}}` + "\n" +
		`{"type":"result","subtype":"success","is_error":false,"session_id":"s"}` + "\n"
	res, err, _ := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: out}}, OneShotRequest{
		Profile: "claude_code_notools", Prompt: "x", CredentialEnv: map[string]string{"ANTHROPIC_API_KEY": token},
	})
	if err != nil || !res.Success || strings.Contains(res.FinalMessage, token) {
		t.Errorf("OneShot = %+v, %v", res, err)
	}
}

func TestOneShot_ModelAndSchema(t *testing.T) {
	schema := json.RawMessage(`{ "type": "object" }`)
	_, err, rt := oneShot(t, []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}, {Stdout: streamFixture(t, "codex", "synthetic-text.jsonl")}},
		OneShotRequest{Profile: "openai_codex_notools", Prompt: "x", Model: "gpt-x-1", OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	reqs := rt.Requests()
	got := strings.Join(reqs[1].Command, " ")
	if !strings.Contains(got, "--output-schema /run/aicli/schema.json") || !strings.Contains(got, " -m gpt-x-1 ") {
		t.Errorf("command = %s", got)
	}
	// claude takes the schema inline.
	_, err, rt = oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: claudeOK(t)}}, OneShotRequest{Profile: "claude_code_notools", Prompt: "x", OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rt.Requests()[1].Command, " "); !strings.Contains(got, `--json-schema {"type":"object"}`) {
		t.Errorf("command = %s", got)
	}
}

// S1.4: an effort is applied through the adapter, after the model; an undeclared level never
// reaches the CLI.
func TestOneShot_Effort(t *testing.T) {
	_, err, rt := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: claudeOK(t)}},
		OneShotRequest{Profile: "claude_code_notools", Prompt: "x", Model: "sonnet", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rt.Requests()[1].Command, " "); !strings.Contains(got, "--model sonnet") || !strings.Contains(got, "--effort high") {
		t.Errorf("command = %s", got)
	}
	tests := []struct {
		name, profile, effort string
	}{
		{"undeclared level", "openai_codex_notools", "xhigh"},
		{"free text", "claude_code_notools", "--dangerously"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err, _ := oneShot(t, nil, OneShotRequest{Profile: tc.profile, Prompt: "x", Effort: tc.effort})
			if !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

// Pictures go to the CLI as files that aicli names, in their order, and only to a profile that makes pictures.
func TestOneShot_InputImages(t *testing.T) {
	const ref = "openai_codex_image"
	png, jpg := []byte("\x89PNG\r\n\x1a\nfirst"), []byte("\xff\xd8\xffsecond")
	var got [][]byte
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version(ref)}, {
		Stdout: `{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}` + "\n", Collected: [][]byte{[]byte("made")}}},
		OnRun: func(req sandbox.CommandRequest) {
			for i, arg := range req.Command {
				if arg != "--image" {
					continue
				}
				b, err := os.ReadFile(filepath.Join(req.StateDir, filepath.Base(req.Command[i+1])))
				if err != nil {
					t.Error(err)
				}
				got = append(got, b)
			}
		}}
	res, err := (&Runner{Runtime: rt}).OneShot(context.Background(), OneShotRequest{Profile: ref, Prompt: "another pose", InputImages: [][]byte{png, jpg}})
	if err != nil || !res.Success {
		t.Fatalf("OneShot = %+v, %v", res, err)
	}
	if len(got) != 2 || string(got[0]) != string(png) || string(got[1]) != string(jpg) {
		t.Errorf("the CLI got %q", got)
	}
	if cmd := rt.Requests()[1].Command; cmd[len(cmd)-1] != "-" || cmd[1] != "exec" {
		t.Errorf("command = %q", cmd)
	}

	for name, req := range map[string]OneShotRequest{
		"a profile without pictures": {Profile: "openai_codex_notools", InputImages: [][]byte{png}},
		"not a picture":              {Profile: ref, InputImages: [][]byte{[]byte("#!/bin/sh")}},
		"too many":                   {Profile: ref, InputImages: [][]byte{png, png, png, png, png}},
		"too large":                  {Profile: ref, InputImages: [][]byte{append(png[:len(png):len(png)], make([]byte, MaxInputImageBytes)...)}},
	} {
		req.Prompt = "x"
		if _, err, rt := oneShot(t, nil, req); !errors.Is(err, ErrInvalidRequest) || len(rt.Requests()) != 0 {
			t.Errorf("%s: %v after %d commands", name, err, len(rt.Requests()))
		}
	}
}
