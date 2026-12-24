package hostsetup_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/internal/hostsetup"
	"github.com/baby-hero-404/aicli/routing"
)

func TestFilesKeepWhatWasSaved(t *testing.T) {
	dir := t.TempDir()
	first, err := hostsetup.Files(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Policy.Save(t.Context(), routing.Scope{}, routing.Settings{Provider: new("codex")}, 0); err != nil {
		t.Fatal(err)
	}
	again, err := hostsetup.Files(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Policy.Load(t.Context(), routing.Scope{}); err != nil || got.Settings.Provider == nil || *got.Settings.Provider != "codex" {
		t.Errorf("got %+v, %v", got, err)
	}
	if again.Models == nil || again.Conversations == nil {
		t.Errorf("a store is missing: %+v", again)
	}
}

// Every store is under its own name, so an error says which one it is about.
func TestFilesSayWhatCannotBeOpened(t *testing.T) {
	for _, part := range hostsetup.Parts() {
		t.Run(part, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, part), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := hostsetup.Files(dir); err == nil || !strings.Contains(err.Error(), part) {
				t.Errorf("got %v", err)
			}
		})
	}
}
