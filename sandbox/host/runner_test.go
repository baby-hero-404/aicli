//go:build linux || darwin

package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/pintest"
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

// The tool guardrail through the real run.Runner: the registry's own invocation of a pinned
// notools profile passes it, anything that alters the invocation does not, and a profile
// without a pinned version is never trusted.
func TestRunnerGuardrail(t *testing.T) {
	p, _ := profileset.Lookup("openai_codex_notools")
	marker := filepath.Join(t.TempDir(), "setup-ran")
	out := t.TempDir()
	base := func() run.Request {
		return run.Request{
			Profile: "openai_codex_notools", Command: p.Command, Args: p.Args, Prompt: "p", PromptViaStdin: true,
			Workspace: t.TempDir(), TaskID: "g1", Env: map[string]string{"OUT": out},
		}
	}
	bin := writeFakeCLIs(t)
	rt := newRuntime(t, guarded, func(c *Config) { c.PATH = bin + ":" + defaultPATH })
	runner := &run.Runner{Runtime: rt}

	res, err := runner.Run(context.Background(), base())
	if err != nil || !res.Success {
		t.Fatalf("registry invocation: %+v, %v", res, err)
	}

	for name, mutate := range map[string]func(*run.Request){
		"extra args":      func(r *run.Request) { r.ExtraArgs = []string{"--enable", "shell_tool"} },
		"setup snippet":   func(r *run.Request) { r.Setup = "touch " + marker },
		"changed args":    func(r *run.Request) { r.Args = []string{"exec", "-"} },
		"another profile": func(r *run.Request) { r.Profile = "openai_codex" },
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

	// An unpinned NoTools profile must be refused by the host gate.
	unpinned := &Runtime{cfg: Config{RunRoot: t.TempDir()}}
	if err := unpinned.gateBinaryProfile(context.Background(), sandbox.CommandRequest{Profile: "unpinned_notools", Command: []string{"claude"}}, profile.Profile{Command: "claude", NoTools: true}, true); !errors.Is(err, ErrToolsNotAllowed) || !strings.Contains(err.Error(), "pinned") {
		t.Errorf("unpinned profile: err = %v", err)
	}
}

// The host checks the binary itself: a runner with no probe of its own (a direct runtime call)
// still cannot start a CLI whose version is not the pinned one, and an internal --version probe
// may only ask for the version.
func TestHostGate_VerifiesTheBinaryItself(t *testing.T) {
	bin := writeFakeCLIs(t)
	rt := newRuntime(t, guarded, func(c *Config) { c.PATH = bin + ":" + defaultPATH })
	p, _ := profileset.Lookup("openai_codex_notools")
	mk := func(version string, mutate func(*sandbox.CommandRequest)) sandbox.CommandRequest {
		setFakeCodexVersion(t, bin, version)
		req := sandbox.CommandRequest{
			TaskID: "gate", Workspace: t.TempDir(), Profile: "openai_codex_notools",
			Command: []string{"codex", "--version"}, Env: map[string]string{"OUT": t.TempDir()}, InternalProbe: true,
		}
		mutate(&req)
		return req
	}
	// A probe is let through whatever the version is, so the caller can report the mismatch.
	if res, err := rt.Run(t.Context(), mk("9.9.9", func(*sandbox.CommandRequest) {})); err != nil || !strings.Contains(res.Stdout, "9.9.9") {
		t.Fatalf("probe: %+v, %v", res, err)
	}
	// A probe may not carry anything else.
	if _, err := rt.Run(t.Context(), mk("9.9.9", func(r *sandbox.CommandRequest) { r.Command = []string{"codex", "exec", "x"} })); !errors.Is(err, ErrToolsNotAllowed) {
		t.Errorf("probe with other arguments: %v", err)
	}
	// A real run of the wrong version is refused, the right one runs.
	real := func(version string) error {
		_, err := rt.Run(t.Context(), mk(version, func(r *sandbox.CommandRequest) {
			r.InternalProbe, r.Command, r.Stdin = false, append([]string{"codex"}, "exec", "-C", "/nowhere"), []byte("x")
		}))
		return err
	}
	if err := real("9.9.9"); !errors.Is(err, ErrToolsNotAllowed) || !strings.Contains(err.Error(), "9.9.9") {
		t.Errorf("wrong version: %v", err)
	}
	if err := real(p.PinnedVersion); errors.Is(err, ErrToolsNotAllowed) {
		t.Errorf("pinned version refused: %v", err)
	}
	// Through a shell the host cannot know which binary runs, so it refuses.
	if _, err := rt.Run(t.Context(), mk(p.PinnedVersion, func(r *sandbox.CommandRequest) {
		r.InternalProbe, r.Command = false, []string{"bash", "-lc", "codex --version"}
	})); !errors.Is(err, ErrToolsNotAllowed) {
		t.Errorf("shell invocation: %v", err)
	}
}

// writeFakeCLIs installs stand-ins for the CLIs in a directory and returns it. They record argv
// and stdin separately under $OUT; the codex one also checks the private catalog it was pointed
// at and reports the pinned version (see setFakeCodexVersion).
func writeFakeCLIs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	record := `#!/bin/sh
printf '%s\n' "$@" > "$OUT/args"
cat > "$OUT/input"
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(record), 0o755); err != nil {
		t.Fatal(err)
	}
	setFakeClaudeVersion(t, dir, pintest.Version("claude_code_notools"))
	setFakeCodexVersion(t, dir, pintest.Version("openai_codex_notools"))
	return dir
}

// setFakeClaudeVersion replaces the fake claude with one reporting version, like
// setFakeCodexVersion, and answers a turn with a successful result event.
func setFakeClaudeVersion(t *testing.T, dir, version string) {
	t.Helper()
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo "` + version + ` (Claude Code)"; exit 0; fi
printf '%s\n' "$@" > "$OUT/args"
cat > "$OUT/input"
echo '{"type":"result","subtype":"success","is_error":false,"session_id":"s"}'
`
	writeFakeBinary(t, filepath.Join(dir, "claude"), script, version)
}

