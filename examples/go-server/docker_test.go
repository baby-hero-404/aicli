package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
)

// The server as `make try` assembles it, with a made-up API key: an account added in the UI is
// stored, and the housekeeping looks at its models without sending the key anywhere.
func TestDockerServerWithAnAccountStore(t *testing.T) {
	if os.Getenv("AICLI_DOCKER_TESTS") != "1" {
		t.Skip("set AICLI_DOCKER_TESTS=1 to run Docker integration tests")
	}
	data := t.TempDir()
	rt, err := dockerrt.New(dockerrt.Config{Image: os.Getenv("AICLI_TEST_IMAGE"), WorkspaceRoot: filepath.Join(data, "workspaces")})
	if err != nil {
		t.Fatal(err)
	}
	store := accountmock.New(nil)
	// No orphans: pruning would reach containers of other programs on this machine.
	h, client, j, err := newServer(serverConfig{data: data, rt: rt, store: store, profiles: []string{"claude_code", "openai_codex"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close(t.Context()) }()
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/pool/accounts", strings.NewReader(`{"profile":"claude_code","apiKey":"made-up"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Demo-User", "alice")
	req.Header.Set("Origin", srv.URL)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create: %s", res.Status)
	}
	j.RunOnce(t.Context())
	accs, err := store.List(t.Context(), account.Filter{})
	if err != nil || len(accs) != 1 || !accs[0].LastSelectedAt.IsZero() {
		t.Fatalf("accounts = %+v, %v; want one that no CLI was started with", accs, err)
	}
	files, err := filepath.Glob(filepath.Join(data, "models", accs[0].ID+"@*.models"))
	if err != nil || len(files) != 1 {
		t.Fatalf("model records = %v, %v", files, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(b), `"last_error":"unverified"`) || strings.Contains(string(b), "made-up") {
		t.Errorf("record = %s, %v", b, err)
	}
}
