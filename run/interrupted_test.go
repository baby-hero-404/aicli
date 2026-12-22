package run

import (
	"context"
	"errors"
	"testing"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// A login the CLI refreshed before the run was cut short must reach the caller: the token it
// replaced may be spent.
func TestInterruptedRunReturnsTheRefreshedLogin(t *testing.T) {
	const file = ".codex/auth.json"
	tests := []struct {
		name string
		err  error
		// kind is OneShot's answer; asErr says that OneShot also returns the error.
		kind  ErrorKind
		asErr bool
	}{
		{"cancelled", context.Canceled, ErrorKindTimeout, true},
		{"timed out", context.DeadlineExceeded, ErrorKindTimeout, false},
		{"daemon lost", errors.New("connection reset"), ErrorKindError, true},
		{"not stopped", errors.Join(context.DeadlineExceeded, sandbox.ErrNotStopped), ErrorKindError, true},
	}
	newRunner := func(err error) *Runner {
		p, _ := profileset.Lookup("openai_codex_notools")
		version := &sandbox.CommandResult{Stdout: "codex-cli " + p.PinnedVersion}
		rt := &interruptedRuntime{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{version}}, err: err}
		return &Runner{Runtime: rt}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			login := map[string]string{file: "old"}
			res, err := newRunner(tt.err).Run(context.Background(), Request{
				Profile: "openai_codex", Command: "codex", Args: []string{"exec", "-"}, Prompt: "p", PromptViaStdin: true,
				Workspace: t.TempDir(), CredentialFiles: login,
			})
			if !errors.Is(err, tt.err) && !errors.Is(err, sandbox.ErrNotStopped) {
				t.Fatalf("Run err = %v", err)
			}
			if res == nil || res.Success || res.UpdatedCredentialFiles[file] != "refreshed" {
				t.Errorf("Run = %+v, want the refreshed login", res)
			}
			one, err := newRunner(tt.err).OneShot(context.Background(), OneShotRequest{Profile: "openai_codex_notools", Prompt: "p", CredentialFiles: login})
			if (err != nil) != tt.asErr {
				t.Errorf("OneShot err = %v, want an error: %v", err, tt.asErr)
			}
			if one == nil || one.ErrorKind != tt.kind || one.UpdatedCredentialFiles[file] != "refreshed" {
				t.Errorf("OneShot = %+v, want %s with the refreshed login", one, tt.kind)
			}
		})
	}
}

// interruptedRuntime fails every run that got a login, after the CLI refreshed it.
type interruptedRuntime struct {
	*sandboxmock.Runtime
	err error
}

func (r *interruptedRuntime) Run(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	if len(req.CredentialFiles) == 0 {
		return r.Runtime.Run(ctx, req)
	}
	updated := map[string]string{}
	for target := range req.CredentialFiles {
		updated[target] = "refreshed"
	}
	return &sandbox.CommandResult{ExitCode: 137, UpdatedCredentialFiles: updated}, r.err
}
