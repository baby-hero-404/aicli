// Package filestore is a routing.PolicyStore in a private local directory, for a single machine. Each
// layer has one JSON file that is replaced atomically under a lock, so several processes can share the
// directory.
//
// A marker file names the directory's format. New refuses a directory of another format, or with
// unknown content, and changes nothing in it (ErrUnsupportedFormat).
package filestore

import (
	"bytes"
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

	"github.com/baby-hero-404/aicli/internal/storage"
	"github.com/baby-hero-404/aicli/routing"
)

const (
	recordExt      = ".settings"
	tmpExt         = ".tmp"
	lockExt        = ".lock"
	adminName      = "policy"
	maxRecordBytes = 1 << 20
)

// ErrUnsupportedFormat means the directory holds something else than this version's settings.
var ErrUnsupportedFormat = storage.ErrUnsupported

func format() storage.Format {
	return storage.Format{Kind: "routing", Version: 1, Foreign: func(name string) bool {
		return !strings.HasSuffix(name, recordExt) && !strings.HasSuffix(name, tmpExt) && !strings.HasSuffix(name, lockExt)
	}}
}

// Store implements routing.PolicyStore in a directory.
type Store struct{ dir string }

var _ routing.PolicyStore = (*Store)(nil)

// New returns a store in dir (an absolute path), creating it with mode 0700. An existing dir must be
// empty or a store of this format, and closed to other users.
func New(dir string) (*Store, error) {
	if err := storage.Open(dir, format()); err != nil {
		return nil, fmt.Errorf("routing/filestore: %w", err)
	}
	return &Store{dir: dir}, nil
}

// record is a file's content. Subject guards against a file that was renamed.
type record struct {
	Subject string `json:"subject,omitempty"`
	routing.Stored
}

func name(scope routing.Scope) string {
	if scope.Subject == "" {
		return adminName
	}
	sum := sha256.Sum256([]byte(scope.Subject))
	return hex.EncodeToString(sum[:])
}

// Load implements routing.PolicyStore.
func (s *Store) Load(_ context.Context, scope routing.Scope) (routing.Stored, error) {
	f, err := os.Open(filepath.Join(s.dir, name(scope)+recordExt))
	if errors.Is(err, fs.ErrNotExist) {
		return routing.Stored{}, nil
	}
	if err != nil {
		return routing.Stored{}, fmt.Errorf("routing/filestore: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes {
		return routing.Stored{}, routing.ErrCorruptSettings
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return routing.Stored{}, fmt.Errorf("routing/filestore: %w", err)
	}
	var rec record
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // a field this version does not know may be a restriction
	if dec.Decode(&rec) != nil || rec.Revision == 0 || rec.Subject != scope.Subject {
		return routing.Stored{}, routing.ErrCorruptSettings
	}
	return rec.Stored, nil
}

// Save implements routing.PolicyStore.
func (s *Store) Save(ctx context.Context, scope routing.Scope, settings routing.Settings, expected uint64) (uint64, error) {
	file := name(scope)
	unlock, err := storage.Lock(ctx, filepath.Join(s.dir, file+lockExt))
	if err != nil {
		return 0, fmt.Errorf("routing/filestore: lock: %w", err)
	}
	defer unlock()
	cur, err := s.Load(ctx, scope)
	if err != nil {
		return 0, err
	}
	if cur.Revision != expected {
		return 0, routing.ErrConflict
	}
	data, err := json.Marshal(record{Subject: scope.Subject, Stored: routing.Stored{Revision: expected + 1, Settings: settings}})
	if err != nil {
		return 0, fmt.Errorf("routing/filestore: %w", err)
	}
	if len(data) > maxRecordBytes {
		return 0, fmt.Errorf("routing/filestore: the settings are too large")
	}
	if err := storage.WriteFile(s.dir, file+recordExt, file+tmpExt, data); err != nil {
		return 0, fmt.Errorf("routing/filestore: %w", err)
	}
	return expected + 1, nil
}
