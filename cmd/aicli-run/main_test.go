package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// Values that must never reach an output. refreshValue has no recognizable secret shape, so only
// the exact-value scrubbing can remove it.
const (
	refreshValue  = "plainvalue-without-any-known-shape"
	accountValue  = "acct-0123456789"
	loginJSON     = `{"tokens":{"refresh_token":"` + refreshValue + `","account_id":"` + accountValue + `"}}`
	containerCred = "/home/agent/.codex/auth.json"
)

type env struct {
	home, workspace, out, prompt string
	rt                           *sandboxmock.Runtime
	stdout, stderr               bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{home: t.TempDir(), workspace: t.TempDir(), out: filepath.Join(t.TempDir(), "out"), rt: &sandboxmock.Runtime{}}
	if err := os.MkdirAll(filepath.Join(e.home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.writeLogin(t, loginJSON)
	e.prompt = filepath.Join(t.TempDir(), "prompt.md")
	if err := os.WriteFile(e.prompt, []byte("do the task"), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) loginPath() string { return filepath.Join(e.home, ".codex", "auth.json") }

func (e *env) writeLogin(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(e.loginPath(), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e *env) run(ctx context.Context, extra ...string) int {
	args := append([]string{"--profile", "openai_codex", "--workspace", e.workspace, "--prompt-file", e.prompt, "--out", e.out}, extra...)
	return runCommand(ctx, args, &e.stdout, &e.stderr, deps{
		newRuntime: func(dockerrt.Config) (sandbox.Runtime, error) { return e.rt, nil },
		home:       func() (string, error) { return e.home, nil },
		commit:     func() commitInfo { return commitInfo{Revision: "abc123", Modified: true} },
	})
}

func (e *env) result(t *testing.T) resultFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.out, resultName))
	if err != nil {
		t.Fatalf("read run.json: %v", err)
	}
	var r resultFile
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("run.json is not JSON: %v", err)
	}
	return r
}

func (e *env) outputs(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	all.WriteString(e.stdout.String() + e.stderr.String())
	entries, err := os.ReadDir(e.out)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range entries {
		b, _ := os.ReadFile(filepath.Join(e.out, f.Name()))
		all.Write(b)
	}
	return all.String()
}

func TestRun_Success(t *testing.T) {
	e := newEnv(t)
	e.rt.Results = []*sandbox.CommandResult{{
		Stdout: `{"type":"thread.started","thread_id":"t-1"}` + "\n" + `{"echo":"` + refreshValue + `"}` + "\n",
	}}
	if code := e.run(context.Background(), "--tool-version", "codex=0.175.0", "--", "exec", "--json", "-m", "m", "-"); code != exitOK {
		t.Fatalf("exit = %d, stderr: %s", code, e.stderr.String())
	}

	reqs := e.rt.Requests()
	if len(reqs) != 1 {
		t.Fatalf("runtime got %d requests, want 1", len(reqs))
	}
	req := reqs[0]
	if got := req.CredentialFiles[containerCred]; got != loginJSON {
		t.Errorf("login not injected at %s", containerCred)
	}
	if len(req.CredentialFiles) != 1 {
		t.Errorf("injected %d files, want only the login file", len(req.CredentialFiles))
	}
	if req.ToolVersions["codex"] != "0.175.0" {
		t.Errorf("ToolVersions = %v", req.ToolVersions)
	}
	script := strings.Join(req.Command, " ")
	if !strings.Contains(script, "'exec' '--json' '-m' 'm' '-'") || strings.Contains(script, "--full-auto") {
		t.Errorf("arguments were not replaced exactly: %s", script)
	}
	if !strings.Contains(script, "< '/workspace/.aicli/prompt.md'") {
		t.Errorf("prompt is not fed on stdin: %s", script)
	}
	for _, m := range req.SessionMounts {
		if strings.Contains(m, e.home) {
			t.Errorf("HOME is mounted: %v", req.SessionMounts)
		}
	}

	r := e.result(t)
	if !r.Success || r.ExitCode != 0 || r.Profile != "openai_codex" || r.WroteBack != writeBackDisabled {
		t.Errorf("run.json = %+v", r)
	}
	if r.ToolVersions["codex"] != "0.175.0" || len(r.CredentialFiles) != 1 || r.CredentialFiles[0] != ".codex/auth.json" {
		t.Errorf("run.json tools or credential names = %+v", r)
	}
	if r.AICLICommit.Revision != "abc123" || !r.AICLICommit.Modified {
		t.Errorf("commit = %+v", r.AICLICommit)
	}
	trace, _ := os.ReadFile(filepath.Join(e.out, traceName))
	if !strings.Contains(string(trace), `"thread_id":"t-1"`) {
		t.Errorf("trace lacks the CLI output: %s", trace)
	}
	if _, err := os.Stat(filepath.Join(e.out, rawTraceName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("raw trace was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.workspace, ".aicli")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("workspace still has .aicli: %v", err)
	}
	if got := e.outputs(t); strings.Contains(got, refreshValue) || strings.Contains(got, accountValue) {
		t.Errorf("a login value reached an output:\n%s", got)
	}
}

func TestRun_UsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no separator", []string{"--profile", "openai_codex"}, `missing "--"`},
		{"no cli arguments", []string{"--profile", "openai_codex", "--workspace", "/w", "--prompt-file", "p", "--out", "o", "--"}, "no CLI arguments"},
		{"missing profile", []string{"--workspace", "/w", "--prompt-file", "p", "--out", "o", "--", "x"}, "--profile is required"},
		{"relative workspace", []string{"--profile", "openai_codex", "--workspace", "w", "--prompt-file", "p", "--out", "o", "--", "x"}, "absolute"},
		{"bad tool version", []string{"--profile", "openai_codex", "--workspace", "/w", "--prompt-file", "p", "--out", "o", "--tool-version", "codex", "--", "x"}, "tool=version"},
		{"stray positional", []string{"--profile", "openai_codex", "oops", "--", "x"}, "unexpected argument"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			rt := &sandboxmock.Runtime{}
			code := runCommand(context.Background(), tc.args, &bytes.Buffer{}, &stderr, deps{
				newRuntime: func(dockerrt.Config) (sandbox.Runtime, error) { return rt, nil },
				home:       func() (string, error) { return t.TempDir(), nil },
				commit:     func() commitInfo { return commitInfo{} },
			})
			if code != exitUsageErr || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("exit = %d, stderr = %q, want %d containing %q", code, stderr.String(), exitUsageErr, tc.want)
			}
			if len(rt.Requests()) != 0 {
				t.Error("a container was requested")
			}
		})
	}
}

