package run

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// fakeRuntime records requests and replies from a script of results.
type fakeRuntime struct {
	sandbox.StubRuntime
	reqs    []sandbox.CommandRequest
	results []*sandbox.CommandResult
	err     error
	onRun   func(req sandbox.CommandRequest)
}

func (f *fakeRuntime) Run(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	f.reqs = append(f.reqs, req)
	if f.onRun != nil {
		f.onRun(req)
	}
	if f.err != nil {
		return nil, f.err
	}
	if len(f.results) == 0 {
		return &sandbox.CommandResult{}, nil
	}
	r := f.results[0]
	if len(f.results) > 1 {
		f.results = f.results[1:]
	}
	return r, nil
}

func (f *fakeRuntime) RunInteractive(context.Context, sandbox.CommandRequest, io.Reader, io.Writer, io.Writer) error {
	return nil
}

func newRunner(results ...*sandbox.CommandResult) (*Runner, *fakeRuntime) {
	rt := &fakeRuntime{results: results}
	return &Runner{Runtime: rt}, rt
}

func baseReq(t *testing.T) Request {
	return Request{Profile: "claude_code", Command: "claude", Args: []string{"-p", "Read {prompt_file} in {workdir}"}, Prompt: "do it", Workspace: t.TempDir()}
}

func TestRun_BuildsScriptAndCleansUp(t *testing.T) {
	req := baseReq(t)
	req.Env = map[string]string{"FOO": "bar"}
	req.ContextFiles = map[string]string{"a/b.md": "ctx"}
	req.ResumeSessionID = "sess-1"
	req.ExtraArgs = []string{"--extra"}
	req.Setup, req.Cleanup = "echo setup", "echo cleanup"

	runner, rt := newRunner(&sandbox.CommandResult{Stdout: "ok"})
	var promptSeen, ctxSeen string
	rt.onRun = func(r sandbox.CommandRequest) {
		b, _ := os.ReadFile(filepath.Join(r.StateDir, "prompt.md"))
		promptSeen = string(b)
		c, _ := os.ReadFile(filepath.Join(r.StateDir, "context", "a", "b.md"))
		ctxSeen = string(c)
	}
	res, err := runner.Run(context.Background(), req)
	if err != nil || !res.Success {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if promptSeen != "do it" || ctxSeen != "ctx" {
		t.Errorf("prompt/context not on disk during the run: %q %q", promptSeen, ctxSeen)
	}
	if entries, err := os.ReadDir(req.Workspace); err != nil || len(entries) != 0 {
		t.Errorf("the workspace must stay untouched: %v, %v", entries, err)
	}
	if _, err := os.Stat(rt.reqs[0].StateDir); !os.IsNotExist(err) {
		t.Errorf("state dir should be removed after the run, stat err = %v", err)
	}

	got := rt.reqs[0]
	script := got.Command[2]
	for _, want := range []string{
		"cd '/workspace' && echo setup && 'claude' '-p' 'Read /run/aicli/prompt.md in /workspace' '--resume' 'sess-1' '--extra'",
		"; echo cleanup; exit $status",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
	if got.Env["CI"] != "1" || got.Env["HOME"] != sandbox.HomeDir || got.Env["FOO"] != "bar" || got.Env["AICLI_CONTEXT_DIR"] != "/run/aicli/context" {
		t.Errorf("env = %v", got.Env)
	}
	if got.Timeout != DefaultTimeout {
		t.Errorf("Timeout = %v, want default %v", got.Timeout, DefaultTimeout)
	}
}

func TestRun_PromptViaStdin(t *testing.T) {
	req := baseReq(t)
	req.Args = []string{"-p"}
	req.PromptViaStdin = true
	req.CaptureFiles = []string{"out.txt"}
	runner, rt := newRunner()
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	script := rt.reqs[0].Command[2]
	if want := "&& 'claude' '-p' < '/run/aicli/prompt.md'; status=$?"; !strings.Contains(script, want) {
		t.Errorf("stdin redirect missing, want %q in:\n%s", want, script)
	}

	// without the flag the script has no redirect
	req.PromptViaStdin = false
	runner, rt = newRunner()
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rt.reqs[0].Command[2], "< '") {
		t.Errorf("unexpected stdin redirect: %s", rt.reqs[0].Command[2])
	}
}

func TestRun_QuotesHostileArguments(t *testing.T) {
	req := baseReq(t)
	req.Args = []string{"it's; rm -rf /"}
	runner, rt := newRunner()
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rt.reqs[0].Command[2], `'it'\''s; rm -rf /'`) {
		t.Errorf("argument not safely quoted: %s", rt.reqs[0].Command[2])
	}
}

