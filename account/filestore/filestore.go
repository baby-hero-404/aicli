// Package filestore is an account.Store in a local directory, for a single machine and no
// database. Each account is one JSON record, <id>.account (mode 0600), holding its metadata, its
// credentials and its leases, replaced atomically (temporary file, fsync, rename). Changing a
// record holds a lock on <id>.lock (flock) for the length of that change only, never across a
// run and never one lock for the whole store, so several processes can share the directory.
//
// The directory (mode 0700) and the files are protected by the operating system's permissions.
// Without a passphrase (WithPassphrase, OptionsFromEnv) the credentials are not encrypted: another
// process of the same user, a backup or a disk snapshot reads them as it would read ~/.codex. With
// one, every record written is AES-256-GCM encrypted (docs/openspecs/account-encryption).
//
// A marker file, .aicli-format, names the directory's format. New refuses a directory of another
// format, or with unknown content, and changes nothing in it (ErrUnsupportedFormat).
package filestore

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/internal/ledger"
	"github.com/baby-hero-404/aicli/internal/storage"
	"github.com/baby-hero-404/aicli/sandbox"
)

const (
	recordExt = ".account"
	tmpExt    = recordExt + ".tmp"
	lockExt   = ".lock"
	// maxRecordBytes bounds a record read back, so a damaged file cannot exhaust memory.
	maxRecordBytes = 8 << 20
)

// ErrUnsupportedFormat means the directory holds accounts stored by another version of aicli, or
// something else. Nothing in it was changed: use a new directory and sign in again.
var ErrUnsupportedFormat = storage.ErrUnsupported

// format is the directory's format. Version 1 had no marker and named its records <id>.json; such
// a file beside a marker means an older aicli wrote here too.
func format() storage.Format {
	return storage.Format{Kind: "accounts", Version: 2, Foreign: func(name string) bool { return strings.HasSuffix(name, ".json") }}
}

// errCorrupt marks a record that cannot be parsed.
var errCorrupt = errors.New("account/filestore: record is corrupt")

// Store implements account.Store in a directory.
type Store struct {
	dir string
	now func() time.Time

	pass  []byte
	keyMu sync.Mutex
	gcm   cipher.AEAD
	// verified is set when the key check of .aicli-store passed.
	verified bool
	// iterations overrides the PBKDF2 cost of a new key file (tests only, see WithKDFIterations).
	iterations int
}

var _ account.Store = (*Store)(nil)

// New returns a store in dir, creating it with mode 0700. dir must be a real directory (not a
// symbolic link) that is not accessible to other users, and either empty or a store of this
// format (else ErrUnsupportedFormat). now may be nil (time.Now).
func New(dir string, now func() time.Time, opts ...Option) (*Store, error) {
	if err := storage.Open(dir, format()); err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	if now == nil {
		now = time.Now
	}
	s := &Store{dir: dir, now: now}
	for _, o := range opts {
		o(s)
	}
	return s, nil
}

func (s *Store) path(id, ext string) string { return filepath.Join(s.dir, id+ext) }

// read returns the record of id, or nil when there is none. A damaged record gives errCorrupt.
func (s *Store) read(id string) (*ledger.Record, error) {
	f, err := os.Open(s.path(id, recordExt))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes {
		return nil, fmt.Errorf("%w: %s", errCorrupt, id)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	if isSealed(data) {
		if data, err = s.open(id, data); err != nil {
			return nil, err
		}
	}
	var rec ledger.Record
	if err := json.Unmarshal(data, &rec); err != nil || rec.Account.ID != id || rec.Account.Generation == "" {
		return nil, fmt.Errorf("%w: %s", errCorrupt, id)
	}
	return &rec, nil
}

// write replaces the record of id: temporary file, fsync, one rename.
func (s *Store) write(rec *ledger.Record) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("account/filestore: %w", err)
	}
	if len(s.pass) > 0 {
		if b, err = s.seal(rec.Account.ID, b); err != nil {
			return err
		}
	}
	// read refuses a larger file, so a record that big must never replace a readable one.
	if len(b) > maxRecordBytes {
		return fmt.Errorf("%w: the record of %s is %d bytes (limit %d)", account.ErrInvalidAccount, rec.Account.ID, len(b), maxRecordBytes)
	}
	id := rec.Account.ID
	if err := storage.WriteFile(s.dir, id+recordExt, id+tmpExt, b); err != nil {
		return fmt.Errorf("account/filestore: %w", err)
	}
	return nil
}