func TestRun_PreflightFailuresCreateNoContainer(t *testing.T) {
	t.Run("missing login file", func(t *testing.T) {
		e := newEnv(t)
		if err := os.Remove(e.loginPath()); err != nil {
			t.Fatal(err)
		}
		if code := e.run(context.Background(), "--", "exec"); code != exitUsageErr {
			t.Fatalf("exit = %d", code)
		}
		if !strings.Contains(e.stderr.String(), e.loginPath()) {
			t.Errorf("message does not name the file: %s", e.stderr.String())
		}
		if len(e.rt.Requests()) != 0 {
			t.Error("a container was requested")
		}
	})
	t.Run("symlinked login file", func(t *testing.T) {
		e := newEnv(t)
		target := filepath.Join(t.TempDir(), "real.json")
		if err := os.WriteFile(target, []byte(loginJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(e.loginPath()); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, e.loginPath()); err != nil {
			t.Fatal(err)
		}
		if code := e.run(context.Background(), "--", "exec"); code != exitUsageErr || len(e.rt.Requests()) != 0 {
			t.Errorf("exit = %d, requests = %d", code, len(e.rt.Requests()))
		}
		if strings.Contains(e.stderr.String(), refreshValue) {
			t.Error("message leaks content")
		}
	})
	t.Run("profile without a login file", func(t *testing.T) {
		e := newEnv(t)
		args := []string{"--profile", "antigravity", "--workspace", e.workspace, "--prompt-file", e.prompt, "--out", e.out, "--", "x"}
		code := runCommand(context.Background(), args, &e.stdout, &e.stderr, deps{
			newRuntime: func(dockerrt.Config) (sandbox.Runtime, error) { return e.rt, nil },
			home:       func() (string, error) { return e.home, nil },
			commit:     func() commitInfo { return commitInfo{} },
		})
		if code != exitUsageErr || !strings.Contains(e.stderr.String(), "no known login file") {
			t.Errorf("exit = %d, stderr = %s", code, e.stderr.String())
		}
	})
	t.Run("unknown profile", func(t *testing.T) {
		e := newEnv(t)
		args := []string{"--profile", "nope", "--workspace", e.workspace, "--prompt-file", e.prompt, "--out", e.out, "--", "x"}
		var stderr bytes.Buffer
		code := runCommand(context.Background(), args, &e.stdout, &stderr, deps{home: func() (string, error) { return e.home, nil }})
		if code != exitUsageErr || !strings.Contains(stderr.String(), "unknown profile") {
			t.Errorf("exit = %d, stderr = %s", code, stderr.String())
		}
	})
}

func TestRun_FailedRun(t *testing.T) {
	e := newEnv(t)
	e.rt.Results = []*sandbox.CommandResult{{ExitCode: 3, Stderr: "boom " + refreshValue}}
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d", code)
	}
	r := e.result(t)
	if r.Success || r.ExitCode != 3 {
		t.Errorf("run.json = %+v", r)
	}
	if got := e.outputs(t); strings.Contains(got, refreshValue) {
		t.Errorf("login value leaked:\n%s", got)
	}
}

func TestRun_AuthInvalidIsClassified(t *testing.T) {
	e := newEnv(t)
	e.rt.Results = []*sandbox.CommandResult{{ExitCode: 1, Stderr: "Not logged in"}}
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d", code)
	}
	if r := e.result(t); !r.AuthInvalid || r.Success {
		t.Errorf("run.json = %+v", r)
	}
}

