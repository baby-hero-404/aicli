package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
)

// The private state of a session is <StateRoot>/<conversation>/<dir>/home, one dir for each binding.
// Beside home, ownerFile names the login whose files a CLI may have put there.
const (
	homeDir   = "home"
	ownerFile = "login.json"
)

func (s *Service) sessionPath(conversationID, dir string) string {
	return filepath.Join(s.routing.StateRoot, conversationID, dir)
}

// makeSession creates a session directory. The route must already name it, or cleanup may take it for
// garbage.
func (s *Service) makeSession(conversationID, dir string, owner account.Login) (string, error) {
	path := s.sessionPath(conversationID, dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("conversation: session directory: %w", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		return "", fmt.Errorf("conversation: session directory: %w", err)
	}
	b, err := json.Marshal(owner)
	if err == nil {
		err = os.WriteFile(filepath.Join(path, ownerFile), b, 0o600)
	}
	home := filepath.Join(path, homeDir)
	if err == nil {
		err = os.Mkdir(home, 0o755)
	}
	if err != nil {
		return "", fmt.Errorf("conversation: session directory: %w", err)
	}
	return home, nil
}

var errUnsafeCopy = errors.New("conversation: a session file cannot go to another login")

// copySession copies the files of one session, and nothing else, after reading each one completely and
// finding no secret in it.
func copySession(from, to, sessionID string, keeper cli.SessionKeeper, secrets *run.Scrubber) error {
	src, err := os.OpenRoot(from)
	if err != nil {
		return fmt.Errorf("%w: %v", errUnsafeCopy, err)
	}
	defer src.Close()
	dst, err := os.OpenRoot(to)
	if err != nil {
		return fmt.Errorf("conversation: copy session: %w", err)
	}
	defer dst.Close()
	var names []string
	regular := map[string]bool{}
	err = fs.WalkDir(src.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names, regular[path] = append(names, path), d.Type().IsRegular()
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("%w: %v", errUnsafeCopy, err)
	}
	files := keeper.SessionFiles(sessionID, names)
	if len(files) == 0 {
		return fmt.Errorf("%w: the session has no files", errUnsafeCopy)
	}
	var total int64
	for _, name := range files {
		if !regular[name] {
			return fmt.Errorf("%w: not a regular file", errUnsafeCopy)
		}
		data, err := readFile(src, name, defaultSessionBytes-total)
		if err != nil {
			return fmt.Errorf("%w: %v", errUnsafeCopy, err)
		}
		total += int64(len(data))
		text, err := keeper.SessionText(name, data)
		if err != nil {
			return fmt.Errorf("%w: %v", errUnsafeCopy, err)
		}
		if secrets.Finds(text) || secrets.Finds(string(data)) {
			return fmt.Errorf("%w: it holds a login secret", errUnsafeCopy)
		}
		if err := dst.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return fmt.Errorf("conversation: copy session: %w", err)
		}
		if err := dst.WriteFile(name, data, 0o600); err != nil {
			return fmt.Errorf("conversation: copy session: %w", err)
		}
	}
	return nil
}

func readFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("the session is too large")
	}
	return data, err
}

// scrubber knows every secret of the conversation's logins that can still be found. It fails when one
// may exist that cannot.
func (s *Service) scrubber(ctx context.Context, r RouteState) (*run.Scrubber, error) {
	refuse := func(err error) error {
		return &routing.Error{Kind: routing.KindTransferRefused, Detail: "a login secret of this conversation can no longer be recognized", Err: err}
	}
	out := &run.Scrubber{}
	for _, u := range r.Logins {
		out.AddFormats(cli.SecretFormats(s.routing.Dispatch.Adapter(u.Provider))...)
		a, creds, err := s.routing.Accounts.Get(ctx, u.AccountID)
		switch {
		case errors.Is(err, account.ErrNotFound):
			if !u.Covered {
				return nil, refuse(nil)
			}
			continue
		case err != nil:
			return nil, refuse(err)
		}
		if !u.Covered && (a.Generation != u.Generation || a.Revision != u.Revision) {
			return nil, refuse(nil)
		}
		out.AddLogin(creds.FileStrings(), creds.Env)
	}
	return out, nil
}

// CleanSessions deletes the session directories that no conversation refers to any more, except those of
// logins that may have left a token there. The janitor calls it.
func (s *Service) CleanSessions(ctx context.Context) (int, error) {
	if s.routing == nil {
		return 0, nil
	}
	entries, err := os.ReadDir(s.routing.StateRoot)
	if err != nil {
		return 0, fmt.Errorf("conversation: clean sessions: %w", err)
	}
	n := 0
	var errs []error
	for _, e := range entries {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if e.IsDir() {
			k, err := s.cleanSessions(ctx, e.Name())
			n, errs = n+k, append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

func (s *Service) cleanSessions(ctx context.Context, conversationID string) (int, error) {
	// The directories are listed first: one that is made later was named by the route before that.
	entries, err := os.ReadDir(filepath.Join(s.routing.StateRoot, conversationID))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("conversation: clean sessions: %w", err)
	}
	r, err := s.routes.LoadRoute(ctx, conversationID)
	if err != nil {
		// An unknown conversation can belong to another store. Its files are not ours to delete.
		return 0, fmt.Errorf("conversation: clean sessions: %w", err)
	}
	n := 0
	var errs []error
	for _, e := range entries {
		if e.Name() == r.Binding.Dir || e.Name() == r.Leaving || (r.Pending != nil && e.Name() == r.Pending.Dir) {
			continue
		}
		path := s.sessionPath(conversationID, e.Name())
		ok, err := s.disposable(ctx, path)
		if err == nil && ok {
			err = os.RemoveAll(path)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("conversation: clean sessions: %w", err))
		} else if ok {
			n++
		}
	}
	return n, errors.Join(errs...)
}

// disposable reports whether no run can still use the directory, nor have left the only copy of a token
// in it: its login was given back in order, was replaced, or is gone.
func (s *Service) disposable(ctx context.Context, path string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(path, ownerFile))
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(path, homeDir)); errors.Is(err, fs.ErrNotExist) {
			return true, nil // it was never used
		}
		return false, nil
	}
	var owner account.Login
	if err != nil || json.Unmarshal(b, &owner) != nil || owner.AccountID == "" {
		return false, err
	}
	a, _, err := s.routing.Accounts.Get(ctx, owner.AccountID)
	switch {
	case errors.Is(err, account.ErrNotFound):
		return true, nil
	case err != nil:
		return false, err
	case a.Generation != owner.Generation:
		return true, nil
	}
	return !a.Uncertain && a.ActiveLeases == 0, nil
}
