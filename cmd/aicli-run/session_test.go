package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
)

const (
	stateMount = "/home/agent/.codex"
	stateFile  = "sessions/rollout.jsonl"
)

// stageLikeDocker does what sandbox/docker does when a credential file lies under a session
// mount: it writes the login into the host session directory.
func stageLikeDocker(t *testing.T, req sandbox.CommandRequest) string {
	t.Helper()
	host := req.SessionMounts[stateMount]
	if host == "" {
		t.Fatalf("no session mount for %s: %v", stateMount, req.SessionMounts)
	}
	if err := os.WriteFile(filepath.Join(host, "auth.json"), []byte(req.CredentialFiles[containerCred]), 0o666); err != nil {
		t.Fatal(err)
	}
	return host
}

func (e *env) sessionDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "session")
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestSession_NotSetChangesNothing(t *testing.T) {
	e := newEnv(t)
	if code := e.run(context.Background(), "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	req := e.rt.Requests()[0]
	if len(req.SessionMounts) != 0 {
		t.Errorf("SessionMounts = %v, want none", req.SessionMounts)
	}
	b, _ := os.ReadFile(filepath.Join(e.out, resultName))
	if strings.Contains(string(b), "session_dir") {
		t.Errorf("run.json mentions session_dir: %s", b)
	}
}

func TestSession_StateSurvivesIntoNextRun(t *testing.T) {
	e := newEnv(t)
	dir := e.sessionDir(t)
	first := true
	var seen bool
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		host := stageLikeDocker(t, req)
		marker := filepath.Join(host, stateFile)
		if first {
			if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(marker, []byte("turn 1"), 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		b, _ := os.ReadFile(marker)
		seen = string(b) == "turn 1"
	}
	for i := 0; i < 2; i++ {
		if code := e.run(context.Background(), "--session-dir", dir, "--", "exec", "-"); code != exitOK {
			t.Fatalf("run %d: exit = %d, stderr: %s", i+1, code, e.stderr.String())
		}
		first = false
	}
	if !seen {
		t.Error("the second run did not see the state the first run wrote")
	}
	if r := e.result(t); r.SessionDir != dir {
		t.Errorf("session_dir = %q, want %q", r.SessionDir, dir)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("session directory = %v, %v; want mode 0700", st, err)
	}
}

func TestSession_LoginNeverStaysInDirectory(t *testing.T) {
	tests := []struct {
		name  string
		setup func(e *env)
		want  int
	}{
		{"success", func(e *env) {}, exitOK},
		{"failed run", func(e *env) { e.rt.Results = []*sandbox.CommandResult{{ExitCode: 3, Stderr: "boom"}} }, exitRunFail},
		{"runtime error", func(e *env) { e.rt.Err = errors.New("container killed") }, exitRunFail},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			dir := e.sessionDir(t)
			tc.setup(e)
			e.rt.OnRun = func(req sandbox.CommandRequest) {
				host := stageLikeDocker(t, req)
				_ = os.WriteFile(filepath.Join(host, "keep.txt"), []byte("state"), 0o600)
			}
			if code := e.run(context.Background(), "--session-dir", dir, "--", "exec", "-"); code != tc.want {
				t.Fatalf("exit = %d, want %d, stderr: %s", code, tc.want, e.stderr.String())
			}
			if exists(filepath.Join(dir, ".codex", "auth.json")) {
				t.Error("the login stayed in the session directory")
			}
			if !exists(filepath.Join(dir, ".codex", "keep.txt")) {
				t.Error("other session state was removed")
			}
		})
	}
}

func TestSession_LoginRemovedWhenInterrupted(t *testing.T) {
	e := newEnv(t)
	dir := e.sessionDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.rt.OnRun = func(req sandbox.CommandRequest) { stageLikeDocker(t, req); cancel() }
	e.rt.Err = context.Canceled
	if code := e.run(ctx, "--session-dir", dir, "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d", code)
	}
	if exists(filepath.Join(dir, ".codex", "auth.json")) {
		t.Error("the login stayed in the session directory after an interrupt")
	}
}

func TestSession_WriteBackStillSeesRefreshedLogin(t *testing.T) {
	const refreshed = `{"tokens":{"refresh_token":"rotated-value-9999"}}`
	e := newEnv(t)
	dir := e.sessionDir(t)
	e.rt.Results = []*sandbox.CommandResult{{UpdatedCredentialFiles: map[string]string{containerCred: refreshed}}}
	e.rt.OnRun = func(req sandbox.CommandRequest) { stageLikeDocker(t, req) }
	if code := e.run(context.Background(), "--session-dir", dir, "--write-back", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d, stderr: %s", code, e.stderr.String())
	}
	if got, _ := os.ReadFile(e.loginPath()); string(got) != refreshed {
		t.Errorf("host file = %q, want the refreshed login", got)
	}
	if r := e.result(t); r.WroteBack != writeBackWritten {
		t.Errorf("wrote_back = %q", r.WroteBack)
	}
	if exists(filepath.Join(dir, ".codex", "auth.json")) {
		t.Error("the login stayed in the session directory")
	}
}

