package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// prepareSessionDir checks --session-dir and creates it (0700) when missing. The directory holds
// the CLI's state between runs, so it must be the invoking user's own, a real directory (not a
// link) and apart from the workspace, which the agent can see and which is hashed by callers.
func prepareSessionDir(dir, workspace string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("--session-dir %s must be an absolute path", dir)
	}
	dir = filepath.Clean(dir)
	if err := apart(dir, workspace); err != nil {
		return err
	}
	created := false
	switch st, err := os.Lstat(dir); {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create --session-dir: %w", err)
		}
		created = true
	case err != nil:
		return fmt.Errorf("--session-dir %s: %w", dir, err)
	case st.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("--session-dir %s is a symbolic link", dir)
	case !st.IsDir():
		return fmt.Errorf("--session-dir %s is not a directory", dir)
	default:
		if err := ownedByUser(st); err != nil {
			return fmt.Errorf("--session-dir %s: %w", dir, err)
		}
	}
	// Compare again with links resolved: a parent that is a link into the workspace passes the
	// lexical check above.
	rd, errD := filepath.EvalSymlinks(dir)
	rw, errW := filepath.EvalSymlinks(workspace)
	if errD == nil && errW == nil {
		if err := apart(rd, rw); err != nil {
			if created {
				_ = os.Remove(dir)
			}
			return err
		}
	}
	return nil
}

// apart reports an error when dir is the workspace, inside it, or contains it.
func apart(dir, workspace string) error {
	if within(dir, workspace) || within(workspace, dir) {
		return fmt.Errorf("--session-dir %s must not be the workspace %s, inside it, or contain it", dir, workspace)
	}
	return nil
}

// within reports whether path is dir or below it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// removeLogins deletes the profile's login files from the session directory. The runtime stages
// the login there for the run (it is written into the session mount, not a private temporary
// directory) and does not remove it, so the token would otherwise stay on disk. os.Root keeps
// the removal inside dir even if the state was rearranged by the CLI.
func removeLogins(dir string, files []string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open session directory: %w", err)
	}
	defer root.Close()
	var errs []error
	for _, f := range files {
		if err := root.Remove(filepath.FromSlash(f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove %s from the session directory: %w", f, err))
		}
	}
	return errors.Join(errs...)
}
