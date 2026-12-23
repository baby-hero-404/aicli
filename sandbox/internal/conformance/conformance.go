// Package conformance holds the behavior every sandbox.Runtime implementation must share, as a
// test suite driven only through the Runtime interface and sandbox.LayoutOf. Runtimes call Run
// from their own tests so that sandbox/docker and sandbox/host cannot drift apart.
package conformance

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"
)

// Options adapts the suite to the runtime under test.
type Options struct {
	// Prepare, if set, adjusts every request before it is run, for example to set
	// sandbox.CommandRequest.Profile for a runtime that gates on it.
	Prepare func(*sandbox.CommandRequest)
}

// Run executes the suite against rt. Commands are POSIX sh scripts, so the runtime's environment
// must provide sh.
func Run(t *testing.T, rt sandbox.Runtime, opts Options) {
	t.Helper()
	s := &suite{rt: rt, opts: opts}
	for _, c := range []struct {
		name string
		fn   func(*testing.T)
	}{
		{"exit code and output streams", s.exitCodeAndStreams},
		{"workspace is the working directory", s.workspaceIsCwd},
		{"work directory inside the workspace", s.workDir},
		{"state directory is readable outside the workspace", s.stateDir},
		{"stdin reaches the process and is closed", s.stdin},
		{"stdin can be a dialogue", s.stdinStream},
		{"no stdin means closed stdin", s.noStdin},
		{"process that traps SIGTERM is killed after the grace", s.trapKill},
		{"output past MaxOutputBytes fails the run", s.outputLimit},
		{"MaxCaptureBytes keeps head and tail, the log keeps everything", s.captureCap},
		{"repeated stdout lines are fine when stdout is structured", s.structuredStdout},
		{"cancelled context returns the partial output with the error", s.cancelPartial},
		{"log writer receives both streams", s.logWriter},
		{"stdout and stderr writers receive one stream each", s.separateStreams},
		{"environment reaches the process", s.environment},
		{"live output and log file", s.liveOutputAndLogFile},
		{"full log disk", s.fullLogDisk},
		{"credential files are written back when changed", s.credentialWriteBack},
		{"unchanged credential files are not reported", s.credentialUnchanged},
		{"session mount persists what the process writes", s.sessionMount},
		{"timeout", s.timeout},
		{"context cancel", s.cancel},
		{"idle process is killed", s.idleKill},
		{"repeating output is killed", s.loopKill},
		{"active process is not killed", s.activeNotKilled},
	} {
		t.Run(c.name, c.fn)
	}
}

type suite struct {
	rt   sandbox.Runtime
	opts Options
	n    int
}

// request returns a request for script with a fresh task ID and a workspace the sandbox user can
// write to, plus its layout.
func (s *suite) request(t *testing.T, script string) (sandbox.CommandRequest, sandbox.Layout) {
	t.Helper()
	s.n++
	ws := s.dir(t)
	req := sandbox.CommandRequest{
		TaskID: fmt.Sprintf("conf-%d-%d", os.Getpid(), s.n), Workspace: ws,
		Command: []string{"sh", "-c", script}, NetworkMode: sandbox.NetworkModeBridge,
	}
	if s.opts.Prepare != nil {
		s.opts.Prepare(&req)
	}
	layout, err := sandbox.LayoutOf(s.rt, req)
	if err != nil {
		t.Fatalf("LayoutOf: %v", err)
	}
	req.Env = map[string]string{"HOME": layout.Home}
	return req, layout
}

// dir returns an empty directory any user can write to (a container's user is not the test's),
// removed best-effort because a container may have created root-owned files in it.
func (s *suite) dir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "aicli-conformance-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func (s *suite) run(t *testing.T, req sandbox.CommandRequest) *sandbox.CommandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := s.rt.Run(ctx, req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return res
}