func TestRun_RuntimeErrorKeepsPartialTrace(t *testing.T) {
	e := newEnv(t)
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		// What a runtime streams to LogFilePath before it dies.
		_ = os.WriteFile(req.LogFilePath, []byte("partial output "+refreshValue+"\n"), 0o600)
	}
	e.rt.Err = errors.New("container killed")
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d", code)
	}
	trace, _ := os.ReadFile(filepath.Join(e.out, traceName))
	if !strings.Contains(string(trace), "partial output") || strings.Contains(string(trace), refreshValue) {
		t.Errorf("trace = %q", trace)
	}
	if r := e.result(t); r.Success || !strings.Contains(r.Error, "container killed") {
		t.Errorf("run.json = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(e.out, rawTraceName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("raw trace left behind: %v", err)
	}
}

func TestRun_Interrupt(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.rt.OnRun = func(sandbox.CommandRequest) { cancel() }
	e.rt.Err = context.Canceled
	if code := e.run(ctx, "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d", code)
	}
	if r := e.result(t); !strings.HasPrefix(r.Error, "interrupted") {
		t.Errorf("error = %q", r.Error)
	}
	if _, err := os.Stat(filepath.Join(e.out, traceName)); err != nil {
		t.Errorf("trace.log missing: %v", err)
	}
}

func TestRun_WriteBack(t *testing.T) {
	const refreshed = `{"tokens":{"refresh_token":"rotated-value-9999"}}`
	updated := map[string]string{containerCred: refreshed}
	tests := []struct {
		name       string
		args       []string
		changeHost string // content the host file gets while the run is in progress
		wantFile   string
		wantStatus string
	}{
		{"flag off never writes", nil, "", loginJSON, writeBackDisabled},
		{"flag on, host unchanged", []string{"--write-back"}, "", refreshed, writeBackWritten},
		{"flag on, host changed meanwhile", []string{"--write-back"}, `{"host":"refreshed-first-1111"}`, `{"host":"refreshed-first-1111"}`, writeBackSkipped},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.rt.Results = []*sandbox.CommandResult{{UpdatedCredentialFiles: updated}}
			if tc.changeHost != "" {
				e.rt.OnRun = func(sandbox.CommandRequest) { e.writeLogin(t, tc.changeHost) }
			}
			args := append(append([]string{}, tc.args...), "--", "exec", "-")
			if code := e.run(context.Background(), args...); code != exitOK {
				t.Fatalf("exit = %d, stderr: %s", code, e.stderr.String())
			}
			if got, _ := os.ReadFile(e.loginPath()); string(got) != tc.wantFile {
				t.Errorf("host file = %q, want %q", got, tc.wantFile)
			}
			if r := e.result(t); r.WroteBack != tc.wantStatus {
				t.Errorf("wrote_back = %q, want %q", r.WroteBack, tc.wantStatus)
			}
			if st, _ := os.Stat(e.loginPath()); st.Mode().Perm() != 0o600 {
				t.Errorf("mode = %v, want 0600", st.Mode().Perm())
			}
			entries, _ := os.ReadDir(filepath.Dir(e.loginPath()))
			if len(entries) != 1 {
				t.Errorf("temporary files left in the login directory: %v", entries)
			}
			if got := e.outputs(t); strings.Contains(got, "rotated-value-9999") {
				t.Error("refreshed token reached an output")
			}
		})
	}
}

func TestRun_WriteBackWhenNothingRefreshed(t *testing.T) {
	e := newEnv(t)
	if code := e.run(context.Background(), "--write-back", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if r := e.result(t); r.WroteBack != writeBackUnchanged {
		t.Errorf("wrote_back = %q", r.WroteBack)
	}
}

func TestDockerConfig_Hardening(t *testing.T) {
	cfg := dockerConfig("img:1", 99)
	if cfg.Image != "img:1" || cfg.PidsLimit != 99 ||
		len(cfg.CapDrop) != 1 || cfg.CapDrop[0] != "ALL" ||
		len(cfg.SecurityOpt) != 1 || cfg.SecurityOpt[0] != "no-new-privileges" {
		t.Errorf("config = %+v", cfg)
	}
}

func TestScrubber(t *testing.T) {
	creds := []credFile{{content: `{"a":"longvalue-123","b":"short","c":["nested-secret-9"],"d":{"e":"deepvalue-456"}}`}}
	s := newScrubber(creds)
	in := "x longvalue-123 y short z nested-secret-9 w deepvalue-456 " + creds[0].content
	got := s.Scrub(in)
	for _, leaked := range []string{"longvalue-123", "nested-secret-9", "deepvalue-456", `"a":`} {
		if strings.Contains(got, leaked) {
			t.Errorf("%q survived: %s", leaked, got)
		}
	}
	if !strings.Contains(got, "short") {
		t.Errorf("a value under %d characters was scrubbed: %s", minSecretLen, got)
	}
}
