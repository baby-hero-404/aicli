package docker

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"
)

// What a CLI prints when it is told to stop, often why or where it was, is part of the output of a run
// that hit its time limit or was cancelled.
func TestRuntime_KeepsOutputPrintedOnStop(t *testing.T) {
	requireDockerTests(t)
	rt, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		run  func(sandbox.CommandRequest) (*sandbox.CommandResult, error)
		want error
	}{
		{"time limit", func(req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
			req.Timeout = 3 * time.Second
			return rt.Run(context.Background(), req)
		}, context.DeadlineExceeded},
		{"cancelled", func(req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
			ctx, cancel := context.WithCancel(context.Background())
			defer time.AfterFunc(3*time.Second, cancel).Stop()
			return rt.Run(ctx, req)
		}, context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			res, err := tt.run(sandbox.CommandRequest{
				Command:   []string{"bash", "-c", `trap 'echo stopping; echo why >&2; exit 0' TERM; echo working; sleep 60 & wait`},
				StdoutLog: &log,
			})
			if !errors.Is(err, tt.want) || res == nil {
				t.Fatalf("result = %+v, err = %v, want %v beside a result", res, err, tt.want)
			}
			if res.Stdout != "working\nstopping" || res.Stderr != "why" {
				t.Errorf("stdout = %q, stderr = %q", res.Stdout, res.Stderr)
			}
			if !strings.Contains(log.String(), "stopping") {
				t.Errorf("stdout log = %q", log.String())
			}
		})
	}
}

// With ReadonlyRootfs nothing of the image can be changed, while HOME, /tmp, the workspace and a login
// under HOME stay writable, and programs in HOME and /tmp can run.
func TestRuntime_ReadonlyRootfs(t *testing.T) {
	requireDockerTests(t)
	cfg := testConfig()
	cfg.ReadonlyRootfs = true
	rt, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, err := rt.Run(context.Background(), sandbox.CommandRequest{
		Workspace: t.TempDir(),
		Command: []string{"bash", "-c", `
for d in /usr/local /etc /var/tmp /opt; do touch $d/x 2>/dev/null && echo "$d is writable"; done
for d in "$HOME" /tmp /workspace; do printf '#!/bin/sh\necho ran\n' > $d/p && chmod +x $d/p && $d/p; done
cat ~/.tool/login; echo new > ~/.tool/login
for c in claude codex agy; do $c --version >/dev/null 2>&1 || echo "$c failed"; done`},
		CredentialFiles: map[string]string{sandbox.HomeDir + "/.tool/login": "old\n"},
		Timeout:         60 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "ran\nran\nran\nold" {
		t.Errorf("stdout = %q, stderr = %q", res.Stdout, res.Stderr)
	}
	if got := res.UpdatedCredentialFiles[sandbox.HomeDir+"/.tool/login"]; got != "new\n" {
		t.Errorf("login = %q", got)
	}
}