func (s *suite) exitCodeAndStreams(t *testing.T) {
	req, _ := s.request(t, `echo out; echo err >&2; exit 3`)
	res := s.run(t, req)
	if res.ExitCode != 3 || res.Stdout != "out" || res.Stderr != "err" || res.Killed {
		t.Errorf("result = %+v", res)
	}
}

func (s *suite) workspaceIsCwd(t *testing.T) {
	req, _ := s.request(t, `echo data > conformance.txt`)
	if res := s.run(t, req); res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}
	if b, err := os.ReadFile(filepath.Join(req.Workspace, "conformance.txt")); err != nil || string(b) != "data\n" {
		t.Errorf("workspace file = %q, %v", b, err)
	}
}

func (s *suite) environment(t *testing.T) {
	req, layout := s.request(t, `printf '%s|%s' "$FOO" "$HOME"`)
	req.Env["FOO"] = "bar"
	if res := s.run(t, req); res.Stdout != "bar|"+layout.Home {
		t.Errorf("stdout = %q, want %q", res.Stdout, "bar|"+layout.Home)
	}
}

func (s *suite) liveOutputAndLogFile(t *testing.T) {
	req, _ := s.request(t, `echo to-out; echo to-err >&2`)
	var live bytes.Buffer
	req.Output = &live
	req.LogFilePath = filepath.Join(s.dir(t), "logs", "run.log")
	s.run(t, req)
	if got := live.String(); !strings.Contains(got, "to-out") || strings.Contains(got, "to-err") {
		t.Errorf("Output received %q, want stdout only", got)
	}
	log, err := os.ReadFile(req.LogFilePath)
	if err != nil || !strings.Contains(string(log), "to-out") || !strings.Contains(string(log), "to-err") {
		t.Errorf("log file = %q, %v", log, err)
	}
	// It holds the raw output, so nobody else may read it.
	for path, want := range map[string]os.FileMode{req.LogFilePath: 0o600, filepath.Dir(req.LogFilePath): 0o700} {
		if info, err := os.Stat(path); err != nil {
			t.Error(err)
		} else if info.Mode().Perm() != want {
			t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), want)
		}
	}
}

// A full disk costs the log, not the output.
func (s *suite) fullLogDisk(t *testing.T) {
	const full = "/dev/full"
	if _, err := os.Stat(full); err != nil {
		t.Skip("no " + full)
	}
	req, _ := s.request(t, `echo one; sleep 1; echo two; echo err >&2`)
	req.LogFilePath = full
	if res := s.run(t, req); res.Stdout != "one\ntwo" || res.Stderr != "err" {
		t.Errorf("stdout = %q, stderr = %q, want all of the output", res.Stdout, res.Stderr)
	}
}

func (s *suite) credentialWriteBack(t *testing.T) {
	req, layout := s.request(t, `cat "$HOME/.conf/cred.json"; echo refreshed > "$HOME/.conf/cred.json"`)
	target := layout.Home + "/.conf/cred.json"
	req.CredentialFiles = map[string]string{target: "token-1"}
	res := s.run(t, req)
	if res.Stdout != "token-1" {
		t.Errorf("the process saw %q, want the credential content", res.Stdout)
	}
	if len(res.UpdatedCredentialFiles) != 1 || res.UpdatedCredentialFiles[target] != "refreshed\n" {
		t.Errorf("UpdatedCredentialFiles = %v", res.UpdatedCredentialFiles)
	}
}

func (s *suite) credentialUnchanged(t *testing.T) {
	req, layout := s.request(t, `cat "$HOME/.conf/cred.json" > /dev/null`)
	req.CredentialFiles = map[string]string{layout.Home + "/.conf/cred.json": "token-1"}
	if res := s.run(t, req); len(res.UpdatedCredentialFiles) != 0 {
		t.Errorf("UpdatedCredentialFiles = %v, want none", res.UpdatedCredentialFiles)
	}
}

