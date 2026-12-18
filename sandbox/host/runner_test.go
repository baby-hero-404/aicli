//go:build linux || darwin

package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// run.Runner over the host runtime: paths, session state, credentials and capture all work with
// the runtime's layout instead of the container's.
func TestRunnerOverHostRuntime(t *testing.T) {
	rt := newRuntime(t, func(c *Config) { c.AllowTools = true }) // the stand-in CLI is bash, not a notools profile
	ws, session := t.TempDir(), t.TempDir()
	runner := &run.Runner{Runtime: rt}

	res, err := runner.Run(context.Background(), run.Request{
		Profile: "claude_code", Command: "bash", TaskID: "turn1",
		Args: []string{"-c", `echo "prompt=$(cat {prompt_file})"; echo "pwd=$(pwd)"; echo "home=$HOME cfg=$CLAUDE_CONFIG_DIR ctx=$(cat $AICLI_CONTEXT_DIR/a.md)"
			echo kept > "$CLAUDE_CONFIG_DIR/state"; echo refreshed > "$CLAUDE_CONFIG_DIR/.credentials.json"; echo result > {workdir}/out.txt`},
		Prompt: "hello", Workspace: ws, SessionDir: session,
		CredentialFiles: map[string]string{".claude/.credentials.json": "tok"},
		ContextFiles:    map[string]string{"a.md": "ctx-data"},
		CaptureFiles:    []string{"out.txt"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	realWS, _ := filepath.EvalSymlinks(ws)
	home := filepath.Join(rt.cfg.RunRoot, "turn1", "home")
	if !res.Success {
		t.Fatalf("result = %+v", res)
	}
	for _, want := range []string{"prompt=hello", "pwd=" + realWS, "home=" + home + " cfg=" + home + "/.claude ctx=ctx-data"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output missing %q:\n%s", want, res.Output)
		}
	}
	if res.Files["out.txt"] != "result\n" {
		t.Errorf("captured files = %v", res.Files)
	}
	if b, err := os.ReadFile(filepath.Join(session, ".claude", "state")); err != nil || string(b) != "kept\n" {
		t.Errorf("session state = %q, %v", b, err)
	}
	// Credentials were handed in as a plain file and the refreshed one is reported by HOME-relative path.
	if got := res.UpdatedCredentialFiles[".claude/.credentials.json"]; got != "refreshed\n" {
		t.Errorf("UpdatedCredentialFiles = %v", res.UpdatedCredentialFiles)
	}
	if _, err := os.Stat(filepath.Join(ws, ".aicli")); !os.IsNotExist(err) {
		t.Errorf("the state directory should be removed from the workspace, stat err = %v", err)
	}
	assertRunDirGone(t, rt)

	warn, err := runner.Preflight(context.Background(), run.Request{
		Profile: "claude_code", Command: "bash", TaskID: "turn1", Workspace: ws,
		AuthCheckCommand: `echo '{"loggedIn": true}'`, Env: map[string]string{"X": "1"},
	})
	if err != nil || warn != "" {
		t.Errorf("Preflight = %q, %v", warn, err)
	}
}

// The tool guardrail through the real run.Runner: the registry's own invocation of a notools
// profile passes it, anything that alters the invocation does not.
func TestRunnerGuardrail(t *testing.T) {
	p, _ := profile.Lookup("claude_code_notools")
	marker := filepath.Join(t.TempDir(), "setup-ran")
	base := func() run.Request {
		return run.Request{Profile: "claude_code_notools", Command: p.Command, Args: p.Args, Prompt: "p", Workspace: t.TempDir(), TaskID: "g1"}
	}
	rt := newRuntime(t)
	runner := &run.Runner{Runtime: rt}

	// The CLI is not installed here, so the shell reports 127 — which shows the guardrail let it start.
	res, err := runner.Run(context.Background(), base())
	if err != nil || res.ExitCode != 127 {
		t.Fatalf("registry invocation: %+v, %v", res, err)
	}

	for name, mutate := range map[string]func(*run.Request){
		"extra args":      func(r *run.Request) { r.ExtraArgs = []string{"--allowedTools", "Bash"} },
		"setup snippet":   func(r *run.Request) { r.Setup = "touch " + marker },
		"changed args":    func(r *run.Request) { r.Args = []string{"--allowedTools", "Bash", "-p", "x"} },
		"another profile": func(r *run.Request) { r.Profile = "claude_code" },
	} {
		t.Run(name, func(t *testing.T) {
			req := base()
			mutate(&req)
			if _, err := runner.Run(context.Background(), req); !errors.Is(err, ErrToolsNotAllowed) {
				t.Errorf("err = %v, want ErrToolsNotAllowed", err)
			}
		})
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a refused setup snippet ran")
	}
}

// Exercise the actual host guard and shell boundary without contacting a provider.
// The fixture captures argv and stdin separately, before the work directory is cleaned.
func TestRunnerNoToolsStdin(t *testing.T) {
	const fixture = `
record() {
    printf '%s\n' "$@" > "$OUT/args"
    cat > "$OUT/input"
}
codex() {
    # Codex creates its default state, but rejects an explicit nonexistent home.
    if [ -n "$CODEX_HOME" ] && [ ! -d "$CODEX_HOME" ]; then return 1; fi
    if [ "$1" = --version ]; then echo "codex-cli $VERSION"; return; fi
    test -s .aicli/catalog.json || return 1
    record "$@"
}
claude() { record "$@"; }
agy() { record "$@"; }
`
	script := filepath.Join(t.TempDir(), "cli.sh")
	if err := os.WriteFile(script, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &run.Runner{Runtime: newRuntime(t)}
	for _, ref := range []string{"openai_codex_notools", "claude_code_notools", "antigravity_notools"} {
		t.Run(ref, func(t *testing.T) {
			p, ok := profile.Lookup(ref)
			if !ok {
				t.Fatalf("missing profile %s", ref)
			}
			out := t.TempDir()
			prompt := "--extra '\" $(exit 9)\n" + strings.Repeat("đ", 70000)
			req := run.Request{
				Profile: ref, Command: p.Command, Args: p.Args, Prompt: prompt, PromptViaStdin: true,
				Workspace: t.TempDir(), TaskID: "stdin",
				Env: map[string]string{"BASH_ENV": script, "OUT": out, "VERSION": "0.177.0"},
			}
			res, err := runner.Run(t.Context(), req)
			if err != nil || !res.Success {
				t.Fatalf("Run: %+v, %v", res, err)
			}
			args, err := os.ReadFile(filepath.Join(out, "args"))
			if err != nil {
				t.Fatal(err)
			}
			argv := string(args)
			if strings.Contains(argv, "prompt.md") || strings.Contains(argv, "--extra") || strings.Contains(res.Command, "--extra") {
				t.Fatal("stdin invocation leaked the prompt or supplied a second file prompt")
			}
			input, err := os.ReadFile(filepath.Join(out, "input"))
			if err != nil {
				t.Fatal(err)
			}
			want := prompt
			switch ref {
			case "openai_codex_notools":
				if !strings.HasSuffix(argv, "\n-\n") || strings.Contains(argv, "\n\n") ||
					!strings.Contains(argv, "--sandbox\nread-only\n") || !strings.Contains(argv, "mcp_servers={}\n") {
					t.Fatalf("unsafe or ambiguous Codex invocation: %q", argv)
				}
			case "antigravity_notools":
				if !strings.Contains(argv, "--input-format\nstream-json\n") {
					t.Fatal("agy needs framed input for multiline text")
				}
				want = `{"event":"user","message":{"content":"--extra '\" $(exit 9)\n` + strings.Repeat("đ", 70000) + "\"}}\n"
			}
			if string(input) != want {
				t.Fatalf("stdin did not contain exactly one prompt: got %d bytes, want %d", len(input), len(want))
			}
			if _, err := os.Stat(filepath.Join(req.Workspace, ".aicli")); !os.IsNotExist(err) {
				t.Fatalf("run state was not removed: %v", err)
			}
			if ref != "openai_codex_notools" {
				return
			}
			req.PromptViaStdin = false
			if _, err := runner.Run(t.Context(), req); !errors.Is(err, run.ErrInvalidRequest) {
				t.Fatalf("missing stdin: %v", err)
			}
			req.PromptViaStdin = true
			req.ResumeSessionID = "previous"
			if _, err := runner.Run(t.Context(), req); !errors.Is(err, run.ErrInvalidRequest) {
				t.Fatalf("unexpected resume: %v", err)
			}
			req.ResumeSessionID = ""
			req.Env["VERSION"] = "0.178.0"
			req.Env["OUT"] = t.TempDir()
			res, err = runner.Run(t.Context(), req)
			if err != nil || res.Success || !strings.Contains(res.Output, "0.177.0") {
				t.Fatalf("unverified Codex version: %+v, %v", res, err)
			}
			if _, err := os.Stat(filepath.Join(req.Env["OUT"], "input")); !os.IsNotExist(err) {
				t.Fatal("unverified Codex received a prompt")
			}
			req.ExtraArgs = []string{"--enable", "shell_tool"}
			if _, err := runner.Run(t.Context(), req); !errors.Is(err, ErrToolsNotAllowed) {
				t.Fatalf("unsafe override: %v", err)
			}
			req.ExtraArgs = nil
			state := filepath.Join(req.Workspace, ".aicli")
			if err := os.Mkdir(state, 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := runner.Run(t.Context(), req); !errors.Is(err, os.ErrExist) {
				t.Fatalf("reused untrusted state: %v", err)
			}
			if _, err := os.Stat(state); err != nil {
				t.Fatalf("removed a pre-existing state directory: %v", err)
			}
		})
	}
}

func BenchmarkHostRun(b *testing.B) {
	cfg := Config{RunRoot: b.TempDir()}
	rt, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ws := b.TempDir()
	req := sandbox.CommandRequest{TaskID: "bench", Workspace: ws, Command: []string{"true"}, Profile: "claude_code_notools"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := rt.Run(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}
