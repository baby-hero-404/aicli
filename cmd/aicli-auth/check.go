package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/run"
)

// errCheckFailed is returned when the check ran and the login is not usable (exit 1).
var errCheckFailed = errors.New("check failed")

// check runs the profile's auth check with the account's login under a lease pinned to the
// account: a check can refresh an OAuth token, so it must not run beside a real run. It prints
// one word: ok, auth_invalid, uncertain, error, busy or disabled.
func (c *cmdEnv) check(args []string) error {
	fs := newFlags("check")
	id := fs.String("id", "", "account ID (required)")
	ref := fs.String("profile", "", "profile whose auth check to run (default: the account's)")
	image := fs.String("image", "", "container image (default: the runtime's)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *id == "" {
		return usagef("check: --id is required")
	}
	s, err := c.open()
	if err != nil {
		return err
	}
	acc, _, err := s.Get(c.ctx, *id)
	if errors.Is(err, account.ErrNotFound) {
		return usagef("no account %q", *id)
	}
	if err != nil {
		return err
	}
	if *ref == "" {
		*ref = acc.Profile
	}
	p, ok := profileset.Lookup(*ref)
	switch {
	case !ok:
		return usagef("unknown profile %q (pass --profile)", *ref)
	case p.CredentialProvider != acc.Provider:
		return usagef("profile %q does not belong to the account's provider %s", *ref, acc.Provider)
	case p.AuthCheckCommand == "":
		return usagef("profile %q has no auth check command", *ref)
	}
	if acc.Disabled || acc.AuthInvalid || acc.Uncertain {
		word := "disabled"
		switch {
		case acc.AuthInvalid:
			word = "auth_invalid"
		case acc.Uncertain:
			word = "uncertain"
		}
		fmt.Fprintln(c.out, word)
		return fmt.Errorf("%w: the account is %s", errCheckFailed, word)
	}

	rt, err := c.d.newRuntime()
	if err != nil {
		return fmt.Errorf("create the runtime: %w", err)
	}
	workspace, err := os.MkdirTemp("", "aicli-auth-check-")
	if err != nil {
		return fmt.Errorf("create the workspace: %w", err)
	}
	defer os.RemoveAll(workspace)
	_ = os.Chmod(workspace, 0o700)

	status, err := account.Check(c.ctx, s, &run.Runner{Runtime: rt}, account.CheckRequest{
		AccountID: acc.ID, Profile: *ref,
		Base:     run.Request{Workspace: workspace, Image: *image, TaskID: newTaskID()},
		BusyWait: c.d.checkBusyWait, Sleep: c.sleep,
		Logger: slog.New(slog.NewTextHandler(c.errOut, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if status == "" {
		return err
	}
	fmt.Fprintln(c.out, status)
	if status != account.CheckOK {
		return fmt.Errorf("%w: %v", errCheckFailed, err)
	}
	return nil
}

func (c *cmdEnv) sleep(ctx context.Context, d time.Duration) error {
	if c.d.sleep != nil {
		return c.d.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
