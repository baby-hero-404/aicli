package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/account"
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
	accounts                     account.Store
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
		openAccountStore: func(string) (account.Store, error) {
			if e.accounts == nil {
				return nil, errors.New("no account store in this test")
			}
			return e.accounts, nil
		},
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
		Stdout: `{"type":"thread.started","thread_id":"t-1"}` + "\n" + `{"echo":"` + refreshValue + `"}` + "\n" + `{"type":"turn.completed"}` + "\n",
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
	if want := []string{"codex", "exec", "--json", "-m", "m", "-"}; !slices.Equal(req.Command, want) {
		t.Errorf("arguments were not replaced exactly: %q", req.Command)
	}
	if len(req.Stdin) == 0 {
		t.Error("the prompt is not fed on stdin")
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
	if _, err := os.Stat(filepath.Join(e.out, legacyRawTraceName)); !errors.Is(err, os.ErrNotExist) {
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
	t.Run("missing login file on the host", func(t *testing.T) {
		e := newEnv(t)
		args := []string{"--profile", "antigravity", "--workspace", e.workspace, "--prompt-file", e.prompt, "--out", e.out, "--", "x"}
		code := runCommand(context.Background(), args, &e.stdout, &e.stderr, deps{
			newRuntime: func(dockerrt.Config) (sandbox.Runtime, error) { return e.rt, nil },
			home:       func() (string, error) { return e.home, nil },
			commit:     func() commitInfo { return commitInfo{} },
		})
		if code != exitUsageErr || !strings.Contains(e.stderr.String(), "is missing") {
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
		// What a runtime streams to LogWriter before it dies.
		_, _ = req.LogWriter.Write([]byte("partial output " + refreshValue + "\n"))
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
	if _, err := os.Stat(filepath.Join(e.out, legacyRawTraceName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("raw trace left behind: %v", err)
	}
}

// run.json never shows the exit code of a success for a command that did not end by itself.
func TestRun_HowTheCommandEnded(t *testing.T) {
	for name, tt := range map[string]struct {
		result   *sandbox.CommandResult
		err      error
		exitCode int
		reason   string
		kind     string
	}{
		"deadline":            {&sandbox.CommandResult{ExitCode: 137}, context.DeadlineExceeded, 137, "deadline_exceeded", "timeout"},
		"never started":       {nil, errors.New("no such image"), -1, "", "error"},
		"deadline, no result": {nil, context.DeadlineExceeded, -1, "", "timeout"},
		"out of memory":       {&sandbox.CommandResult{ExitCode: 137, Killed: true, KillReason: sandbox.KillReasonOOM}, nil, 137, "oom_killed", "out_of_memory"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.rt.Err = tt.err
			if tt.result != nil {
				e.rt.Results = []*sandbox.CommandResult{tt.result}
			}
			if code := e.run(context.Background(), "--", "exec", "-"); code != exitRunFail {
				t.Fatalf("exit = %d", code)
			}
			b, err := os.ReadFile(filepath.Join(e.out, resultName))
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				ExitCode   int    `json:"exit_code"`
				KillReason string `json:"kill_reason"`
				ErrorKind  string `json:"error_kind"`
				Loop       bool   `json:"loop_killed"`
				Success    bool   `json:"success"`
			}
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if got.Success || got.Loop || got.ExitCode != tt.exitCode || got.KillReason != tt.reason || got.ErrorKind != tt.kind {
				t.Errorf("run.json = %+v, want %+v", got, tt)
			}
		})
	}
}

// While a run goes on, and after one that was cut off, nothing pairs its logs with an older result.
func TestRun_OldResultIsGoneBeforeTheRun(t *testing.T) {
	e := newEnv(t)
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	e.rt.OnRun = func(sandbox.CommandRequest) {
		if _, err := os.Stat(filepath.Join(e.out, resultName)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("run.json of the earlier run is still there: %v", err)
		}
	}
	e.run(context.Background(), "--", "exec", "-")
	if r := e.result(t); !r.Success {
		t.Errorf("run.json = %+v", r)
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
	cfg := dockerConfig("img:1", 99, 4<<30, 2)
	if cfg.MemoryBytes != 4<<30 || cfg.NanoCPUs != 2e9 || dockerConfig("i", 0, 0, 0).PidsLimit != -1 {
		t.Errorf("limits = %+v", cfg)
	}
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

func TestRun_ReadOnlyMounts(t *testing.T) {
	ref := t.TempDir()
	e := newEnv(t)
	e.writeLogin(t, loginJSON)
	if code := e.run(context.Background(), "--ro-mount", ref+":/refs/docs", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d, stderr: %s", code, e.stderr.String())
	}
	if got := e.rt.Requests()[0].ReadOnlyMounts["/refs/docs"]; got != ref {
		t.Errorf("ReadOnlyMounts = %v", e.rt.Requests()[0].ReadOnlyMounts)
	}
	if got := e.result(t).ReadOnlyMounts; len(got) != 1 || got[0].Host != ref || got[0].Container != "/refs/docs" {
		t.Errorf("run.json read_only_mounts = %v", e.result(t).ReadOnlyMounts)
	}
}

func TestRun_RejectsBadReadOnlyMounts(t *testing.T) {
	ref := t.TempDir()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no HOME")
	}
	cases := map[string][]string{
		"malformed":        {ref},
		"relative source":  {"rel:/refs"},
		"missing source":   {ref + "/nope:/refs"},
		"host HOME":        {home + ":/refs"},
		"relative target":  {ref + ":refs"},
		"unclean target":   {ref + ":/refs/../x"},
		"workspace":        {ref + ":/workspace"},
		"inside workspace": {ref + ":/workspace/x"},
		"state dir":        {ref + ":/run/aicli"},
		"inside state dir": {ref + ":/run/aicli/context"},
		"sandbox HOME":     {ref + ":/home/agent"},
		"login file":       {ref + ":/home/agent/.codex/auth.json"},
		"toolchain root":   {ref + ":/opt/aicli/tools/codex"},
		"container root":   {ref + ":/"},
		"duplicate target": {ref + ":/refs", ref + ":/refs"},
		"nested targets":   {ref + ":/refs", ref + ":/refs/sub"},
		"covering target":  {ref + ":/refs/sub", ref + ":/refs"},
		"inside HOME":      {ref + ":/home/agent/extra"},
		"colon in source":  {ref + ":x:/refs"},
	}
	for name, vals := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.writeLogin(t, loginJSON)
			args := []string{}
			for _, v := range vals {
				args = append(args, "--ro-mount", v)
			}
			args = append(args, "--", "exec", "-")
			if code := e.run(context.Background(), args...); code != exitUsageErr {
				t.Errorf("exit = %d, want %d; stderr: %s", code, exitUsageErr, e.stderr.String())
			}
			if len(e.rt.Requests()) != 0 {
				t.Error("the runtime was called")
			}
		})
	}
}

func TestRun_InvalidResourceLimitsAndEmptyLogin(t *testing.T) {
	for _, cpu := range []string{"NaN", "+Inf", "1e15", "1e-12"} {
		e := newEnv(t)
		if code := e.run(t.Context(), "--cpus", cpu, "--", "exec", "-"); code != exitUsageErr || len(e.rt.Requests()) != 0 {
			t.Errorf("cpu %q exit %d", cpu, code)
		}
	}
	e := newEnv(t)
	e.writeLogin(t, "  \n")
	if code := e.run(t.Context(), "--", "exec", "-"); code != exitUsageErr || len(e.rt.Requests()) != 0 {
		t.Errorf("empty login exit %d", code)
	}
}

func TestParseMemory(t *testing.T) {
	for in, want := range map[string]int64{"4g": 4 << 30, "512M": 512 << 20, "64k": 64 << 10, "1000": 1000, "0": 0} {
		if got, err := parseMemory(in); err != nil || got != want {
			t.Errorf("parseMemory(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "g", "-1g", "1.5g", "abc", "99999999999g"} {
		if _, err := parseMemory(in); err == nil {
			t.Errorf("parseMemory(%q) accepted", in)
		}
	}
}

func TestRun_ReadonlyRootfs(t *testing.T) {
	e := newEnv(t)
	e.writeLogin(t, loginJSON)
	var got dockerrt.Config
	code := runCommand(context.Background(),
		[]string{"--profile", "openai_codex", "--workspace", e.workspace, "--prompt-file", e.prompt, "--out", e.out, "--readonly-rootfs", "--", "exec", "-"},
		&e.stdout, &e.stderr, deps{
			newRuntime: func(c dockerrt.Config) (sandbox.Runtime, error) { got = c; return e.rt, nil },
			home:       func() (string, error) { return e.home, nil },
			commit:     func() commitInfo { return commitInfo{} },
		})
	if code != exitOK || !got.ReadonlyRootfs {
		t.Errorf("exit %d, config = %+v", code, got)
	}
}

func TestRun_AppliesResourceDefaults(t *testing.T) {
	e := newEnv(t)
	e.writeLogin(t, loginJSON)
	var got dockerrt.Config
	code := runCommand(context.Background(),
		[]string{"--profile", "openai_codex", "--workspace", e.workspace, "--prompt-file", e.prompt, "--out", e.out, "--", "exec", "-"},
		&e.stdout, &e.stderr, deps{
			newRuntime: func(c dockerrt.Config) (sandbox.Runtime, error) { got = c; return e.rt, nil },
			home:       func() (string, error) { return e.home, nil },
			commit:     func() commitInfo { return commitInfo{} },
		})
	if code != exitOK || got.MemoryBytes != 4<<30 || got.NanoCPUs != 2e9 || got.PidsLimit != 512 || got.ReadonlyRootfs {
		t.Errorf("exit %d, config = %+v", code, got)
	}
	if code := e.run(context.Background(), "--memory", "lots", "--", "exec", "-"); code != exitUsageErr {
		t.Errorf("a bad --memory exited %d", code)
	}
}

// The trace on disk never holds an unscrubbed byte, even while the run is still going, even when
// a secret arrives split over several writes, and a stale raw file from an older version goes.
func TestRun_TraceIsScrubbedWhileStreaming(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.out, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(e.out, legacyRawTraceName)
	if err := os.WriteFile(stale, []byte("old secret "+refreshValue), 0o600); err != nil {
		t.Fatal(err)
	}
	var midRun string
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		w := req.LogWriter
		half := len(refreshValue) / 2
		_, _ = w.Write([]byte("line one " + refreshValue[:half]))
		_, _ = w.Write([]byte(refreshValue[half:] + "\nline two\n"))
		_, _ = w.Write([]byte("unfinished " + refreshValue))
		b, _ := os.ReadFile(filepath.Join(e.out, traceName)) // what a SIGKILL right now would leave
		midRun = string(b)
	}
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	if strings.Contains(midRun, refreshValue) || strings.Contains(midRun, "unfinished") {
		t.Errorf("trace.log while running = %q", midRun)
	}
	if !strings.Contains(midRun, "line one") {
		t.Errorf("complete lines should already be on disk: %q", midRun)
	}
	final, _ := os.ReadFile(filepath.Join(e.out, traceName))
	if strings.Contains(string(final), refreshValue) || !strings.Contains(string(final), "unfinished") {
		t.Errorf("trace.log = %q", final)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stale raw trace was left: %v", err)
	}
	entries, _ := os.ReadDir(e.out)
	for _, ent := range entries {
		b, _ := os.ReadFile(filepath.Join(e.out, ent.Name()))
		if strings.Contains(string(b), refreshValue) {
			t.Errorf("%s holds a login value", ent.Name())
		}
	}
}

func TestTraceWriter_LongLineWithoutBreakIsCutWithOverlap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.log")
	s := newScrubber([]credFile{{content: `{"k":"overlap-secret-value"}`}})
	w, err := openTrace(path, s)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	filler := strings.Repeat("x", traceHoldMax-traceHoldTail/2)
	_, _ = w.Write([]byte(filler + "overlap-secret-"))
	_, _ = w.Write([]byte("value tail"))
	if err := w.Finish(""); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "overlap-secret") || !strings.HasSuffix(string(b), "tail") {
		t.Errorf("secret across the hold limit leaked or text lost: ...%q", b[max(0, len(b)-80):])
	}
}