func TestSession_LeftoverLoginRemovedBeforeRun(t *testing.T) {
	e := newEnv(t)
	dir := e.sessionDir(t)
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".codex", "auth.json"), []byte("old-token-value"), 0o666); err != nil {
		t.Fatal(err)
	}
	var presentAtStart bool
	e.rt.OnRun = func(sandbox.CommandRequest) { presentAtStart = exists(filepath.Join(dir, ".codex", "auth.json")) }
	if code := e.run(context.Background(), "--session-dir", dir, "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d, stderr: %s", code, e.stderr.String())
	}
	if presentAtStart {
		t.Error("the leftover login was still there when the container started")
	}
}

func TestSession_LeftoverThatCannotBeRemovedStopsBeforeContainer(t *testing.T) {
	e := newEnv(t)
	dir := e.sessionDir(t)
	// A non-empty directory in place of the file cannot be removed by Remove.
	if err := os.MkdirAll(filepath.Join(dir, ".codex", "auth.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".codex", "auth.json", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := e.run(context.Background(), "--session-dir", dir, "--", "exec", "-"); code != exitUsageErr {
		t.Fatalf("exit = %d, want %d", code, exitUsageErr)
	}
	if len(e.rt.Requests()) != 0 {
		t.Error("a container was requested")
	}
}

func TestSession_CleanupFailureIsReported(t *testing.T) {
	e := newEnv(t)
	dir := e.sessionDir(t)
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		host := req.SessionMounts[stateMount]
		p := filepath.Join(host, "auth.json")
		_ = os.MkdirAll(p, 0o700)
		_ = os.WriteFile(filepath.Join(p, "x"), nil, 0o600)
	}
	if code := e.run(context.Background(), "--session-dir", dir, "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d, want %d", code, exitRunFail)
	}
	if !strings.Contains(e.stderr.String(), "may still be in the session directory") {
		t.Errorf("stderr = %q", e.stderr.String())
	}
}

func TestSession_UnsafeDirectoryCreatesNoContainer(t *testing.T) {
	tests := []struct {
		name string
		dir  func(e *env, t *testing.T) string
		want string
	}{
		{"relative", func(*env, *testing.T) string { return "rel/dir" }, "absolute"},
		{"symlink", func(_ *env, t *testing.T) string {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(t.TempDir(), link); err != nil {
				t.Fatal(err)
			}
			return link
		}, "symbolic link"},
		{"regular file", func(_ *env, t *testing.T) string {
			f := filepath.Join(t.TempDir(), "f")
			if err := os.WriteFile(f, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return f
		}, "not a directory"},
		{"the workspace", func(e *env, _ *testing.T) string { return e.workspace }, "must not be the workspace"},
		{"inside the workspace", func(e *env, _ *testing.T) string { return filepath.Join(e.workspace, "state") }, "inside it"},
		{"contains the workspace", func(e *env, _ *testing.T) string { return filepath.Dir(e.workspace) }, "contain it"},
		{"parent link into the workspace", func(e *env, t *testing.T) string {
			link := filepath.Join(t.TempDir(), "via")
			if err := os.Symlink(e.workspace, link); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(link, "state")
		}, "must not be the workspace"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if code := e.run(context.Background(), "--session-dir", tc.dir(e, t), "--", "exec", "-"); code != exitUsageErr {
				t.Fatalf("exit = %d, want %d", code, exitUsageErr)
			}
			if !strings.Contains(e.stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want it to contain %q", e.stderr.String(), tc.want)
			}
			if len(e.rt.Requests()) != 0 {
				t.Error("a container was requested")
			}
			if exists(filepath.Join(e.workspace, "state")) {
				t.Error("a directory was left inside the workspace")
			}
		})
	}
}

func TestSession_ResultNeverHoldsSessionContent(t *testing.T) {
	e := newEnv(t)
	dir := e.sessionDir(t)
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		host := stageLikeDocker(t, req)
		_ = os.WriteFile(filepath.Join(host, "note.txt"), []byte("session-secret-content"), 0o600)
	}
	if code := e.run(context.Background(), "--session-dir", dir, "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if got := e.outputs(t); strings.Contains(got, "session-secret-content") || strings.Contains(got, refreshValue) {
		t.Errorf("session or login content reached an output:\n%s", got)
	}
}