// locked runs fn holding the account's lock. A temporary file a crashed writer left behind is
// removed first.
func (s *Store) locked(ctx context.Context, id string, fn func() error) error {
	if !account.ValidID(id) {
		return fmt.Errorf("%w: id %q", account.ErrInvalidAccount, id)
	}
	unlock, err := storage.Lock(ctx, s.path(id, lockExt))
	if err != nil {
		return fmt.Errorf("account/filestore: lock %s: %w", id, err)
	}
	defer unlock()
	_ = os.Remove(s.path(id, tmpExt))
	return fn()
}

// ids returns the IDs that have a record, in order.
func (s *Store) ids() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("account/filestore: %w", err)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.Type().IsRegular() && strings.HasSuffix(name, recordExt) && !strings.HasSuffix(name, tmpExt) {
			if id := strings.TrimSuffix(name, recordExt); account.ValidID(id) {
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// List implements account.Store.
func (s *Store) List(_ context.Context, f account.Filter) ([]account.Account, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []account.Account
	for _, id := range ids {
		rec, err := s.read(id)
		switch {
		case errors.Is(err, errCorrupt):
			out = append(out, account.Account{ID: id, Corrupt: true})
			continue
		case err != nil:
			return nil, err
		case rec == nil:
			continue
		}
		if (f.Provider != "" && rec.Account.Provider != f.Provider) || (!f.IncludeDisabled && rec.Account.Disabled) {
			continue
		}
		out = append(out, rec.View(now))
	}
	return out, nil
}

// Get implements account.Store.
func (s *Store) Get(_ context.Context, id string) (account.Account, account.Credentials, error) {
	if !account.ValidID(id) {
		return account.Account{}, account.Credentials{}, fmt.Errorf("%w: %s", account.ErrNotFound, id)
	}
	rec, err := s.read(id)
	if err != nil {
		return account.Account{}, account.Credentials{}, err
	}
	if rec == nil {
		return account.Account{}, account.Credentials{}, fmt.Errorf("%w: %s", account.ErrNotFound, id)
	}
	return rec.View(s.now()), rec.Creds.Clone(), nil
}

// Put implements account.Store.
func (s *Store) Put(ctx context.Context, acc account.Account, creds *account.Credentials, mode account.PutMode) (rev uint64, err error) {
	err = s.locked(ctx, acc.ID, func() error {
		cur, err := s.read(acc.ID)
		if errors.Is(err, errCorrupt) && mode == account.PutReplace {
			// A re-login repairs a damaged record.
			next, perr := ledger.Put(&ledger.Record{Account: account.Account{ID: acc.ID}}, acc, creds, mode)
			if perr != nil {
				return perr
			}
			rev = next.Account.Revision
			return s.write(next)
		}
		if err != nil {
			return err
		}
		next, err := ledger.Put(cur, acc, creds, mode)
		if err != nil {
			return err
		}
		rev = next.Account.Revision
		return s.write(next)
	})
	return rev, err
}

// Acquire implements account.Store.
func (s *Store) Acquire(ctx context.Context, req account.AcquireRequest) (*account.Lease, error) {
	if req.AccountID != "" && !account.ValidID(req.AccountID) {
		return nil, fmt.Errorf("%w: %s", account.ErrNotFound, req.AccountID)
	}
	var last *account.NoAccountError
	for attempt := 0; attempt < 3; attempt++ {
		ids, err := s.ids()
		if err != nil {
			return nil, err
		}
		var all, ok []*ledger.Record
		for _, id := range ids {
			rec, err := s.read(id)
			if errors.Is(err, errCorrupt) || (err == nil && rec == nil) {
				continue // a record that cannot be read is never leased
			}
			if err != nil {
				return nil, err
			}
			if !rec.Visible(req) {
				continue // another user's account does not exist for this request
			}
			all = append(all, rec)
			if rec.Eligible(req, s.now()) {
				ok = append(ok, rec)
			}
		}
		if req.AccountID != "" && !containsID(all, req.AccountID) {
			return nil, fmt.Errorf("%w: %s", account.ErrNotFound, req.AccountID)
		}
		if len(ok) == 0 {
			return nil, ledger.Classify(all, req, s.now())
		}
		ledger.Rank(ok, req)
		for _, cand := range ok {
			var lease *account.Lease
			err := s.locked(ctx, cand.Account.ID, func() error {
				// Another process may have taken it since it was read: decide again, locked.
				rec, err := s.read(cand.Account.ID)
				if err != nil || rec == nil || !rec.Eligible(req, s.now()) {
					return nil
				}
				lease = rec.Take(req, s.now())
				return s.write(rec)
			})
			if err != nil {
				return nil, err
			}
			if lease != nil {
				return lease, nil
			}
		}
		last = &account.NoAccountError{Busy: true}
	}
	return nil, last
}

func containsID(recs []*ledger.Record, id string) bool {
	for _, r := range recs {
		if r.Account.ID == id {
			return true
		}
	}
	return false
}

// change runs fn on the record of id under its lock and stores the result.
func (s *Store) change(ctx context.Context, id string, fn func(*ledger.Record) error) error {
	return s.locked(ctx, id, func() error {
		rec, err := s.read(id)
		if err != nil {
			return err
		}
		if rec == nil {
			return fmt.Errorf("%w: %s", account.ErrNotFound, id)
		}
		if err := fn(rec); err != nil {
			return err
		}
		return s.write(rec)
	})
}

// Renew implements account.Store.
func (s *Store) Renew(ctx context.Context, id, leaseID string, ttl time.Duration) (exp time.Time, err error) {
	err = s.change(ctx, id, func(r *ledger.Record) (err error) {
		exp, err = r.Renew(leaseID, ttl, s.now())
		return err
	})
	return exp, err
}

// SaveCredentials implements account.Store.
func (s *Store) SaveCredentials(ctx context.Context, id, leaseID string, rev uint64, creds account.Credentials) (newRev uint64, err error) {
	err = s.change(ctx, id, func(r *ledger.Record) (err error) {
		newRev, err = r.Save(leaseID, rev, creds, s.now())
		return err
	})
	return newRev, err
}

// Release implements account.Store.
func (s *Store) Release(ctx context.Context, id, leaseID string, rev uint64, model string, out account.Outcome) error {
	return s.change(ctx, id, func(r *ledger.Record) error {
		return r.Release(leaseID, rev, model, out, s.now())
	})
}

// ClaimRecovery implements account.Store.
func (s *Store) ClaimRecovery(ctx context.Context, id string, holder sandbox.Holder, ttl time.Duration) (rec *account.Recovery, err error) {
	err = s.change(ctx, id, func(r *ledger.Record) (err error) {
		rec, err = r.ClaimRecovery(holder, ttl, s.now())
		return err
	})
	if err != nil {
		return nil, err // the claim was not stored
	}
	return rec, nil
}

// SaveRecovered implements account.Store.
func (s *Store) SaveRecovered(ctx context.Context, id, leaseID string, rev uint64, creds *account.Credentials) (newRev uint64, err error) {
	err = s.change(ctx, id, func(r *ledger.Record) (err error) {
		newRev, err = r.SaveRecovered(leaseID, rev, creds, s.now())
		return err
	})
	return newRev, err
}

// Remove implements account.Store.
func (s *Store) Remove(ctx context.Context, id string, force bool) error {
	return s.locked(ctx, id, func() error {
		rec, err := s.read(id)
		if errors.Is(err, errCorrupt) {
			// A damaged record can always be removed.
			if rmErr := os.Remove(s.path(id, recordExt)); rmErr != nil {
				return fmt.Errorf("account/filestore: %w", rmErr)
			}
			_ = os.Remove(s.path(id, lockExt))
			return nil
		}
		if err != nil {
			return err
		}
		if rec == nil {
			return fmt.Errorf("%w: %s", account.ErrNotFound, id)
		}
		if !force && rec.Active(s.now()) > 0 {
			return fmt.Errorf("%w: %s", account.ErrLeaseActive, id)
		}
		if err := os.Remove(s.path(id, recordExt)); err != nil {
			return fmt.Errorf("account/filestore: %w", err)
		}
		_ = os.Remove(s.path(id, lockExt)) // best effort: a waiter then finds no record
		return nil
	})
}
