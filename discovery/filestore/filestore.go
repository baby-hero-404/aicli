// Package filestore is a discovery.ModelCacheStore in a private local directory, for a single
// machine. Each login has one JSON file that is replaced atomically under a lock per account, so
// several processes can share the directory. It holds model names and times, no login contents.
//
// A marker file names the directory's format. New refuses a directory of another format, or with
// unknown content, and changes nothing in it (ErrUnsupportedFormat).
package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/internal/storage"
)

const (
	recordExt = ".models"
	tmpExt    = ".tmp"
	lockExt   = ".lock"
	// separator is not allowed in an account ID, so the files of one account can be told apart.
	separator      = "@"
	maxRecordBytes = 16 << 20
)

// ErrUnsupportedFormat means the directory holds something else than this version's model cache.
var ErrUnsupportedFormat = storage.ErrUnsupported

func format() storage.Format {
	return storage.Format{Kind: "models", Version: 1, Foreign: func(name string) bool {
		return !strings.HasSuffix(name, recordExt) && !strings.HasSuffix(name, tmpExt) && !strings.HasSuffix(name, lockExt)
	}}
}

// Store implements discovery.ModelCacheStore in a directory.
type Store struct{ dir string }

var _ discovery.ModelCacheStore = (*Store)(nil)

// New returns a store in dir (an absolute path), creating it with mode 0700. An existing dir must be
// empty or a store of this format, and closed to other users.
func New(dir string) (*Store, error) {
	if err := storage.Open(dir, format()); err != nil {
		return nil, fmt.Errorf("discovery/filestore: %w", err)
	}
	return &Store{dir: dir}, nil
}

// Persistent implements discovery.ModelCacheStore.
func (*Store) Persistent() bool { return true }

// name returns the file name of a login without its extension.
func name(l discovery.Login) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{l.CLI, l.Domain, l.Generation}, "\x00")))
	return l.AccountID + separator + hex.EncodeToString(sum[:12])
}

// Get implements discovery.ModelCacheStore.
func (s *Store) Get(_ context.Context, login discovery.Login) (discovery.Record, error) {
	if !account.ValidID(login.AccountID) {
		return discovery.Record{}, discovery.ErrNotFound
	}
	rec, err := s.read(name(login) + recordExt)
	if err == nil && rec.Login != login {
		return discovery.Record{}, fmt.Errorf("%w: it belongs to another login", discovery.ErrCorrupt)
	}
	return rec, err
}

func (s *Store) read(file string) (discovery.Record, error) {
	f, err := os.Open(filepath.Join(s.dir, file))
	if errors.Is(err, fs.ErrNotExist) {
		return discovery.Record{}, discovery.ErrNotFound
	}
	if err != nil {
		return discovery.Record{}, fmt.Errorf("discovery/filestore: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes {
		return discovery.Record{}, discovery.ErrCorrupt
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return discovery.Record{}, fmt.Errorf("discovery/filestore: %w", err)
	}
	var rec discovery.Record
	if json.Unmarshal(data, &rec) != nil || rec.Revision == "" || rec.Validate() != nil {
		return discovery.Record{}, discovery.ErrCorrupt
	}
	return rec, nil
}

// Put implements discovery.ModelCacheStore.
func (s *Store) Put(ctx context.Context, rec discovery.Record) (string, error) {
	if err := rec.Validate(); err != nil {
		return "", err
	}
	var next discovery.Record
	err := s.locked(ctx, rec.Login.AccountID, func() error {
		cur, err := s.Get(ctx, rec.Login)
		if next, err = discovery.NextRecord(cur, err, rec); err != nil {
			return err
		}
		data, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("discovery/filestore: %w", err)
		}
		if len(data) > maxRecordBytes {
			return fmt.Errorf("%w: too large", discovery.ErrInvalidRecord)
		}
		file := name(rec.Login)
		if err := storage.WriteFile(s.dir, file+recordExt, file+tmpExt, data); err != nil {
			return fmt.Errorf("discovery/filestore: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return next.Revision, nil
}

// Invalidate implements discovery.ModelCacheStore. With keep, a record that cannot be read stays too:
// it may be the one to keep.
func (s *Store) Invalidate(ctx context.Context, accountID, keep string) error {
	return s.locked(ctx, accountID, func() error {
		entries, err := os.ReadDir(s.dir)
		if err != nil {
			return fmt.Errorf("discovery/filestore: %w", err)
		}
		var errs []error
		for _, e := range entries {
			id, rest, _ := strings.Cut(e.Name(), separator)
			if id != accountID || rest == "" || (keep != "" && s.isGeneration(e.Name(), keep)) {
				continue
			}
			if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("discovery/filestore: %w", err))
			}
		}
		return errors.Join(errs...)
	})
}

// isGeneration reports whether a file holds the record of generation keep. A corrupt one cannot say,
// so it stays: a login with a corrupt record must not look like one without a record.
func (s *Store) isGeneration(file, keep string) bool {
	if !strings.HasSuffix(file, recordExt) {
		return false
	}
	rec, err := s.read(file)
	return (err == nil && rec.Login.Generation == keep) || errors.Is(err, discovery.ErrCorrupt)
}

// locked runs fn holding the account's lock. The lock file stays: it is empty, and deleting it would
// only save its name.
func (s *Store) locked(ctx context.Context, accountID string, fn func() error) error {
	if !account.ValidID(accountID) {
		return fmt.Errorf("%w: account ID", discovery.ErrInvalidRecord)
	}
	unlock, err := storage.Lock(ctx, filepath.Join(s.dir, accountID+lockExt))
	if err != nil {
		return fmt.Errorf("discovery/filestore: lock %s: %w", accountID, err)
	}
	defer unlock()
	return fn()
}