// setFakeCodexVersion replaces the fake codex with one reporting version. The file is a new one
// with a later modification time, like an upgrade in place, so cached version answers go stale.
func setFakeCodexVersion(t *testing.T, dir, version string) {
	t.Helper()
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo "codex-cli ` + version + `"; exit 0; fi
dir=
for a in "$@"; do if [ "$prev" = -C ]; then dir=$a; fi; prev=$a; done
test -s "$dir/catalog.json" || exit 1
printf '%s\n' "$@" > "$OUT/args"
cat > "$OUT/input"
echo '{"type":"turn.completed"}'
`
	writeFakeBinary(t, filepath.Join(dir, "codex"), script, version)
}

// writeFakeBinary writes script as a new file with a later modification time, like an upgrade in
// place, so cached version answers go stale.
func writeFakeBinary(t *testing.T, path, script, version string) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Duration(len(version)) * time.Hour * 24 * 365 / 10)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

// Exercise the actual host guard and shell boundary without contacting a provider.
func TestRunnerNoToolsStdin(t *testing.T) {
	bin := writeFakeCLIs(t)
	runner := &run.Runner{Runtime: newRuntime(t, guarded, func(c *Config) { c.PATH = bin + ":" + defaultPATH })}
	for _, ref := range []string{"openai_codex_notools"} {
		t.Run(ref, func(t *testing.T) {
			p, ok := profileset.Lookup(ref)
			if !ok {
				t.Fatalf("missing profile %s", ref)
			}
			out := t.TempDir()
			prompt := "--extra '\" $(exit 9)\n" + strings.Repeat("đ", 70000)
			req := run.Request{
				Profile: ref, Command: p.Command, Args: p.Args, Prompt: prompt, PromptViaStdin: true,
				Workspace: t.TempDir(), TaskID: "stdin",
				Env: map[string]string{"OUT": out},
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
			if ref == "openai_codex_notools" {
				if !strings.HasSuffix(argv, "\n-\n") || strings.Contains(argv, "\n\n") ||
					!strings.Contains(argv, "--sandbox\nread-only\n") || !strings.Contains(argv, "mcp_servers={}\n") {
					t.Fatalf("unsafe or ambiguous Codex invocation: %q", argv)
				}
			}
			if string(input) != prompt {
				t.Fatalf("stdin did not contain exactly one prompt: got %d bytes, want %d", len(input), len(prompt))
			}
			if entries, err := os.ReadDir(req.Workspace); err != nil || len(entries) != 0 {
				t.Fatalf("the workspace was touched: %v, %v", entries, err)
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
			setFakeCodexVersion(t, bin, "0.178.0")
			req.Env["OUT"] = t.TempDir()
			res, err = runner.Run(t.Context(), req)
			if !errors.Is(err, run.ErrVersionMismatch) || !strings.Contains(err.Error(), pintest.Version("openai_codex_notools")) {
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
			// A caller's own .aicli directory is never read, reused or removed.
			state := filepath.Join(req.Workspace, ".aicli")
			if err := os.Mkdir(state, 0o700); err != nil {
				t.Fatal(err)
			}
			setFakeCodexVersion(t, bin, pintest.Version("openai_codex_notools"))
			req.Env["OUT"] = out
			if res, err := runner.Run(t.Context(), req); err != nil || !res.Success {
				t.Fatalf("run with a pre-existing .aicli: %+v, %v", res, err)
			}
			if _, err := os.Stat(state); err != nil {
				t.Fatalf("removed a pre-existing state directory: %v", err)
			}
		})
	}
}

// claude_code_notools is host-eligible only through its pin: the pinned binary runs and gets the
// prompt on stdin, any other release is refused before it receives one.
func TestRunnerClaudeNoToolsIsPinned(t *testing.T) {
	bin := writeFakeCLIs(t)
	runner := &run.Runner{Runtime: newRuntime(t, guarded, func(c *Config) { c.PATH = bin + ":" + defaultPATH })}
	p, ok := profileset.Lookup("claude_code_notools")
	if !ok || p.PinnedVersion == "" {
		t.Fatalf("claude_code_notools = %+v, %v", p, ok)
	}
	out := t.TempDir()
	req := run.Request{
		Profile: "claude_code_notools", Command: p.Command, Args: p.Args, Prompt: "hello", PromptViaStdin: true,
		Workspace: t.TempDir(), TaskID: "claude-pin", Env: map[string]string{"OUT": out},
	}
	if res, err := runner.Run(t.Context(), req); err != nil || !res.Success {
		t.Fatalf("pinned claude: %+v, %v", res, err)
	}
	if input, err := os.ReadFile(filepath.Join(out, "input")); err != nil || string(input) != "hello" {
		t.Fatalf("stdin = %q, %v", input, err)
	}

	setFakeClaudeVersion(t, bin, "2.1.353")
	req.Env["OUT"] = t.TempDir()
	if _, err := runner.Run(t.Context(), req); !errors.Is(err, run.ErrVersionMismatch) || !strings.Contains(err.Error(), p.PinnedVersion) {
		t.Fatalf("other claude release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(req.Env["OUT"], "input")); !os.IsNotExist(err) {
		t.Fatal("an unpinned claude received a prompt")
	}
}

// Request.Env may not override what decides where a CLI keeps its state or which shell startup
// file runs.
func TestRunnerRejectsProtectedEnv(t *testing.T) {
	runner := &run.Runner{Runtime: newRuntime(t)}
	for _, name := range []string{"BASH_ENV", "HOME", "PATH", "LD_PRELOAD", "CODEX_HOME", "AICLI_X", "CLAUDE_CONFIG_DIR"} {
		_, err := runner.Run(t.Context(), run.Request{
			Profile: "claude_code_notools", Command: "claude", Prompt: "x", PromptViaStdin: true, Workspace: t.TempDir(),
			TaskID: "env", Env: map[string]string{name: "x"},
		})
		if !errors.Is(err, run.ErrInvalidRequest) {
			t.Errorf("%s: err = %v, want ErrInvalidRequest", name, err)
		}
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

// antigravity_notools is not proven to disable every tool, so a host runtime that does not allow
// tools must refuse it instead of running it with no container.
func TestRunner_RefusesUnprovenAntigravityNoTools(t *testing.T) {
	p, ok := profileset.Lookup("antigravity_notools")
	if !ok {
		t.Fatal("missing profile antigravity_notools")
	}
	runner := &run.Runner{Runtime: newRuntime(t, guarded)}
	req := run.Request{
		Profile: "antigravity_notools", Command: p.Command, Args: p.Args, Prompt: "hi", PromptViaStdin: true,
		Workspace: t.TempDir(), TaskID: "unproven",
	}
	if _, err := runner.Run(t.Context(), req); !errors.Is(err, ErrToolsNotAllowed) {
		t.Fatalf("err = %v, want ErrToolsNotAllowed", err)
	}
}

// A binary that prints the pinned version and then fails is not the verified CLI.
func TestGate_VersionProbeMustExitCleanly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'codex-cli "+pintest.Version("openai_codex_notools")+"'\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rt := newRuntime(t, func(c *Config) { c.PATH = dir + ":" + defaultPATH })
	if v, err := rt.binaryVersion(t.Context(), path); err == nil {
		t.Errorf("binaryVersion = %q, nil; want an error for a failing --version", v)
	}
}
