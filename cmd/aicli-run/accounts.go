package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/baby-hero-404/aicli/account"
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
	return os.WriteFile(filepath.Join(dir, accountFileName), []byte(id+"\n"), 0o600)
}

// pinnedAccount decides which account a run may use, from --account and the session's owner.
// It returns an error for the combinations that would run a session under a login that does not
// own it.
func pinnedAccount(flagAccount, sessionDir string, resuming, withStore bool) (string, error) {
	if sessionDir == "" || !resuming {
		return flagAccount, nil
	}
	owner, err := readSessionAccount(sessionDir)
	if err != nil {
		return "", err
	}
	switch {
	case owner == "":
		return flagAccount, nil
	case !withStore:
		return "", fmt.Errorf("the session belongs to account %q of an account store: pass --account-store to resume it", owner)
	case flagAccount != "" && flagAccount != owner:
		return "", fmt.Errorf("the session belongs to account %q, not %q", owner, flagAccount)
	}
	return owner, nil
}
