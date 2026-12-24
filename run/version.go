package run

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/sandbox"
)

// ErrVersionMismatch means a profile pins a CLI version and the binary that would run does not
// report it, or its version could not be determined. It is returned before the prompt is sent.
var ErrVersionMismatch = errors.New("run: CLI version does not match the profile's pinned version")

// versionProbeTimeout and versionProbeMaxOutput bound the `--version` run.
const (
	versionProbeTimeout   = 30 * time.Second
	versionProbeMaxOutput = 64 << 10
)

// verifyVersion checks, before anything is sent, that the CLI is the version want (see probeVersion).
func (r *Runner) verifyVersion(ctx context.Context, req Request, ref, want string, adapter cli.Adapter, layout sandbox.Layout) error {
	probe := versionProbe(req, ref, layout)
	got, err := r.probeVersion(ctx, probe, ref, adapter)
	switch {
	case errors.Is(err, errNoVersion):
		return fmt.Errorf("%w: %w", ErrVersionMismatch, err)
	case err != nil:
		return err
	}
	if got != want {
		return fmt.Errorf("%w: profile %q needs version %s, %q reports %s", ErrVersionMismatch, ref, want, req.Command, got)
	}
	return nil
}

// errNoVersion means that `<cli> --version` ran and did not tell a version.
var errNoVersion = errors.New("run: the CLI did not report its version")

func versionProbe(req Request, ref string, layout sandbox.Layout) sandbox.CommandRequest {
	return sandbox.CommandRequest{
		TaskID: req.TaskID, Workspace: req.Workspace, Image: req.Image, NetworkMode: req.NetworkMode,
		Command: []string{req.Command, "--version"}, Env: map[string]string{"CI": "1", "HOME": layout.Home},
		Timeout: versionProbeTimeout, ToolVersions: req.ToolVersions, Profile: ref,
		InternalProbe: true, MaxOutputBytes: versionProbeMaxOutput,
	}
}

// probeVersion runs `<command> --version` through the runtime (an internal probe, so health tracking
// ignores it) and parses the answer with the adapter. A runtime that can name the binary
// (sandbox.BinaryResolver) gets the answer cached per binary identity; any other runtime is probed
// every time.
func (r *Runner) probeVersion(ctx context.Context, probe sandbox.CommandRequest, ref string, adapter cli.Adapter) (string, error) {
	command := probe.Command[0]
	key := ""
	if rr, ok := r.Runtime.(sandbox.BinaryResolver); ok {
		if id, err := rr.BinaryIdentity(ctx, probe, command); err == nil && id != "" {
			key = ref + "|" + id
		}
	}
	if key != "" {
		r.verMu.Lock()
		got, cached := r.verified[key]
		r.verMu.Unlock()
		if cached {
			return got, nil
		}
	}
	res, err := r.Runtime.Run(ctx, probe)
	if err != nil {
		return "", fmt.Errorf("run: version probe of %q: %w", command, err)
	}
	if res.ExitCode != 0 || res.Killed || res.OutputLimitExceeded {
		return "", fmt.Errorf("%w: %q --version exited %d", errNoVersion, command, res.ExitCode)
	}
	v, ok := adapter.ParseVersion([]byte(joinOutput(res.Stdout, res.Stderr)))
	if !ok {
		return "", fmt.Errorf("%w: no version in the output of %q --version", errNoVersion, command)
	}
	if key != "" {
		r.verMu.Lock()
		if r.verified == nil {
			r.verified = map[string]string{}
		}
		r.verified[key] = v
		r.verMu.Unlock()
	}
	return v, nil
}