func TestRun_Classification(t *testing.T) {
	loop := strings.Repeat("error: connection failed\n", 12)
	tests := []struct {
		name    string
		profile string
		out     *sandbox.CommandResult
		check   func(t *testing.T, r *Result)
	}{
		{"success", "claude_code", &sandbox.CommandResult{Stdout: "all done\n"}, func(t *testing.T, r *Result) {
			if !r.Success || r.Error != "" {
				t.Errorf("want clean success, got %+v", r)
			}
		}},
		{"confirmed auth failure", "claude_code", &sandbox.CommandResult{ExitCode: 1, Stderr: "Please run /login"}, func(t *testing.T, r *Result) {
			if r.Success || !r.AuthInvalid || !r.AuthInvalidConfirmed || !strings.Contains(r.Error, "permanent") {
				t.Errorf("got %+v", r)
			}
		}},
		{"suspected auth failure (generic rule)", "custom", &sandbox.CommandResult{ExitCode: 1, Stdout: "HTTP 401"}, func(t *testing.T, r *Result) {
			if !r.AuthInvalid || r.AuthInvalidConfirmed {
				t.Errorf("got %+v", r)
			}
		}},
		{"quota with cooldown", "antigravity", &sandbox.CommandResult{ExitCode: 1, Stderr: "quota exceeded. Resets in 1h30m"}, func(t *testing.T, r *Result) {
			if !r.QuotaExceeded || r.QuotaCooldown != 90*time.Minute || r.AuthInvalid {
				t.Errorf("got %+v", r)
			}
		}},
		{"auth wins over quota", "claude_code", &sandbox.CommandResult{ExitCode: 1, Stderr: "rate limit\nNot logged in"}, func(t *testing.T, r *Result) {
			if r.QuotaExceeded || !r.AuthInvalidConfirmed {
				t.Errorf("auth failure must mask quota: %+v", r)
			}
		}},
		{"loop detected in output", "claude_code", &sandbox.CommandResult{Stdout: loop}, func(t *testing.T, r *Result) {
			if r.Success || !r.LoopKilled {
				t.Errorf("got %+v", r)
			}
		}},
		{"idle stall", "claude_code", &sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonIdleTimeout, ExitCode: 137}, func(t *testing.T, r *Result) {
			if !r.IdleTimeoutHit || !strings.Contains(r.Error, "idle") {
				t.Errorf("got %+v", r)
			}
		}},
		{"idle stall is no loop", "claude_code", &sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonIdleTimeout, ExitCode: 137}, func(t *testing.T, r *Result) {
			if r.LoopKilled || r.KillReason != sandbox.KillReasonIdleTimeout {
				t.Errorf("got %+v", r)
			}
		}},
		{"loop killed by the runtime", "claude_code", &sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonLoopDetected, ExitCode: 137}, func(t *testing.T, r *Result) {
			if !r.LoopKilled || r.ErrorKind != ErrorKindLoop || r.KillReason != sandbox.KillReasonLoopDetected {
				t.Errorf("got %+v", r)
			}
		}},
		{"out of memory", "claude_code", &sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonOOM, ExitCode: 137}, func(t *testing.T, r *Result) {
			if r.Success || r.LoopKilled || r.ErrorKind != ErrorKindOutOfMemory || r.KillReason != sandbox.KillReasonOOM || strings.Contains(r.Error, "loop") {
				t.Errorf("got %+v", r)
			}
		}},
		{"out of memory after repeated output", "claude_code", &sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonOOM, ExitCode: 137, Stderr: loop}, func(t *testing.T, r *Result) {
			if r.LoopKilled || r.ErrorKind != ErrorKindOutOfMemory {
				t.Errorf("got %+v", r)
			}
		}},
		{"killed for a reason nobody knows", "claude_code", &sandbox.CommandResult{Killed: true, ExitCode: 137}, func(t *testing.T, r *Result) {
			if r.Success || r.LoopKilled || r.ErrorKind != ErrorKindError {
				t.Errorf("got %+v", r)
			}
		}},
		{"waiting for input despite exit 0", "claude_code", &sandbox.CommandResult{Stdout: "Overwrite the file? (y/n)"}, func(t *testing.T, r *Result) {
			if r.Success || !r.AwaitingInput {
				t.Errorf("got %+v", r)
			}
		}},
		{"plain failure with reason", "claude_code", &sandbox.CommandResult{ExitCode: 127}, func(t *testing.T, r *Result) {
			if r.Success || !strings.Contains(r.Error, "command not found") {
				t.Errorf("got %+v", r)
			}
		}},
		{"oom exit code", "claude_code", &sandbox.CommandResult{ExitCode: 137}, func(t *testing.T, r *Result) {
			// Nobody confirmed it: a hint in the text, not a reason.
			if !strings.Contains(r.Error, "out of memory") || r.ErrorKind != ErrorKindExit || r.KillReason != "" {
				t.Errorf("got %+v", r)
			}
		}},
		{"secrets are redacted", "claude_code", &sandbox.CommandResult{ExitCode: 1, Stdout: `{"access_token": "abc123"} ghp_` + strings.Repeat("a", 36)}, func(t *testing.T, r *Result) {
			if strings.Contains(r.Output, "abc123") || strings.Contains(r.Output, "ghp_") {
				t.Errorf("secrets leaked: %q", r.Output)
			}
		}},
		{"telemetry", "claude_code", &sandbox.CommandResult{Stdout: `{"total_cost_usd":0.5,"duration_ms":1200,"session_id":"s9"}`}, func(t *testing.T, r *Result) {
			if r.Telemetry == nil || r.Telemetry.CostUSD != 0.5 || r.Telemetry.SessionID != "s9" {
				t.Errorf("telemetry = %+v", r.Telemetry)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseReq(t)
			req.Profile = tt.profile
			runner, _ := newRunner(tt.out)
			res, err := runner.Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			tt.check(t, res)
		})
	}
}

