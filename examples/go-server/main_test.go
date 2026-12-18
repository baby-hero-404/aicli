package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

func TestReadFilesSkipsSymlinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gemini", "creds.json"), []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	got, err := readFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[".gemini/creds.json"] != "c" {
		t.Errorf("readFiles = %v", got)
	}
	if none, err := readFiles(""); err != nil || none != nil {
		t.Errorf("readFiles(\"\") = %v, %v", none, err)
	}
}

func TestHostResolveAndSaveCredentials(t *testing.T) {
	dataDir := t.TempDir()
	credDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(credDir, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, ".gemini", "creds.json"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := host{dataDir: dataDir, credDir: credDir}
	conv := conversation.Conversation{ID: "conv-1", Profile: "antigravity"}

	req, err := h.Resolve(context.Background(), "alice", conv)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !filepath.IsAbs(req.Workspace) || !filepath.IsAbs(req.SessionDir) {
		t.Errorf("paths must be absolute: workspace=%q session=%q", req.Workspace, req.SessionDir)
	}
	if req.CredentialFiles[".gemini/creds.json"] != "old" {
		t.Errorf("CredentialFiles = %v", req.CredentialFiles)
	}

	if err := h.SaveCredentials(context.Background(), "alice", conv, map[string]string{
		".gemini/creds.json": "new",
	}); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	req2, err := h.Resolve(context.Background(), "alice", conv)
	if err != nil {
		t.Fatalf("Resolve after save: %v", err)
	}
	if req2.CredentialFiles[".gemini/creds.json"] != "new" {
		t.Errorf("refreshed CredentialFiles = %v", req2.CredentialFiles)
	}
}

func TestServerEndToEndWithMockRuntime(t *testing.T) {
	dataDir := t.TempDir()
	credDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(credDir, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, ".gemini", "creds.json"), []byte("initial-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	const agyStream = `{"event":"init","conversation_id":"agy-sess-1","init":{}}` + "\n" +
		`{"event":"result","result":{"conversation_id":"agy-sess-1","status":"SUCCESS","response":"hello back\n","num_turns":1}}` + "\n"

	rt := &sandboxmock.Runtime{
		Results: []*sandbox.CommandResult{{
			Stdout:                 agyStream,
			UpdatedCredentialFiles: map[string]string{sandbox.HomeDir + "/.gemini/creds.json": "refreshed-token"},
		}},
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))

	handler, svc, j, err := newServer(rt, nil, dataDir, credDir, nil, "", "http://localhost:5173", nil, logger)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	}()

	// Janitor filesystem roots must be accepted (no ErrUnsafeRoot warnings/errors).
	j.RunOnce(context.Background())
	if strings.Contains(logs.String(), "unsafe cleanup root") {
		t.Fatalf("janitor rejected cleanup root:\n%s", logs.String())
	}

	ts := httptest.NewServer(handler)
	defer ts.Close()

	doReq := func(method, path, user, body string) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if user != "" {
			req.Header.Set("X-Demo-User", user)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:5173")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}

	// Unauthenticated request must return 401.
	if status, _ := doReq(http.MethodGet, "/api/aicli/conversations", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}

	// Create conversation.
	status, body := doReq(http.MethodPost, "/api/aicli/conversations", "alice", `{"profile":"antigravity"}`)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", status, body)
	}
	var conv struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		t.Fatal(err)
	}

	// Send a message.
	status, body = doReq(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/messages", "alice", `{"message":"hi","clientMessageId":"m1"}`)
	if status != http.StatusAccepted {
		t.Fatalf("send status = %d, body = %s", status, body)
	}

	// Poll events until turn.completed.
	var completed bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, body = doReq(http.MethodGet, "/api/aicli/conversations/"+conv.ID+"/events", "alice", "")
		if status != http.StatusOK {
			t.Fatalf("events status = %d, body = %s", status, body)
		}
		var page struct {
			Items []struct {
				Kind string `json:"kind"`
				Text string `json:"text"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.Kind == "turn.completed" {
				completed = true
			}
		}
		if completed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !completed {
		t.Fatalf("turn did not complete; last events = %s; logs = %s", body, logs.String())
	}

	// Verify sandboxmock saw absolute workspace & session mounts and credentials were saved back.
	reqs := rt.Requests()
	if len(reqs) != 1 {
		t.Fatalf("runtime requests = %d, want 1", len(reqs))
	}
	if !filepath.IsAbs(reqs[0].Workspace) {
		t.Errorf("runtime Workspace not absolute: %q", reqs[0].Workspace)
	}
	if sessHost := reqs[0].SessionMounts[sandbox.HomeDir+"/.gemini"]; !filepath.IsAbs(sessHost) {
		t.Errorf("runtime session mount not absolute: %q", sessHost)
	}
	saved, err := os.ReadFile(filepath.Join(credDir, ".gemini", "creds.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != "refreshed-token" {
		t.Errorf("saved credential = %q, want %q", saved, "refreshed-token")
	}
}

func TestServerSupportsClaudeProfileAndToolDenied(t *testing.T) {
	dataDir := t.TempDir()
	const claudeDenied = `{"type":"system","subtype":"init","session_id":"sess-2"}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_9","name":"Bash","input":{"command":"rm -rf /"}}]},"session_id":"sess-2"}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_9","content":[{"type":"text","text":"Permission denied"}],"is_error":true}]},"session_id":"sess-2"}` + "\n" +
		`{"type":"result","subtype":"success","is_error":false,"result":"I could not.","session_id":"sess-2","usage":{"input_tokens":10,"output_tokens":5},"permission_denials":[{"tool_name":"Bash","tool_use_id":"toolu_9","tool_input":{"command":"rm -rf /"}}]}` + "\n"

	rt := &sandboxmock.Runtime{
		Results: []*sandbox.CommandResult{{Stdout: claudeDenied}},
	}
	handler, svc, _, err := newServer(rt, nil, dataDir, "", nil, "", "http://localhost:5173", nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	}()

	ts := httptest.NewServer(handler)
	defer ts.Close()

	doReq := func(method, path, body string) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Demo-User", "alice")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:5173")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}

	status, body := doReq(http.MethodPost, "/api/aicli/conversations", `{"profile":"claude_code"}`)
	if status != http.StatusCreated {
		t.Fatalf("create claude_code status = %d, body = %s", status, body)
	}
	var conv struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		t.Fatal(err)
	}

	status, body = doReq(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/messages", `{"message":"try","clientMessageId":"m1"}`)
	if status != http.StatusAccepted {
		t.Fatalf("send status = %d, body = %s", status, body)
	}

	var deniedSeen bool
	var completed bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, body = doReq(http.MethodGet, "/api/aicli/conversations/"+conv.ID+"/events", "")
		var page struct {
			Items []struct {
				Kind string `json:"kind"`
				Tool *struct {
					Name   string `json:"name"`
					Denied bool   `json:"denied"`
				} `json:"tool"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.Tool != nil && item.Tool.Denied && item.Tool.Name == "Bash" {
				deniedSeen = true
			}
			if item.Kind == "turn.completed" {
				completed = true
			}
		}
		if completed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !completed || !deniedSeen {
		t.Fatalf("completed=%v deniedSeen=%v events=%s", completed, deniedSeen, body)
	}

	status, expBody := doReq(http.MethodGet, "/api/aicli/conversations/"+conv.ID+"/export?format=json", "")
	if status != http.StatusOK || !strings.Contains(string(expBody), `"denied": true`) {
		t.Fatalf("export json status=%d body=%s", status, expBody)
	}
}

