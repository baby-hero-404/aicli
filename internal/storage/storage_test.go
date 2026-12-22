package storage_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/baby-hero-404/aicli/internal/storage"
)

var things = storage.Format{Kind: "things", Version: 2, Foreign: func(n string) bool { return strings.HasSuffix(n, ".old") }}

const good = `{"kind":"things","version":2}`

// snapshot returns the names and contents in dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = string(b)
	}
	return out
}

func TestOpen(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string // nil: the directory does not exist
		ok    bool
	}{
		{"missing directory", nil, true},
		{"empty directory", map[string]string{}, true},
		{"temporary marker of a crashed start", map[string]string{storage.MarkerName + ".tmp123": "{"}, true},
		{"current format", map[string]string{storage.MarkerName: good, "a.new": "x"}, true},
		{"unmarked with an old record", map[string]string{"a.old": "x"}, false},
		{"unmarked with anything else", map[string]string{"notes.txt": "x"}, false},
		{"mixed with old records", map[string]string{storage.MarkerName: good, "a.old": "x"}, false},
		{"older version", map[string]string{storage.MarkerName: `{"kind":"things","version":1}`}, false},
		{"newer version", map[string]string{storage.MarkerName: `{"kind":"things","version":3}`}, false},
		{"another kind", map[string]string{storage.MarkerName: `{"kind":"others","version":2}`}, false},
		{"damaged marker", map[string]string{storage.MarkerName: "{"}, false},
		{"empty marker", map[string]string{storage.MarkerName: ""}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "parent", "store")
			if tt.files != nil {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				for name, content := range tt.files {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			err := storage.Open(dir, things)
			got := snapshot(t, dir)
			if tt.ok {
				if err != nil {
					t.Fatal(err)
				}
				if strings.TrimSpace(got[storage.MarkerName]) != good {
					t.Errorf("marker = %q", got[storage.MarkerName])
				}
				if err := storage.Open(dir, things); err != nil {
					t.Errorf("second open: %v", err)
				}
				return
			}
			if !errors.Is(err, storage.ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
			if len(got) != len(tt.files) {
				t.Errorf("a refused directory was changed: %v", got)
			}
			for name, want := range tt.files {
				if got[name] != want {
					t.Errorf("%s = %q, want %q", name, got[name], want)
				}
			}
		})
	}
}

func TestOpen_RefusesUnsafeDirectories(t *testing.T) {
	base := t.TempDir()
	open, link, file := filepath.Join(base, "open"), filepath.Join(base, "link"), filepath.Join(base, "file")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"relative", open, link, file} {
		if err := storage.Open(dir, things); err == nil {
			t.Errorf("%s was accepted", dir)
		}
	}
	if got := snapshot(t, open); len(got) != 0 {
		t.Errorf("a refused directory was written to: %v", got)
	}
	marked := filepath.Join(base, "marked")
	if err := os.Mkdir(marked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(marked, storage.MarkerName)); err != nil {
		t.Fatal(err)
	}
	if err := storage.Open(marked, things); !errors.Is(err, storage.ErrUnsupported) {
		t.Errorf("a symbolic link as marker: err = %v", err)
	}
}

// Processes starting together on a new directory all open it, even when one writes at once.
func TestOpen_Concurrently(t *testing.T) {
	for range 20 {
		dir := filepath.Join(t.TempDir(), "store")
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := storage.Open(dir, things); err != nil {
					t.Error(err)
					return
				}
				if err := os.WriteFile(filepath.Join(dir, string(rune('a'+i))+".new"), nil, 0o600); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
}