func TestRun_CapturedFiles(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString([]byte("report body"))
	out := "log line\n" + captureStart + "out/report.md\n" + enc + "\n" + captureEnd + "\nbye"
	runner, rt := newRunner(&sandbox.CommandResult{Stdout: out})
	req := baseReq(t)
	req.CaptureFiles = []string{"out/report.md"}
	res, err := runner.Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files["out/report.md"] != "report body" {
		t.Errorf("files = %v", res.Files)
	}
	if strings.Contains(res.Output, "AICLI_CAPTURE") || strings.Contains(res.Output, enc) {
		t.Errorf("capture block leaked into output: %q", res.Output)
	}
	if !strings.Contains(rt.reqs[0].Command[2], "'/workspace/out/report.md'") {
		t.Errorf("capture command missing from script: %s", rt.reqs[0].Command[2])
	}
}

func TestRun_Credentials(t *testing.T) {
	req := baseReq(t)
	req.CredentialFiles = map[string]string{".claude/.credentials.json": "tok", "../../etc/passwd": "evil", "": "x"}
	runner, rt := newRunner(&sandbox.CommandResult{UpdatedCredentialFiles: map[string]string{
		sandbox.HomeDir + "/.claude/.credentials.json": "refreshed",
		"/elsewhere/file": "ignored",
	}})
	res, err := runner.Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	creds := rt.reqs[0].CredentialFiles
	if creds[sandbox.HomeDir+"/.claude/.credentials.json"] != "tok" {
		t.Errorf("credential not mapped under HOME: %v", creds)
	}
	for target := range creds {
		if !strings.HasPrefix(target, sandbox.HomeDir+"/") {
			t.Errorf("credential escaped HOME: %s", target)
		}
	}
	if res.UpdatedCredentialFiles[".claude/.credentials.json"] != "refreshed" || len(res.UpdatedCredentialFiles) != 1 {
		t.Errorf("UpdatedCredentialFiles = %v", res.UpdatedCredentialFiles)
	}
}