func (s *suite) sessionMount(t *testing.T) {
	session := s.dir(t)
	req, layout := s.request(t, `echo kept > "$HOME/.state/f"`)
	req.SessionMounts = map[string]string{layout.Home + "/.state": session}
	if res := s.run(t, req); res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}
	if b, err := os.ReadFile(filepath.Join(session, "f")); err != nil || string(b) != "kept\n" {
		t.Errorf("session file = %q, %v", b, err)
	}
}

func (s *suite) timeout(t *testing.T) {
	req, _ := s.request(t, `sleep 60`)
	req.Timeout = 500 * time.Millisecond
	start := time.Now()
	_, err := s.rt.Run(context.Background(), req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("took %v", d)
	}
}

func (s *suite) cancel(t *testing.T) {
	req, _ := s.request(t, `sleep 60`)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	if _, err := s.rt.Run(ctx, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func (s *suite) expectKilled(t *testing.T, res *sandbox.CommandResult, reason string) {
	t.Helper()
	if !res.Killed || res.KillReason != reason || (res.ExitCode != 137 && res.ExitCode != 143) {
		t.Errorf("Killed = %v reason = %q exit = %d, want killed by %q with exit 137 (SIGKILL) or 143 (SIGTERM)", res.Killed, res.KillReason, res.ExitCode, reason)
	}
}

func (s *suite) idleKill(t *testing.T) {
	req, _ := s.request(t, `echo started; sleep 60`)
	req.IdleTimeout = time.Second
	s.expectKilled(t, s.run(t, req), sandbox.KillReasonIdleTimeout)
}

func (s *suite) loopKill(t *testing.T) {
	req, _ := s.request(t, `i=0; while [ $i -lt 40 ]; do echo same line; i=$((i+1)); done; sleep 60`)
	s.expectKilled(t, s.run(t, req), sandbox.KillReasonLoopDetected)
}

func (s *suite) activeNotKilled(t *testing.T) {
	req, _ := s.request(t, `for i in 1 2 3 4 5 6 7 8; do echo "line $i"; sleep 0.5; done`)
	req.IdleTimeout = 2 * time.Second
	if res := s.run(t, req); res.Killed || res.ExitCode != 0 {
		t.Errorf("result = %+v", res)
	}
}

func (s *suite) workDir(t *testing.T) {
	req, layout := s.request(t, `basename "$(pwd)"`)
	if err := os.Mkdir(filepath.Join(req.Workspace, "sub"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(req.Workspace, "sub"), 0o777); err != nil {
		t.Fatal(err)
	}
	req.WorkDir = layout.Workspace + "/sub"
	if res := s.run(t, req); res.ExitCode != 0 || res.Stdout != "sub" {
		t.Errorf("result = %+v", res)
	}
}

func (s *suite) stateDir(t *testing.T) {
	state := s.dir(t)
	if err := os.WriteFile(filepath.Join(state, "prompt.md"), []byte("from the state dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	req, layout := s.request(t, "")
	if layout.State == "" {
		t.Skip("runtime has no state directory")
	}
	req.StateDir = state
	req.Command = []string{"sh", "-c", `cat "$1/prompt.md"; echo; ls -A /workspace | wc -l`, "sh", layout.State}
	res := s.run(t, req)
	if res.ExitCode != 0 || res.Stdout != "from the state dir\n0" {
		t.Errorf("result = %+v", res)
	}
	if entries, err := os.ReadDir(req.Workspace); err != nil || len(entries) != 0 {
		t.Errorf("the workspace was touched: %v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(state, "prompt.md")); err != nil {
		t.Errorf("the run removed the caller's state directory content: %v", err)
	}
}

func (s *suite) stdin(t *testing.T) {
	small := "line one\n--flag $(touch /tmp/pwn)\nno trailing newline"
	req, _ := s.request(t, `cat`)
	req.Stdin = []byte(small)
	if res := s.run(t, req); res.ExitCode != 0 || res.Stdout != small {
		t.Errorf("small stdin: %+v", res)
	}
	big := strings.Repeat("0123456789abcdef", 64*1024) // 1 MiB, far above a pipe buffer
	req, _ = s.request(t, `wc -c`)
	req.Stdin = []byte(big)
	if res := s.run(t, req); res.ExitCode != 0 || strings.TrimSpace(res.Stdout) != fmt.Sprint(len(big)) {
		t.Errorf("large stdin: %+v", res)
	}
	req, _ = s.request(t, `cat >/dev/null; echo read-eof`)
	req.Stdin = []byte("x")
	if res := s.run(t, req); res.ExitCode != 0 || res.Stdout != "read-eof" {
		t.Errorf("stdin must reach EOF so the process can finish: %+v", res)
	}
}

func (s *suite) stdinStream(t *testing.T) {
	// A dialogue: the second line is only sent once the first was answered.
	pr, pw := io.Pipe()
	defer pr.Close()
	req, _ := s.request(t, `while read -r l; do echo "got $l"; done; echo eof`)
	req.StdinStream = pr
	answers, out := io.Pipe()
	req.Output = out
	go func() {
		sc := bufio.NewScanner(answers)
		_, _ = io.WriteString(pw, "one\n")
		for sc.Scan() {
			switch sc.Text() {
			case "got one":
				_, _ = io.WriteString(pw, "two\n")
			case "got two":
				_ = pw.Close()
			}
		}
	}()
	res := s.run(t, req)
	_ = out.Close()
	if res.ExitCode != 0 || res.Stdout != "got one\ngot two\neof" {
		t.Errorf("dialogue: %+v", res)
	}

	// A command that ends by itself does not wait for a reader that is still open.
	open, w := io.Pipe()
	defer w.Close()
	defer open.Close()
	req, _ = s.request(t, `echo done`)
	req.StdinStream = open
	if res := s.run(t, req); res.ExitCode != 0 || res.Stdout != "done" {
		t.Errorf("open stream: %+v", res)
	}
}

func (s *suite) noStdin(t *testing.T) {
	req, _ := s.request(t, `cat; echo done`)
	if res := s.run(t, req); res.ExitCode != 0 || res.Stdout != "done" {
		t.Errorf("a request without Stdin must give the process an empty, closed stdin: %+v", res)
	}
}

func (s *suite) trapKill(t *testing.T) {
	req, _ := s.request(t, `trap '' TERM; echo ready; sleep 60 & wait`)
	req.IdleTimeout = time.Second
	req.KillGrace = time.Second
	start := time.Now()
	res := s.run(t, req)
	if !res.Killed || res.KillReason != sandbox.KillReasonIdleTimeout || res.ExitCode != 137 {
		t.Errorf("result = %+v, want killed by SIGKILL after the grace", res)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("took %v", took)
	}
}

func (s *suite) outputLimit(t *testing.T) {
	const limit = 1 << 20
	req, _ := s.request(t, `head -c 2097152 /dev/zero | tr '\0' 'a'; sleep 30`)
	req.MaxOutputBytes = limit
	req.KillGrace = time.Second
	res := s.run(t, req)
	if !res.OutputLimitExceeded || !res.Killed || res.KillReason != sandbox.KillReasonOutputLimit {
		t.Errorf("result = killed %v reason %q exceeded %v, want the output limit to kill it", res.Killed, res.KillReason, res.OutputLimitExceeded)
	}
	// Exactly at the limit is fine.
	req, _ = s.request(t, `head -c 1048576 /dev/zero | tr '\0' 'a'`)
	req.MaxOutputBytes = limit
	if res := s.run(t, req); res.ExitCode != 0 || res.OutputLimitExceeded || len(res.Stdout) != limit {
		t.Errorf("at the limit: exit %d exceeded %v len %d", res.ExitCode, res.OutputLimitExceeded, len(res.Stdout))
	}
	// stderr has its own budget.
	req, _ = s.request(t, `head -c 1048577 /dev/zero | tr '\0' 'b' >&2; sleep 30`)
	req.MaxOutputBytes = limit
	req.KillGrace = time.Second
	if res := s.run(t, req); !res.OutputLimitExceeded {
		t.Errorf("stderr past the limit not detected: %+v", res)
	}
}

func (s *suite) captureCap(t *testing.T) {
	req, _ := s.request(t, `echo first; head -c 300000 /dev/zero | tr '\0' 'm'; echo; echo last`)
	req.MaxCaptureBytes = 4096
	logPath := filepath.Join(s.dir(t), "run.log")
	req.LogFilePath = logPath
	res := s.run(t, req)
	if !res.OutputTruncated || res.ExitCode != 0 || len(res.Stdout) > 4096+100 ||
		!strings.HasPrefix(res.Stdout, "first") || !strings.HasSuffix(res.Stdout, "last") || !strings.Contains(res.Stdout, "bytes omitted") {
		t.Errorf("truncated=%v exit=%d len=%d head=%.10q", res.OutputTruncated, res.ExitCode, len(res.Stdout), res.Stdout)
	}
	if b, err := os.ReadFile(logPath); err != nil || len(b) < 300000 {
		t.Errorf("log file has %d bytes, %v; want everything", len(b), err)
	}
}

func (s *suite) structuredStdout(t *testing.T) {
	script := `i=0; while [ $i -lt 40 ]; do echo '{"type":"progress"}'; i=$((i+1)); done; echo done`
	req, _ := s.request(t, script)
	req.StructuredStdout = true
	if res := s.run(t, req); res.Killed || res.ExitCode != 0 || !strings.HasSuffix(res.Stdout, "done") {
		t.Errorf("a structured stream was killed as a loop: %+v", res)
	}
	// Without the flag the same output is a loop.
	req, _ = s.request(t, script+`; sleep 30`)
	if res := s.run(t, req); !res.Killed || res.KillReason != sandbox.KillReasonLoopDetected {
		t.Errorf("an unstructured repeat must still be a loop: %+v", res)
	}
	// stderr is still watched.
	req, _ = s.request(t, `i=0; while [ $i -lt 40 ]; do echo oops >&2; i=$((i+1)); done; sleep 30`)
	req.StructuredStdout = true
	if res := s.run(t, req); !res.Killed || res.KillReason != sandbox.KillReasonLoopDetected {
		t.Errorf("stderr loop was not detected: %+v", res)
	}
}

func (s *suite) cancelPartial(t *testing.T) {
	req, _ := s.request(t, `echo partial; sleep 60`)
	req.KillGrace = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(1500 * time.Millisecond); cancel() }()
	res, err := s.rt.Run(ctx, req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res == nil || !strings.Contains(res.Stdout, "partial") {
		t.Errorf("result = %+v, want the output seen so far", res)
	}
}

func (s *suite) logWriter(t *testing.T) {
	req, _ := s.request(t, `echo out-line; echo err-line >&2`)
	var buf bytes.Buffer
	req.LogWriter = &buf
	res := s.run(t, req)
	got := buf.String()
	if res.ExitCode != 0 || !strings.Contains(got, "out-line") || !strings.Contains(got, "err-line") {
		t.Errorf("log writer got %q (exit %d)", got, res.ExitCode)
	}
}

func (s *suite) separateStreams(t *testing.T) {
	req, _ := s.request(t, `echo out-line; echo err-line >&2`)
	var o, e bytes.Buffer
	req.StdoutLog, req.StderrLog = &o, &e
	res := s.run(t, req)
	if res.ExitCode != 0 || !strings.Contains(o.String(), "out-line") || strings.Contains(o.String(), "err-line") ||
		!strings.Contains(e.String(), "err-line") || strings.Contains(e.String(), "out-line") {
		t.Errorf("stdout log %q, stderr log %q (exit %d)", o.String(), e.String(), res.ExitCode)
	}
	if res.NetworkMode == "" {
		t.Error("the result does not report the network mode the command ran with")
	}
}
