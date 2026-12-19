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

	"github.com/gorilla/websocket"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

func TestDemoChecks(t *testing.T) {
	mux := http.NewServeMux()
	mountChecks(mux, nil)
	for _, tc := range []struct {
		user, origin string
		code         int
	}{
		{"", "", 401}, {"demo", "https://other.example", 403}, {"demo", "http://example.com", 200},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/demo/checks", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-Demo-User", tc.user)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("status %d, want %d", w.Code, tc.code)
		}
		if tc.code != 200 {
			continue
		}
		var checks []checkResult
		if err := json.Unmarshal(w.Body.Bytes(), &checks); err != nil || len(checks) < 11 {
			t.Fatalf("checks = %v, err = %v", checks, err)
		}
		for _, c := range checks {
			if c.Expected != c.Actual {
				t.Errorf("%s got %q, want %q", c.Name, c.Actual, c.Expected)
			}
		}
	}
}

func TestDemoCancelHintArrivesBeforeCompletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p, _ := profile.Lookup("antigravity")
	runner := run.Runner{Runtime: &demoRuntime{}}
	hint := false
	_, _ = runner.Run(ctx, run.Request{
		Profile: "antigravity", Command: p.Command, Args: p.Args, TaskID: "slow", Prompt: "/slow",
		Workspace: t.TempDir(), SessionDir: t.TempDir(),
		OnEvent: func(e stream.Event) {
			if strings.Contains(e.Text, "15 seconds") && ctx.Err() == nil {
				hint = true
				cancel()
			}
		},
	})
	if !hint {
		t.Fatal("the cancellation hint did not reach the client during the turn")
	}
}

func TestDemoTurns(t *testing.T) {
	for _, ref := range []string{"antigravity", "claude_code", "openai_codex"} {
		t.Run(ref, func(t *testing.T) {
			p, _ := profile.Lookup(ref)
			runner := run.Runner{Runtime: &demoRuntime{}}
			seen := map[stream.Kind]bool{}
			req := run.Request{Profile: ref, Command: p.Command, Args: p.Args, TaskID: "demo", Prompt: "/tools", Workspace: t.TempDir(), SessionDir: t.TempDir(), OnEvent: func(e stream.Event) { seen[e.Kind] = true }}
			res, err := runner.Run(t.Context(), req)
			if err != nil || !res.Success || res.SessionID == "" || !seen[stream.KindToolUse] || !seen[stream.KindToolResult] {
				t.Fatalf("tools = %+v, events = %v, err = %v", res, seen, err)
			}
			req.ResumeSessionID, req.Prompt = res.SessionID, "again"
			res, err = runner.Run(t.Context(), req)
			if err != nil || !res.Success || !strings.Contains(res.FinalMessage, "Session resumed") {
				t.Fatalf("resume = %+v, err = %v", res, err)
			}
			req.Prompt = "/expire"
			res, err = runner.Run(t.Context(), req)
			if err != nil || !res.SessionMismatch {
				t.Fatalf("expire = %+v, err = %v", res, err)
			}
		})
	}
}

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
	handler, svc, _, err := newServer(rt, nil, dataDir, "", nil, "", "http://localhost:5173", []string{"antigravity", "claude_code"}, slog.New(slog.DiscardHandler))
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

	h := host{dataDir: t.TempDir(), store: store, pins: &accountPins{}}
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