func TestRun_InvalidRequests(t *testing.T) {
	runner, _ := newRunner()
	tests := []struct {
		name string
		mut  func(*Request)
	}{
		{"no command", func(r *Request) { r.Command = " " }},
		{"no workspace", func(r *Request) { r.Workspace = "" }},
		{"workdir outside mount", func(r *Request) { r.WorkDir = "/etc" }},
		{"context path escape", func(r *Request) { r.ContextFiles = map[string]string{"../../x": "y"} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseReq(t)
			tt.mut(&req)
			if _, err := runner.Run(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestRun_RuntimeErrorPropagates(t *testing.T) {
	runner, rt := newRunner()
	rt.err = errors.New("docker down")
	if _, err := runner.Run(context.Background(), baseReq(t)); err == nil || errors.Is(err, ErrInvalidRequest) {
		t.Errorf("want a runtime error, got %v", err)
	}
}

func TestPreflight(t *testing.T) {
	ok := &sandbox.CommandResult{}
	tests := []struct {
		name        string
		mut         func(*Request)
		results     []*sandbox.CommandResult
		wantErr     string
		wantWarning bool
	}{
		{"binary missing", nil, []*sandbox.CommandResult{{ExitCode: 1}}, "not found in sandbox", false},
		{"no auth check and no env warns", nil, []*sandbox.CommandResult{ok}, "", true},
		{"no auth check but env set is quiet", func(r *Request) { r.Env = map[string]string{"K": "v"} }, []*sandbox.CommandResult{ok}, "", false},
		{"auth check ok", func(r *Request) { r.AuthCheckCommand = "claude auth status" }, []*sandbox.CommandResult{ok, {Stdout: `{"loggedIn": true}`}}, "", false},
		{"auth check nonzero", func(r *Request) { r.AuthCheckCommand = "x" }, []*sandbox.CommandResult{ok, {ExitCode: 2, Stderr: "boom"}}, "exited 2", false},
		{"auth check exit 0 but logged out", func(r *Request) { r.AuthCheckCommand = "claude auth status" }, []*sandbox.CommandResult{ok, {Stdout: `{"loggedIn": false}`}}, "not authenticated", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseReq(t)
			if tt.mut != nil {
				tt.mut(&req)
			}
			runner, _ := newRunner(tt.results...)
			warn, err := runner.Preflight(context.Background(), req)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
			if (warn != "") != tt.wantWarning {
				t.Errorf("warning = %q, want warning: %v", warn, tt.wantWarning)
			}
		})
	}

	t.Run("command required", func(t *testing.T) {
		runner, _ := newRunner()
		req := baseReq(t)
		req.Command = ""
		if _, err := runner.Preflight(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestRun_SessionDirMountsProfileState(t *testing.T) {
	sessionDir := filepath.Join(t.TempDir(), "claude_code", "acct-1")
	req := baseReq(t)
	req.SessionDir = sessionDir
	req.SessionMounts = map[string]string{"/home/agent/.extra": "/abs/extra"}
	req.Env = map[string]string{"CI": "0", "FOO": "bar"}
	runner, rt := newRunner()
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := rt.reqs[0]
	wantHost := filepath.Join(sessionDir, ".claude")
	if got.SessionMounts[sandbox.HomeDir+"/.claude"] != wantHost {
		t.Errorf("state dir not mounted: %v", got.SessionMounts)
	}
	if got.SessionMounts["/home/agent/.extra"] != "/abs/extra" {
		t.Errorf("explicit session mount lost: %v", got.SessionMounts)
	}
	if st, err := os.Stat(wantHost); err != nil || !st.IsDir() {
		t.Errorf("session state dir should be created: %v", err)
	}
	if got.Env["CLAUDE_CONFIG_DIR"] != sandbox.HomeDir+"/.claude" {
		t.Errorf("profile state env missing: %v", got.Env)
	}
	if got.Env["CI"] != "1" || got.Env["FOO"] != "bar" {
		t.Errorf("env = %v (CI must stay 1, caller env kept)", got.Env)
	}
}

func TestRun_ProfileStateEnvWithoutSessionDir(t *testing.T) {
	runner, rt := newRunner()
	if _, err := runner.Run(context.Background(), baseReq(t)); err != nil {
		t.Fatal(err)
	}
	if rt.reqs[0].Env["CLAUDE_CONFIG_DIR"] != sandbox.HomeDir+"/.claude" {
		t.Errorf("state env must apply for a known profile even without SessionDir: %v", rt.reqs[0].Env)
	}
	if len(rt.reqs[0].SessionMounts) != 0 {
		t.Errorf("no mounts expected without SessionDir: %v", rt.reqs[0].SessionMounts)
	}
}

func TestRun_SessionDirValidation(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*Request)
	}{
		{"unknown profile", func(r *Request) { r.Profile = "custom"; r.SessionDir = "/abs/dir" }},
		{"relative session dir", func(r *Request) { r.SessionDir = "rel/dir" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := baseReq(t)
			tt.mut(&req)
			runner, _ := newRunner()
			if _, err := runner.Run(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("Run err = %v, want ErrInvalidRequest", err)
			}
			if _, err := runner.Preflight(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("Preflight err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestPreflight_UsesSessionState(t *testing.T) {
	sessionDir := filepath.Join(t.TempDir(), "acct")
	req := baseReq(t)
	req.SessionDir = sessionDir
	req.AuthCheckCommand = "claude auth status"
	runner, rt := newRunner(&sandbox.CommandResult{}, &sandbox.CommandResult{Stdout: `{"loggedIn": true}`})
	if _, err := runner.Preflight(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	auth := rt.reqs[1]
	if auth.SessionMounts[sandbox.HomeDir+"/.claude"] == "" || auth.Env["CLAUDE_CONFIG_DIR"] == "" {
		t.Errorf("auth check must see the persisted login: mounts=%v env=%v", auth.SessionMounts, auth.Env)
	}
}

func TestRunAndPreflightPassToolVersions(t *testing.T) {
	pins := map[string]string{"agy": "1.4.10"}
	r, rt := newRunner()
	req := baseReq(t)
	req.ToolVersions = pins
	req.AuthCheckCommand = "true"
	if _, err := r.Preflight(context.Background(), req); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if _, err := r.Run(context.Background(), req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rt.reqs) != 3 {
		t.Fatalf("requests = %d, want 3 (binary check, auth check, run)", len(rt.reqs))
	}
	for i, sr := range rt.reqs {
		if sr.ToolVersions["agy"] != "1.4.10" {
			t.Errorf("request %d lacks the pin: %v", i, sr.ToolVersions)
		}
	}
}

// A stdin run with nothing to script starts the CLI directly: no shell, no prompt file, the
// prompt reaches the process in memory, and the state directory stays outside the workspace.
func TestRun_DirectExecForStdinRuns(t *testing.T) {
	req := baseReq(t)
	req.Args = []string{"-p"}
	req.PromptViaStdin = true
	req.Prompt = "line one\n$(rm -rf /) 'quoted'"
	runner, rt := newRunner()
	rt.onRun = func(r sandbox.CommandRequest) {
		if _, err := os.Stat(filepath.Join(r.StateDir, "prompt.md")); !os.IsNotExist(err) {
			t.Errorf("direct exec must not write a prompt file: %v", err)
		}
	}
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := rt.reqs[0]
	if want := []string{"claude", "-p"}; !slices.Equal(got.Command, want) {
		t.Errorf("Command = %q, want %q", got.Command, want)
	}
	if string(got.Stdin) != req.Prompt || got.WorkDir != "/workspace" || got.StateDir == "" || got.StateWritable {
		t.Errorf("request = %+v", got)
	}
	if entries, _ := os.ReadDir(req.Workspace); len(entries) != 0 {
		t.Errorf("workspace touched: %v", entries)
	}
}

// Anything that needs a script (setup, cleanup, capture) keeps using the shell.
func TestRun_ScriptedRunsKeepTheShell(t *testing.T) {
	for name, mutate := range map[string]func(*Request){
		"setup":   func(r *Request) { r.Setup = "true" },
		"cleanup": func(r *Request) { r.Cleanup = "true" },
		"capture": func(r *Request) { r.CaptureFiles = []string{"o"} },
	} {
		t.Run(name, func(t *testing.T) {
			req := baseReq(t)
			req.Args, req.PromptViaStdin = []string{"-p"}, true
			mutate(&req)
			runner, rt := newRunner()
			if _, err := runner.Run(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if got := rt.reqs[0]; got.Command[0] != "bash" || got.Stdin != nil {
				t.Errorf("request = %+v", got)
			}
		})
	}
}

func TestRun_RejectsProtectedEnv(t *testing.T) {
	for _, name := range []string{"HOME", "PATH", "BASH_ENV", "LD_PRELOAD", "AICLI_CONTEXT_DIR", "CLAUDE_CONFIG_DIR"} {
		req := baseReq(t)
		req.Env = map[string]string{name: "x"}
		runner, rt := newRunner()
		if _, err := runner.Run(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: err = %v", name, err)
		}
		if len(rt.reqs) != 0 {
			t.Errorf("%s: the runtime was called", name)
		}
	}
}

func TestRun_StateRootIsHonoredAndCleaned(t *testing.T) {
	root := t.TempDir()
	req := baseReq(t)
	runner, rt := newRunner()
	runner.StateRoot = root
	rt.onRun = func(r sandbox.CommandRequest) {
		if !strings.HasPrefix(r.StateDir, root+string(filepath.Separator)) {
			t.Errorf("StateDir = %q, want under %q", r.StateDir, root)
		}
	}
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("state root not cleaned: %v", entries)
	}
}

func TestRun_CaptureLimitAndStructuredStdout(t *testing.T) {
	for name, tc := range map[string]struct {
		in   int64
		want int64
	}{"default": {0, DefaultMaxCaptureBytes}, "explicit": {1024, 1024}, "unbounded": {-1, 0}} {
		t.Run(name, func(t *testing.T) {
			req := baseReq(t)
			req.MaxCaptureBytes = tc.in
			runner, rt := newRunner()
			if _, err := runner.Run(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if got := rt.reqs[0]; got.MaxCaptureBytes != tc.want || got.StructuredStdout {
				t.Errorf("MaxCaptureBytes = %d (want %d), StructuredStdout = %v", got.MaxCaptureBytes, tc.want, got.StructuredStdout)
			}
		})
	}
}

// Truncation and the output limit are reported, and a repeated stdout line in a structured
// stream is not a loop while the same text on stderr is.
func TestClassify_OutputLimitsAndStructuredLoops(t *testing.T) {
	reg, err := builtin.New()
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Profile: "claude_code"}
	repeated := strings.Repeat("error: connection refused\n", 40)

	res := classify(reg, req, "/home", &sandbox.CommandResult{Stdout: "head\n[... 99 bytes omitted ...]\ntail", OutputTruncated: true}, "x", nil)
	if !res.OutputTruncated || !res.Success {
		t.Errorf("truncated but successful run: %+v", res)
	}
	res = classify(reg, req, "/home", &sandbox.CommandResult{Stdout: "partial", Killed: true, KillReason: sandbox.KillReasonOutputLimit, OutputLimitExceeded: true, ExitCode: 143}, "x", nil)
	if res.Success || !res.OutputLimitExceeded || !strings.Contains(res.Error, "size limit") {
		t.Errorf("output limit: %+v", res)
	}
	if res := classify(reg, req, "/home", &sandbox.CommandResult{Stdout: repeated}, "x", &streamState{completed: true}); res.LoopKilled || !res.Success {
		t.Errorf("a structured stdout repeat was called a loop: %+v", res)
	}
	if res := classify(reg, req, "/home", &sandbox.CommandResult{Stdout: repeated}, "x", nil); !res.LoopKilled {
		t.Errorf("an unstructured repeat must stay a loop: %+v", res)
	}
	if res := classify(reg, req, "/home", &sandbox.CommandResult{Stderr: repeated}, "x", &streamState{completed: true}); !res.LoopKilled {
		t.Errorf("a stderr repeat must stay a loop: %+v", res)
	}
}

// The runtime stages a login into the session mount; the Runner removes it whatever the outcome,
// so a plaintext token never stays in the directory a caller keeps between turns.
func TestRun_StagedLoginsAreRemovedFromTheSessionDir(t *testing.T) {
	for name, tc := range map[string]struct {
		fail   bool
		cancel bool
	}{"success": {}, "runtime error": {fail: true}, "cancelled": {cancel: true}} {
		t.Run(name, func(t *testing.T) {
			sessionDir := filepath.Join(t.TempDir(), "claude_code", "c1")
			login := filepath.Join(sessionDir, ".claude", ".credentials.json")
			other := filepath.Join(sessionDir, ".claude", "projects", "keep.jsonl")
			req := baseReq(t)
			req.SessionDir = sessionDir
			req.CredentialFiles = map[string]string{".claude/.credentials.json": "TOKEN"}
			runner, rt := newRunner()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rt.onRun = func(sandbox.CommandRequest) {
				for _, p := range []string{login, other} {
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Error(err)
					}
					if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
						t.Error(err)
					}
				}
				if tc.cancel {
					cancel()
				}
			}
			if tc.fail {
				rt.err = errors.New("boom")
			}
			_, _ = runner.Run(ctx, req)
			if _, err := os.Stat(login); !os.IsNotExist(err) {
				t.Errorf("the staged login is still in the session directory (err = %v)", err)
			}
			if _, err := os.Stat(other); err != nil {
				t.Errorf("the CLI's own session state was removed: %v", err)
			}
		})
	}
}

// reclaimable is a runtime that keeps the files of a lease until Discard.
type reclaimable struct {
	*sandboxmock.Runtime
	sandbox.Reclaimer
}

// With a lease, the session directory may hold the only copy of a login: it stays for Reclaim.
func TestRun_LeavesALoginThatIsNotAccountedFor(t *testing.T) {
	changed := &sandbox.CommandResult{UpdatedCredentialFiles: map[string]string{"/home/agent/.claude/.credentials.json": "NEW"}}
	for name, tt := range map[string]struct {
		lease string
		res   *sandbox.CommandResult
		err   error
		plain bool // a runtime that cannot reclaim
		kept  bool
	}{
		"unchanged":                     {lease: "L"},
		"changed":                       {lease: "L", res: changed, kept: true},
		"changed, no lease":             {res: changed},
		"changed, nobody could find it": {lease: "L", res: changed, plain: true},
		"may still run":                 {lease: "L", err: sandbox.ErrNotStopped, kept: true},
		"may still run, no lease":       {err: sandbox.ErrNotStopped},
		"failed":                        {lease: "L", err: errors.New("boom")},
	} {
		t.Run(name, func(t *testing.T) {
			req := baseReq(t)
			req.SessionDir, req.LeaseID = filepath.Join(t.TempDir(), "s"), tt.lease
			req.CredentialFiles = map[string]string{".claude/.credentials.json": "TOKEN"}
			login := filepath.Join(req.SessionDir, ".claude", ".credentials.json")
			mock := &sandboxmock.Runtime{Err: tt.err, OnRun: func(sandbox.CommandRequest) {
				if err := errors.Join(os.MkdirAll(filepath.Dir(login), 0o755), os.WriteFile(login, []byte("NEW"), 0o600)); err != nil {
					t.Error(err)
				}
			}}
			if tt.res != nil {
				mock.Results = []*sandbox.CommandResult{tt.res}
			}
			var rt sandbox.Runtime = reclaimable{Runtime: mock}
			if tt.plain {
				rt = mock
			}
			_, _ = (&Runner{Runtime: rt}).Run(t.Context(), req)
			if _, err := os.Stat(login); (err == nil) != tt.kept {
				t.Errorf("kept: %v, want %v", err == nil, tt.kept)
			}
		})
	}
}

// agy 1.6.1 also reads and writes its login under a "-unified" name. A file of that name in the
// session directory is a login: a stale one must not reach the CLI, and one the CLI wrote during
// the run is the refreshed login, to be handed back and not left behind.
func TestRun_LoginAliasInTheSessionDir(t *testing.T) {
	const canonical = ".gemini/antigravity-cli/antigravity-oauth-token"
	for name, written := range map[string]string{"the CLI writes it": "refreshed", "the CLI does not": ""} {
		t.Run(name, func(t *testing.T) {
			sessionDir := filepath.Join(t.TempDir(), "s")
			alias := filepath.Join(sessionDir, filepath.FromSlash(canonical)+"-unified")
			write := func(content string) {
				if err := os.MkdirAll(filepath.Dir(alias), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(alias, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("stale")
			req := baseReq(t)
			req.Profile, req.Command, req.Args = "antigravity", "agy", []string{"-p", promptInstruction}
			req.SessionDir, req.CredentialFiles = sessionDir, map[string]string{canonical: "staged"}
			runner, rt := newRunner()
			rt.onRun = func(sandbox.CommandRequest) {
				if _, err := os.Stat(alias); !os.IsNotExist(err) {
					t.Errorf("a stale login is there for the CLI to use (err = %v)", err)
				}
				if written != "" {
					write(written)
				}
			}
			res, err := runner.Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(alias); !os.IsNotExist(err) {
				t.Errorf("the login is still in the session directory (err = %v)", err)
			}
			if got := res.UpdatedCredentialFiles[canonical]; got != written {
				t.Errorf("updated login = %q, want %q", got, written)
			}
		})
	}
}

// Once agy has refreshed a login it leaves an empty "-unified-session" file, and from then on reads the
// login under its "-unified" name alone (recorded on 1.6.1 and 1.6.3). In a session directory that file
// would make every later turn look signed out, as the login is staged under the older name.
func TestRun_LoginMarkerInTheSessionDir(t *testing.T) {
	const canonical = ".gemini/antigravity-cli/antigravity-oauth-token"
	for name, tt := range map[string]struct {
		login map[string]string
		kept  bool
	}{
		"a login is staged":              {map[string]string{canonical: "staged"}, false},
		"the login lives in the session": {nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			sessionDir := t.TempDir()
			marker := filepath.Join(sessionDir, filepath.FromSlash(canonical)+"-unified-session")
			other := filepath.Join(filepath.Dir(marker), "installation_id")
			if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{marker, other} {
				if err := os.WriteFile(f, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			req := baseReq(t)
			req.Profile, req.Command, req.Args = "antigravity", "agy", []string{"-p", promptInstruction}
			req.SessionDir, req.CredentialFiles = sessionDir, tt.login
			runner, rt := newRunner()
			ran := false
			rt.onRun = func(sandbox.CommandRequest) {
				ran = true
				if _, err := os.Stat(marker); (err == nil) != tt.kept {
					t.Errorf("the marker is there for the CLI to see: %v, want %v", err == nil, tt.kept)
				}
				if _, err := os.Stat(other); err != nil {
					t.Errorf("another file of the session is gone: %v", err)
				}
			}
			if _, err := runner.Run(context.Background(), req); err != nil || !ran {
				t.Fatalf("ran = %v, err = %v", ran, err)
			}
		})
	}
}