func TestTraceWriter_SecretAcrossForcedCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.log")
	w, err := openTrace(path, newScrubber(nil, refreshValue))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	input := strings.Repeat("x", traceHoldMax) + refreshValue + strings.Repeat("y", traceHoldTail-len(refreshValue)/2)
	_, _ = w.Write([]byte(input))
	if err := w.Finish(""); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != strings.ReplaceAll(input, refreshValue, redacted) {
		t.Errorf("credential crossing the forced cut was not redacted: %v", err)
	}
}

func TestTraceWriter_FallbackOnlyWhenNothingStreamed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.log")
	w, _ := openTrace(path, newScrubber(nil))
	if err := w.Finish("from the runner"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "from the runner" {
		t.Errorf("trace = %q", b)
	}
}

func TestRun_AntigravityNewLoginName(t *testing.T) {
	const target = "/home/agent/.gemini/antigravity-cli/antigravity-oauth-token"
	const login, refreshed = `{"token":"first-value-1111"}`, `{"token":"rotated-value-2222"}`
	e := newEnv(t)
	file := filepath.Join(e.home, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(login), 0o600); err != nil {
		t.Fatal(err)
	}
	e.rt.Results = []*sandbox.CommandResult{{UpdatedCredentialFiles: map[string]string{target: refreshed}}}
	e.run(context.Background(), "--profile", "antigravity", "--write-back", "--", "-p", "hi")
	reqs := e.rt.Requests()
	if len(reqs) != 1 {
		t.Fatalf("runtime got %d requests, stderr: %s", len(reqs), e.stderr.String())
	}
	if got := reqs[0].CredentialFiles[target]; got != login {
		t.Errorf("injected files = %v, want the login at %s", reqs[0].CredentialFiles, target)
	}
	if got, _ := os.ReadFile(file); string(got) != refreshed {
		t.Errorf("write-back left the file it read as %q", got)
	}
}

// A login the CLI refreshes under the alias inside a session directory is written back to the
// host and does not stay in the directory.
func TestRun_AntigravityRefreshUnderTheNewNameInASession(t *testing.T) {
	const login, refreshed = `{"token":"first-value-1111"}`, `{"token":"rotated-value-2222"}`
	e := newEnv(t)
	file := filepath.Join(e.home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(login), 0o600); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(t.TempDir(), "session")
	alias := filepath.Join(session, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified")
	e.rt.OnRun = func(sandbox.CommandRequest) {
		if err := os.MkdirAll(filepath.Dir(alias), 0o755); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(alias, []byte(refreshed), 0o600); err != nil {
			t.Error(err)
		}
	}
	e.run(context.Background(), "--profile", "antigravity", "--session-dir", session, "--write-back", "--", "-p", "hi")
	if _, err := os.Stat(alias); !os.IsNotExist(err) {
		t.Errorf("the login is still in the session directory (err = %v), stderr: %s", err, e.stderr.String())
	}
	if got, _ := os.ReadFile(file); string(got) != refreshed {
		t.Errorf("host login = %q, want the refreshed one", got)
	}
}
