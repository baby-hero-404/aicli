package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/run"
)

// accountFileName sits in the session directory and names the account that owns the session: a
// CLI's session belongs to the login that created it, so a resume must use the same account.
const accountFileName = ".aicli-account"

// readSessionAccount returns the account that owns the session in dir, or "" when none is
// recorded.
func readSessionAccount(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, accountFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", accountFileName, err)
	}
	id := strings.TrimSpace(string(b))
	if !account.ValidID(id) {
		return "", fmt.Errorf("%s in the session directory is damaged", accountFileName)
	}
	return id, nil
}

func writeSessionAccount(dir, id string) error {
	return replaceFile(filepath.Join(dir, accountFileName), []byte(id+"\n"), 0o600)
}

// leasedRunner keeps both session cleanups inside the lease. A worker waiting
// for the same account must never delete the active worker's login file.
type leasedRunner struct {
	*run.Runner
	loginFiles []string
	accountID  string
}

func (r *leasedRunner) Run(ctx context.Context, req run.Request) (*run.Result, error) {
	if req.SessionDir == "" {
		return r.Runner.Run(ctx, req)
	}
	if req.ResumeSessionID == "" {
		// A new session must not be started in a directory another account's session lives in:
		// the owner file would then name an account that does not own the state.
		owner, err := readSessionAccount(req.SessionDir)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", run.ErrInvalidRequest, err)
		}
		if owner != "" && owner != r.accountID {
			return nil, fmt.Errorf("%w: the session directory belongs to account %q, not %q; use another directory", run.ErrInvalidRequest, owner, r.accountID)
		}
	}
	if err := removeLogins(req.SessionDir, r.loginFiles); err != nil {
		return nil, fmt.Errorf("%w: %v", run.ErrInvalidRequest, err)
	}
	res, err := r.Runner.Run(ctx, req)
	if cleanupErr := removeLogins(req.SessionDir, r.loginFiles); cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("the login may still be in the session directory: %w", cleanupErr))
	}
	if req.ResumeSessionID == "" && res != nil {
		if writeErr := writeSessionAccount(req.SessionDir, r.accountID); writeErr != nil {
			err = errors.Join(err, fmt.Errorf("record the session's account: %w", writeErr))
		}
	}
	return res, err
}

// pinnedAccount decides which account a run may use, from --account and the session's owner.
// It returns an error for the combinations that would run a session under a login that does not
// own it.
func pinnedAccount(flagAccount, sessionDir string, resuming, withStore bool) (string, error) {
	if sessionDir == "" {
		return flagAccount, nil
	}
	if !resuming {
		// With a store, leasedRunner checks the owner under the lease. Without one (host login,
		// --auth-dir, --pass-env) nothing else would, and the run would mix another account's
		// session state with this login while leaving the owner marker unchanged.
		if !withStore {
			if owner, err := readSessionAccount(sessionDir); err != nil {
				return "", err
			} else if owner != "" {
				return "", fmt.Errorf("the session directory belongs to account %q of an account store; use another directory or pass --account-store", owner)
			}
		}
		return flagAccount, nil
	}
	owner, err := readSessionAccount(sessionDir)
	if err != nil {
		return "", err
	}
	switch {
	case owner == "" && withStore:
		return "", fmt.Errorf("cannot resume with --account-store without a recorded owner in %s", accountFileName)
	case owner == "":
		return flagAccount, nil
	case !withStore:
		return "", fmt.Errorf("the session belongs to account %q of an account store: pass --account-store to resume it", owner)
	case flagAccount != "" && flagAccount != owner:
		return "", fmt.Errorf("the session belongs to account %q, not %q", owner, flagAccount)
	}
	return owner, nil
}
