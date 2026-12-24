package run

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/sandbox"
)

const (
	preflightTimeout = 30 * time.Second
	// DefaultTimeout is the wall-clock backstop when a request sets none. Stalls are caught by
	// the idle timeout, not by this cap, so it is generous: long agentic runs are normal.
	DefaultTimeout = 5 * time.Hour

	// DefaultMaxCaptureBytes is Request.MaxCaptureBytes when it is zero.
	DefaultMaxCaptureBytes = 8 << 20

	captureStart = "===AICLI_CAPTURE_START:"
	captureEnd   = "===AICLI_CAPTURE_END==="
)

// Runner runs CLIs on a sandbox runtime.
type Runner struct {
	Runtime sandbox.Runtime
	// CLIs holds the CLI adapters and profiles. Nil means the built-in ones (cli/builtin).
	// Every vendor-specific behavior is reached through it; Runner never names a CLI.
	CLIs *cli.Registry
	// StateRoot is the host directory under which each run's private state directory (prompt,
	// context files, CLI catalog) is created. Empty means the system temporary directory. It
	// must not be inside a workspace.
	StateRoot string

	verMu    sync.Mutex
	verified map[string]string // binary identity -> version its --version reported
}

// registry returns r.CLIs, or the built-in registry when it is nil.
func (r *Runner) registry() (*cli.Registry, error) {
	if r.CLIs != nil {
		return r.CLIs, nil
	}
	reg, err := builtin.New()
	if err != nil {
		return nil, fmt.Errorf("run: built-in CLI registry: %w", err)
	}
	return reg, nil
}

// Capabilities returns the per-run choices (model, effort levels) of the profile ref's CLI;
// false for an unknown ref or an unusable registry.
func (r *Runner) Capabilities(ref string) (cli.Capabilities, bool) {
	reg, err := r.registry()
	if err != nil {
		return cli.Capabilities{}, false
	}
	return reg.Capabilities(ref)
}

// layout returns where the runtime places req's workspace and HOME.
func (r *Runner) layout(req Request) (sandbox.Layout, error) {
	l, err := sandbox.LayoutOf(r.Runtime, sandbox.CommandRequest{TaskID: req.TaskID, Workspace: req.Workspace})
	if err != nil {
		return sandbox.Layout{}, fmt.Errorf("%w: sandbox layout: %w", ErrInvalidRequest, err)
	}
	return l, nil
}

// Run executes the CLI and classifies the outcome. A non-nil error means the run could not be
// carried out (bad request, sandbox failure); a CLI that ran and failed is reported in the Result.
func (r *Runner) Run(ctx context.Context, req Request) (result *Result, _ error) {
	c, err := r.validate(req)
	if err != nil {
		return nil, err
	}
	remove, err := c.prepareState(r.StateRoot)
	defer remove()
	if err != nil {
		return nil, err
	}
	if err := c.buildInvocation(); err != nil {
		return nil, err
	}
	sreq, err := r.request(ctx, c)
	if err != nil {
		return nil, err
	}
	if req.LogFilePath != "" {
		log, err := openLogFile(req.LogFilePath, c.redactor, req.LogWriter)
		if err != nil {
			return nil, err
		}
		defer func() {
			if log.Close() != nil && result != nil {
				result.LogIncomplete = true
			}
		}()
		sreq.LogWriter = log
	}
	if err := c.unstageAliases(); err != nil {
		return nil, err
	}
	out, overlong, err := r.execute(ctx, c, sreq)
	return c.result(out, overlong, err)
}
