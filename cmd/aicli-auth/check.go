package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// errCheckFailed is returned when the check ran and the login is not usable (exit 1).
var errCheckFailed = errors.New("check failed")

// check runs the profile's auth check with the account's login under a lease pinned to the
// account: a check can refresh an OAuth token, so it must not run beside a real run. It prints
// one word: ok, auth_invalid, error or busy.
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
	p, ok := profile.Lookup(*ref)
	switch {
	case !ok:
		return usagef("unknown profile %q (pass --profile)", *ref)
	case p.CredentialProvider != acc.Provider:
		return usagef("profile %q does not belong to the account's provider %s", *ref, acc.Provider)
	case p.AuthCheckCommand == "":
		return usagef("profile %q has no auth check command", *ref)
	}
	if acc.Disabled || acc.AuthInvalid {
		word := "disabled"
		if acc.AuthInvalid {
			word = "auth_invalid"
		}
		fmt.Fprintln(c.out, word)
		return fmt.Errorf("%w: the account is %s", errCheckFailed, word)
	}

	lease, err := c.acquireForCheck(s, acc)
	if err != nil {
		return err
	}
	rev := lease.Account.Revision
	outcome := account.Outcome{}
	defer func() {
		// Released on every way out, with whatever was learned.
		bg, stop := context.WithTimeout(context.WithoutCancel(c.ctx), 30*time.Second)
		defer stop()
		_ = s.Release(bg, acc.ID, lease.ID, rev, "", outcome)
	}()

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

	files := make(map[string]string, len(lease.Creds.Files))
	for k, v := range lease.Creds.Files {
		files[k] = string(v)
	}
	req := run.Request{
		Profile: *ref, Command: p.Command, AuthCheckCommand: p.AuthCheckCommand,
		Workspace: workspace, Image: *image, TaskID: newTaskID(),
		CredentialFiles: files, CredentialEnv: lease.Creds.Env,
	}
	if len(lease.Creds.Env) > 0 {
		req.NetworkMode = sandbox.NetworkModeBridge // an API-key check talks to the provider
	}
	res, err := (&run.Runner{Runtime: rt}).Check(c.ctx, req)
	if err != nil {
		fmt.Fprintln(c.out, "error")
		return fmt.Errorf("%w: the check could not run: %v", errCheckFailed, err)
	}
	// A check can rewrite the login file (a refreshed token); keep it before anything else.
	if len(res.UpdatedCredentialFiles) > 0 {
		creds := lease.Creds.Clone()
		if creds.Files == nil {
			creds.Files = map[string][]byte{}
		}
		for k, v := range res.UpdatedCredentialFiles {
			creds.Files[k] = []byte(v)
		}
		if newRev, err := s.SaveCredentials(c.ctx, acc.ID, lease.ID, rev, creds); err != nil {
			outcome.CredentialWriteBackFailed = true
			fmt.Fprintln(c.out, "error")
			return fmt.Errorf("%w: the refreshed login could not be stored, so the account is quarantined: %v", errCheckFailed, err)
		} else {
			rev = newRev
		}
	}
	switch {
	case res.OK():
		outcome.Success = true
		fmt.Fprintln(c.out, "ok")
		return nil
	case res.AuthInvalid:
		// Only a vendor-specific signature quarantines the account; a doubtful one is reported.
		outcome.AuthInvalidConfirmed = res.AuthInvalidConfirmed
		fmt.Fprintln(c.out, "auth_invalid")
		return fmt.Errorf("%w: the login is not authenticated", errCheckFailed)
	}
	fmt.Fprintln(c.out, "error")
	return fmt.Errorf("%w: the auth check was inconclusive (exit status %d)", errCheckFailed, res.ExitCode)
}

// acquireForCheck leases acc, waiting while a run holds it.
func (c *cmdEnv) acquireForCheck(s account.Store, acc account.Account) (*account.Lease, error) {
	wait := c.d.checkBusyWait
	ctx, cancel := context.WithTimeout(c.ctx, wait)
	defer cancel()
	for {
		lease, err := s.Acquire(c.ctx, account.AcquireRequest{Provider: acc.Provider, AccountID: acc.ID, LeaseTTL: account.DefaultLeaseTTL})
		var na *account.NoAccountError
		switch {
		case err == nil:
			return lease, nil
		case errors.As(err, &na) && na.Busy:
			if err := c.sleep(ctx, 250*time.Millisecond); err != nil {
				if c.ctx.Err() != nil {
					return nil, c.ctx.Err()
				}
				fmt.Fprintln(c.out, "busy")
				return nil, fmt.Errorf("%w: a run has held the account for %s", errCheckFailed, wait)
			}
		case errors.As(err, &na):
			fmt.Fprintln(c.out, "error")
			return nil, fmt.Errorf("%w: the account cannot be leased now (%v)", errCheckFailed, na)
		default:
			return nil, err
		}
	}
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
