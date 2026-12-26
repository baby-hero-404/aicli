package run

import (
	"context"
	"errors"
	"fmt"

	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// request describes the run to the runtime. It checks the CLI's version first, where one is asked for: no
// other version may get the prompt.
func (r *Runner) request(ctx context.Context, c *call) (sandbox.CommandRequest, error) {
	mounts, env, err := sessionLayout(c.req, c.layout, c.reg)
	if err != nil {
		return sandbox.CommandRequest{}, err
	}
	if len(c.req.ContextFiles) > 0 {
		env["AICLI_CONTEXT_DIR"] = c.layout.State + "/context"
	}
	for _, want := range []string{c.prof.PinnedVersion, c.req.CLIVersion} {
		if c.registered != "" && want != "" {
			if err := r.verifyVersion(ctx, c.req, c.registered, want, c.adapter, c.layout); err != nil {
				return sandbox.CommandRequest{}, err
			}
		}
	}
	timeout := c.req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	creds := credentialTargets(c.layout.Home, c.req.CredentialFiles)
	collectDir := ""
	if c.prof.ImageDir != "" {
		collectDir = c.layout.Home + "/" + c.prof.ImageDir
	}
	return sandbox.CommandRequest{
		TaskID: c.req.TaskID, LeaseID: c.req.LeaseID, Workspace: c.req.Workspace, Image: c.req.Image,
		Command: c.command, Stdin: c.stdin, StateDir: c.hostState, Env: env, NetworkMode: c.req.NetworkMode,
		Timeout: timeout, IdleTimeout: c.req.IdleTimeout, CredentialFiles: creds,
		SessionMounts: mounts, ReadOnlyMounts: c.req.ReadOnlyMounts, LogsHostDir: c.req.LogsHostDir, LogWriter: c.req.LogWriter,
		StdoutLog: c.req.StdoutLog, StderrLog: c.req.StderrLog,
		ToolVersions: c.req.ToolVersions, Profile: c.registered, WorkDir: c.workDir,
		CredentialEnv: c.req.CredentialEnv, CredentialProfile: c.req.Profile, MaxOutputBytes: c.req.MaxOutputBytes,
		MaxCaptureBytes: captureLimit(c.req.MaxCaptureBytes), StructuredStdout: c.sink != nil, CollectDir: collectDir,
	}, nil
}

// execute runs the command and reconciles the login files: what the CLI refreshed is in the returned
// result, and no staged login stays behind, except one that a lease holder still has to take (heldForLease).
// All of that happens whatever the outcome is. overlong counts the lines that were too long to decode.
func (r *Runner) execute(ctx context.Context, c *call, sreq sandbox.CommandRequest) (out *sandbox.CommandResult, overlong int, err error) {
	var lines *stream.LineWriter
	if c.sink != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		c.sink.onMismatch = cancel
		lines = stream.NewLineWriter(0, c.sink.line)
		sreq.Output = lines
	}
	out, err = r.Runtime.Run(ctx, sreq)
	out, aerr := adoptLoginAliases(c.req.SessionDir, c.layout.Home, stagedAliases(c.named.CredentialAliases, c.req.CredentialFiles), sreq.CredentialFiles, out)
	err = errors.Join(err, aerr)
	// The runtime stages a login into the session mount and does not remove it; whatever the
	// run's outcome, the token must not stay in a directory the caller keeps between turns. Only a
	// file that may be the one copy of a login, or still in use, waits for the lease holder's Discard.
	if !r.heldForLease(c.req, out, err) {
		if cerr := removeStagedLogins(c.req.SessionDir, c.req.CredentialFiles); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}
	if c.sink != nil {
		lines.Flush()
		c.sink.flushText()
		overlong = lines.Dropped()
	}
	return out, overlong, err
}

// stopReason says why a command was stopped that the runtime returned out and err for.
func stopReason(out *sandbox.CommandResult, err error) string {
	switch {
	case out.KillReason != "":
		return out.KillReason
	case errors.Is(err, context.DeadlineExceeded):
		return sandbox.KillReasonDeadline
	case errors.Is(err, context.Canceled):
		return sandbox.KillReasonCancelled
	}
	return ""
}

// notStopped returns err only when it says that the command may still be running.
func notStopped(err error) error {
	if errors.Is(err, sandbox.ErrNotStopped) {
		return fmt.Errorf("run: %w", err)
	}
	return nil
}

// captureLimit resolves Request.MaxCaptureBytes: zero is the default, negative is unbounded.
func captureLimit(v int64) int64 {
	switch {
	case v == 0:
		return DefaultMaxCaptureBytes
	case v < 0:
		return 0
	}
	return v
}