func TestServerWebSocketLoginSavesCredentialsAndReportsStatus(t *testing.T) {
	dataDir := t.TempDir()
	rt := &sandboxmock.Runtime{
		Interactive: func(_ context.Context, req sandbox.CommandRequest, stdin io.Reader, stdout, _ io.Writer) error {
			buf := make([]byte, 64)
			_, _ = stdin.Read(buf)
			p := filepath.Join(req.Workspace, ".codex", "auth.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte("ws-token"), 0o600); err != nil {
				return err
			}
			_, _ = io.WriteString(stdout, "logged in\r\n")
			return nil
		},
	}

	handler, svc, _, err := newServer(rt, nil, dataDir, "", nil, "", "http://localhost:5173", []string{"antigravity", "openai_codex", "claude_code"}, slog.New(slog.DiscardHandler))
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

	// Mint login ticket.
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/login/ticket", strings.NewReader(`{"profile":"openai_codex"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Demo-User", "alice")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:5173")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("ticket status = %d, body = %s", resp.StatusCode, b)
	}
	var tok struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil || tok.Ticket == "" {
		t.Fatalf("decode ticket: %+v, err=%v", tok, err)
	}

	// Connect via WebSocket.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/login/ws?ticket=" + tok.Ticket
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"http://localhost:5173"}})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer ws.Close()
	if err := ws.WriteMessage(websocket.TextMessage, []byte("exit\r")); err != nil {
		t.Fatal(err)
	}

	var sawExit bool
	for range 10 {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			break
		}
		var frame struct {
			Type    string            `json:"type"`
			Payload map[string]string `json:"payload"`
		}
		if json.Unmarshal(msg, &frame) == nil && frame.Type == "exit" {
			if frame.Payload != nil || bytes.Contains(msg, []byte("ws-token")) {
				t.Fatal("captured login returned to browser")
			}
			sawExit = true
			break
		}
	}
	if !sawExit {
		t.Fatal("did not receive exit frame over WebSocket")
	}

	// Verify status endpoint lists the saved file name (and never secrets).
	sReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/login/status", nil)
	sReq.Header.Set("X-Demo-User", "alice")
	sResp, err := http.DefaultClient.Do(sReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sResp.Body.Close()
	var statusBody struct {
		Files []string `json:"files"`
	}
	if err := json.NewDecoder(sResp.Body).Decode(&statusBody); err != nil {
		t.Fatal(err)
	}
	if len(statusBody.Files) != 1 || statusBody.Files[0] != ".codex/auth.json" {
		t.Errorf("status files = %v, want [.codex/auth.json]", statusBody.Files)
	}
}

// A refreshed login goes back to the account the turn ran with, even after that account was
// disabled, and never over another account; a replaced account is not overwritten.
func TestSaveCredentialsGoesToTheResolvedAccount(t *testing.T) {
	ctx := context.Background()
	store, err := filestore.New(filepath.Join(t.TempDir(), "store"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, tok string, prio int) {
		t.Helper()
		acc := account.Account{ID: id, Provider: "cli:codex", Profile: "openai_codex", Priority: prio}
		if _, err := store.Put(ctx, acc, &account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte(tok)}}, account.PutCreate); err != nil {
			t.Fatal(err)
		}
	}
	mk("a", "tok-a", 0)
	mk("b", "tok-b", 1)
	tokenOf := func(id string) string {
		t.Helper()
		_, c, err := store.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return string(c.Files[".codex/auth.json"])
	}
	h := host{dataDir: t.TempDir(), store: store, pins: &accountPins{}}
	conv := conversation.Conversation{ID: "c1", Profile: "openai_codex"}
	req, err := h.Resolve(ctx, "alice", conv)
	if err != nil || req.CredentialFiles[".codex/auth.json"] != "tok-a" {
		t.Fatalf("Resolve = %v, %v, want account a", req.CredentialFiles, err)
	}

	// a is disabled while the CLI runs; its refreshed login must still go to a, not to b.
	accA, credsA, _ := store.Get(ctx, "a")
	accA.Disabled = true
	if _, err := store.Put(ctx, accA, &credsA, account.PutReplace); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveCredentials(ctx, "alice", conv, map[string]string{".codex/auth.json": "tok-a2"}); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	if tokenOf("a") != "tok-a2" || tokenOf("b") != "tok-b" {
		t.Errorf("a = %q, b = %q, want tok-a2 and tok-b", tokenOf("a"), tokenOf("b"))
	}

	// a's login is replaced by an operator during the next turn: the stale refresh is dropped.
	if _, err := h.Resolve(ctx, "alice", conversation.Conversation{ID: "c2", Profile: "openai_codex"}); err != nil {
		t.Fatalf("Resolve c2: %v", err) // a is disabled, so this turn runs with b
	}
	replaced, _, _ := store.Get(ctx, "b")
	if _, err := store.Put(ctx, replaced, &account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte("tok-b-new")}}, account.PutReplace); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveCredentials(ctx, "alice", conversation.Conversation{ID: "c2", Profile: "openai_codex"}, map[string]string{".codex/auth.json": "stale"}); err == nil {
		t.Error("a refresh of a replaced account was saved over it")
	}
	if tokenOf("b") != "tok-b-new" {
		t.Errorf("b = %q, want the operator's replacement", tokenOf("b"))
	}
	// A conversation that never resolved an account saves nothing.
	if err := h.SaveCredentials(ctx, "alice", conversation.Conversation{ID: "unknown", Profile: "openai_codex"}, map[string]string{"x": "y"}); err == nil {
		t.Error("SaveCredentials without a resolved account succeeded")
	}
}
