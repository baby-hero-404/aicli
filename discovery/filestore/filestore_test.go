//go:build unix

package filestore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/discovery/storetest"
)

func open(t *testing.T, dir string) *filestore.Store {
	t.Helper()
	s, err := filestore.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStore(t *testing.T) {
	dirs := map[discovery.ModelCacheStore]string{}
	storetest.Run(t, func(t *testing.T) discovery.ModelCacheStore {
		dir := filepath.Join(t.TempDir(), "models")
		s := open(t, dir)
		dirs[s] = dir
		return s
	}, func(t *testing.T, s discovery.ModelCacheStore) discovery.ModelCacheStore { return open(t, dirs[s]) })
}

func TestCorruptRecord(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "models")
	s, login := open(t, dir), storetest.Login("a", "g1")
	never := discovery.Record{Login: login, History: discovery.History{State: discovery.NeverDiscovered}}
	if _, err := s.Put(ctx, never); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.models"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files = %v, %v", files, err)
	}
	if info, err := os.Stat(files[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
	for name, content := range map[string]string{"cut": `{"login":`, "empty": "", "no revision": `{"login":{"cli":"x","domain":"cli:x","account_id":"a","generation":"g1"}}`} {
		if err := os.WriteFile(files[0], []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, login); !errors.Is(err, discovery.ErrCorrupt) {
			t.Errorf("%s: Get = %v", name, err)
		}
		if _, err := s.Put(ctx, never); !errors.Is(err, discovery.ErrCorrupt) {
			t.Errorf("%s: a lost history became %q: %v", name, never.History.State, err)
		}
		if err := s.Invalidate(ctx, "a", "g1"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, login); !errors.Is(err, discovery.ErrCorrupt) {
			t.Errorf("%s: Invalidate dropped the record it was told to keep: %v", name, err)
		}
	}
	if _, err := s.Put(ctx, discovery.Record{Login: login}); err != nil {
		t.Errorf("a record that admits to know nothing: %v", err)
	}
}

func TestRefusesOtherDirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.account"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := filestore.New(dir); !errors.Is(err, filestore.ErrUnsupportedFormat) {
		t.Errorf("err = %v", err)
	}
}