func TestHostResolveAndSaveCredentialsWithAccountStore(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "store")
	store, err := filestore.New(storeDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	acc := account.Account{
		ID:       "codex-1",
		Provider: "cli:codex",
		Profile:  "openai_codex",
	}
	if _, err := store.Put(context.Background(), acc, &account.Credentials{
		Files: map[string][]byte{".codex/auth.json": []byte("tok-1")},
		Env:   map[string]string{"CODEX_API_KEY": "sk-test"},
	}, account.PutCreate); err != nil {
		t.Fatal(err)
	}

	h := host{dataDir: t.TempDir(), store: store}
	conv := conversation.Conversation{ID: "conv-codex", Profile: "openai_codex"}

	req, err := h.Resolve(context.Background(), "alice", conv)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if req.CredentialFiles[".codex/auth.json"] != "tok-1" || req.CredentialEnv["CODEX_API_KEY"] != "sk-test" {
		t.Fatalf("unexpected resolved credentials: files=%v env=%v", req.CredentialFiles, req.CredentialEnv)
	}

	if err := h.SaveCredentials(context.Background(), "alice", conv, map[string]string{
		".codex/auth.json": "tok-2",
	}); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	req2, err := h.Resolve(context.Background(), "alice", conv)
	if err != nil {
		t.Fatalf("Resolve after save: %v", err)
	}
	if req2.CredentialFiles[".codex/auth.json"] != "tok-2" {
		t.Errorf("refreshed CredentialFiles = %v", req2.CredentialFiles)
	}
}

type fakeTerm struct{}

func (fakeTerm) Stdin() io.Reader                    { return strings.NewReader("") }
func (fakeTerm) Stdout() io.Writer                   { return io.Discard }
func (fakeTerm) Resize() <-chan sandbox.TerminalSize { return nil }

func TestRunLoginSavesCapturedCredentials(t *testing.T) {
	credDir := filepath.Join(t.TempDir(), "creds")
	rt := &sandboxmock.Runtime{
		Interactive: func(_ context.Context, req sandbox.CommandRequest, _ io.Reader, _, _ io.Writer) error {
			p := filepath.Join(req.Workspace, ".codex", "auth.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			return os.WriteFile(p, []byte("captured-token"), 0o600)
		},
	}

	var out bytes.Buffer
	if err := runLogin(context.Background(), rt, "openai_codex", credDir, fakeTerm{}, &out); err != nil {
		t.Fatalf("runLogin: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(credDir, ".codex", "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "captured-token" {
		t.Errorf("captured file = %q, want %q", got, "captured-token")
	}
	if !strings.Contains(out.String(), "-credentials "+credDir) {
		t.Errorf("output missing next step command: %q", out.String())
	}
}
