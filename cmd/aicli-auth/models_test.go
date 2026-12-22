package main

import (
	"path/filepath"
	"testing"

	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
)

func TestSignInStartsAModelList(t *testing.T) {
	r := newRig(t)
	r.stdin = apiKey
	dir := filepath.Join(t.TempDir(), "models")
	if code := r.run("--models", dir, "add-key", "--profile", "openai_codex", "--id", "a"); code != exitOK {
		t.Fatalf("exit %d: %s", code, r.errOut.String())
	}
	a, _ := r.get("a")
	login, ok := discovery.LoginOf(a)
	if !ok {
		t.Fatalf("no login: %+v", a)
	}
	cache, err := modelstore.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rec, err := cache.Get(t.Context(), login); err != nil || rec.History.State != discovery.NeverDiscovered {
		t.Errorf("after the sign-in: %+v, %v", rec, err)
	}
	if code := r.run("--models", dir, "remove", "--id", "a"); code != exitOK {
		t.Fatalf("exit %d: %s", code, r.errOut.String())
	}
	if _, err := cache.Get(t.Context(), login); err == nil {
		t.Error("the list outlived the account")
	}
	if code := r.run("--models", "relative", "list"); code != exitUsageErr {
		t.Errorf("a relative directory: exit %d", code)
	}
}
