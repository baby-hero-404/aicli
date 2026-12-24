package run

import (
	"context"
	"fmt"
	"strings"

	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/sandbox"
)

// CheckResult is what Check found out about a login.
type CheckResult struct {
	// Warning is non-empty when the check could not be strict (no auth check configured).
	Warning string
	// Checked is true when an auth check command ran and exited 0.
	Checked bool
	// ExitCode is the auth check's exit status.
	ExitCode int
	// AuthInvalid means the check's output says "not authenticated"; AuthInvalidConfirmed that it
	// matched a vendor-specific signature, so the login is dead and not just doubtful. A check
	// that exited non-zero (Checked is false) sets both only for such a signature.
	AuthInvalid, AuthInvalidConfirmed bool
	// UpdatedCredentialFiles holds login files the check rewrote (a refreshed token), keyed by
	// path relative to HOME. Keep them or the next run replays a stale one.
	UpdatedCredentialFiles map[string]string
}

// OK reports whether the login passed: the check ran, exited 0 and did not report a logout.
func (c *CheckResult) OK() bool { return c.Checked && !c.AuthInvalid }

// Preflight verifies that the CLI binary exists in the sandbox and, when AuthCheckCommand is set,
// that the login is valid. A non-empty warning means the check could not be strict (no
// auth check configured); err is non-nil when the run should not proceed.
func (r *Runner) Preflight(ctx context.Context, req Request) (warning string, err error) {
	res, err := r.Check(ctx, req)
	if err != nil {
		return "", err
	}
	switch {
	case res.Warning != "":
		return res.Warning, nil
	case res.Checked && res.AuthInvalid:
		return "", fmt.Errorf("run: auth check reports not authenticated")
	case !res.Checked && res.ExitCode != 0:
		return "", fmt.Errorf("run: auth check exited %d", res.ExitCode)
	}
	return "", nil
}

// Check is Preflight with the details: it reports how the login check ended instead of turning
// it into an error. err is set only when the check could not run (an invalid request, a sandbox
// failure, a missing binary). Request.CredentialEnv is passed to the auth check like in Run.
func (r *Runner) Check(ctx context.Context, req Request) (*CheckResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("%w: command is required", ErrInvalidRequest)
	}
	layout, err := r.layout(req)
	if err != nil {
		return nil, err
	}
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	if err := checkCredentialEnv(reg, req); err != nil {
		return nil, err
	}
	mounts, env, err := sessionLayout(req, layout, reg)
	if err != nil {
		return nil, err
	}
	creds := credentialTargets(layout.Home, req.CredentialFiles)
	base := sandbox.CommandRequest{
		TaskID: req.TaskID, LeaseID: req.LeaseID, Workspace: req.Workspace, Image: req.Image,
		NetworkMode: req.NetworkMode, Timeout: preflightTimeout, CredentialFiles: creds,
		SessionMounts: mounts, ToolVersions: req.ToolVersions, Profile: registryPreflight(req),
		CredentialEnv: req.CredentialEnv, CredentialProfile: req.Profile,
	}

	check := base
	check.Command = []string{"bash", "-lc", "command -v " + shellQuote(req.Command) + " >/dev/null 2>&1"}
	check.Env = map[string]string{"CI": "1", "HOME": layout.Home}
	res, err := r.Runtime.Run(ctx, check)
	if err != nil {
		return nil, fmt.Errorf("run: preflight failed to run: %w", err)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("run: command %q not found in sandbox", req.Command)
	}

	if strings.TrimSpace(req.AuthCheckCommand) == "" {
		if len(req.Env) == 0 {
			return &CheckResult{Warning: "no auth check command and no env configured: authentication is not verified, so a stale token fails mid-run instead of at preflight"}, nil
		}
		return &CheckResult{}, nil
	}

	auth := base
	auth.Command = []string{"bash", "-lc", req.AuthCheckCommand}
	auth.Env = env
	authRes, err := r.Runtime.Run(ctx, auth)
	if err != nil {
		if files := refreshedLogin(layout.Home, authRes); len(files) > 0 {
			return &CheckResult{UpdatedCredentialFiles: files}, fmt.Errorf("run: auth check failed to run: %w", err)
		}
		return nil, fmt.Errorf("run: auth check failed to run: %w", err)
	}
	out := &CheckResult{ExitCode: authRes.ExitCode, UpdatedCredentialFiles: relativeToHome(layout.Home, authRes.UpdatedCredentialFiles)}
	if authRes.ExitCode != 0 {
		// `agy models` and `codex login status` exit non-zero for a dead login. The same exit
		// also covers a network fault, so only the vendor's own signature counts here. With a login in
		// the environment the answer is not about it: `codex login status` ignores CODEX_API_KEY.
		if len(req.CredentialEnv) == 0 && reg.DetectAuthInvalid(req.Profile, joinOutput(authRes.Stdout, authRes.Stderr)) == rules.AuthInvalidConfirmed {
			out.AuthInvalid, out.AuthInvalidConfirmed = true, true
		}
		return out, nil
	}
	out.Checked = true
	// Some CLIs' status commands exit 0 regardless of login state and report it in their output,
	// so exit code alone would let a logged-out credential through. The output is the
	// command's own small response, so any confidence level blocks here.
	switch reg.DetectAuthInvalid(req.Profile, joinOutput(authRes.Stdout, authRes.Stderr)) {
	case rules.AuthInvalidNone:
	case rules.AuthInvalidConfirmed:
		out.AuthInvalid, out.AuthInvalidConfirmed = true, true
	default:
		out.AuthInvalid = true
	}
	return out, nil
}
