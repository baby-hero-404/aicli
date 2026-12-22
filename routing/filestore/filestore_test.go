//go:build unix

package filestore_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/routing/filestore"
	"github.com/baby-hero-404/aicli/routing/storetest"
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
	dirs := map[routing.PolicyStore]string{}
	storetest.Run(t, func(t *testing.T) routing.PolicyStore {
		dir := filepath.Join(t.TempDir(), "routing")
		s := open(t, dir)
		dirs[s] = dir
		return s
	}, func(t *testing.T, s routing.PolicyStore) routing.PolicyStore { return open(t, dirs[s]) })
}

func TestUnreadableSettingsAreNotEmpty(t *testing.T) {
	for name, content := range map[string]string{
		"cut":           `{"revision":1,"sett`,
		"unknown field": `{"revision":1,"settings":{"forbid_everything":true}}`,
		"no revision":   `{"settings":{}}`,
		"of a subject":  `{"subject":"alice","revision":1,"settings":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "routing")
			s := open(t, dir)
			if err := os.WriteFile(filepath.Join(dir, "policy.settings"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Load(t.Context(), routing.Scope{}); !errors.Is(err, routing.ErrCorruptSettings) {
				t.Errorf("Load: %v", err)
			}
			if _, err := s.Save(t.Context(), routing.Scope{}, routing.Settings{}, 0); !errors.Is(err, routing.ErrCorruptSettings) {
				t.Errorf("Save: %v", err)
			}
		})
	}
}

func TestForeignDirectoryIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.settings"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := filestore.New(dir); !errors.Is(err, filestore.ErrUnsupportedFormat) {
		t.Errorf("New: %v", err)
	}
	if got, _ := os.ReadDir(dir); len(got) != 1 {
		t.Errorf("%d files", len(got))
	}
}
