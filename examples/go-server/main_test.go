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

	handler, svc, j, err := newServer(serverConfig{rt: rt, data: dataDir, creds: credDir, origin: "http://localhost:5173", logger: logger})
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
	handler, svc, _, err := newServer(serverConfig{rt: rt, data: dataDir, origin: "http://localhost:5173", profiles: []string{"antigravity", "claude_code"}})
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

	handler, svc, _, err := newServer(serverConfig{rt: rt, data: dataDir, origin: "http://localhost:5173", profiles: []string{"antigravity", "openai_codex", "claude_code"}})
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

// S8.5: with an account store every turn leases through the pool, by the user's rights: alice
// spends her private account first, a quota moves her next turn to the shared pool, and the
// account API shows each user only what they may see.
func TestServerTurnsUseThePoolByUser(t *testing.T) {
	ctx := context.Background()
	store, err := demoStore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	handler, svc, _, err := newServer(serverConfig{
		rt: &demoRuntime{}, data: t.TempDir(), store: store, origin: "http://localhost:5173",
		profiles: []string{"antigravity", "claude_code"}, models: map[string][]string{"claude_code": {"sonnet"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Close(c)
	})
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	call := func(user, method, path, body string, out any) int {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rd)
		req.Header.Set("X-Demo-User", user)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			_ = json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}
	// turn sends msg and returns the meta of that turn's terminal event.
	sent := 0
	turn := func(user, conv, msg, cid string) map[string]string {
		t.Helper()
		if code := call(user, "POST", "/api/aicli/conversations/"+conv+"/messages", `{"message":"`+msg+`","clientMessageId":"`+cid+`"}`, nil); code != http.StatusAccepted {
			t.Fatalf("send: %d", code)
		}
		sent++
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			var page struct {
				Items []struct {
					Kind string
					Meta map[string]string
				}
			}
			call(user, "GET", "/api/aicli/conversations/"+conv+"/events?limit=500", "", &page)
			var ends []map[string]string
			for _, e := range page.Items {
				if e.Kind == "turn.completed" || e.Kind == "turn.failed" || e.Kind == "turn.cancelled" {
					ends = append(ends, e.Meta)
				}
			}
			if len(ends) >= sent {
				return ends[sent-1]
			}
		}
		t.Fatal("the turn did not finish")
		return nil
	}

	var conv struct{ ID, Model string }
	if code := call("alice", "POST", "/api/aicli/conversations", `{"profile":"claude_code","model":"sonnet"}`, &conv); code != http.StatusCreated || conv.Model != "sonnet" {
		t.Fatalf("create: %d %+v", code, conv)
	}
	if m := turn("alice", conv.ID, "hello", "c1"); m["account_id"] != "alice-claude" {
		t.Errorf("first turn ran on %q, want alice-claude", m["account_id"])
	}
	if m := turn("alice", conv.ID, "/quota", "c2"); m["failure"] != "quota_exceeded" {
		t.Errorf("quota turn = %v", m)
	}
	if m := turn("alice", conv.ID, "again", "c3"); m["account_id"] != "pool-claude-1" {
		t.Errorf("after the quota alice ran on %q, want pool-claude-1", m["account_id"])
	}

	var list struct{ Items []struct{ ID string } }
	call("carol", "GET", "/api/pool/accounts", "", &list)
	for _, it := range list.Items {
		if !strings.HasPrefix(it.ID, "pool-") {
			t.Errorf("carol sees %s", it.ID)
		}
	}
	if code := call("bob", "PATCH", "/api/pool/accounts/alice-claude", `{"label":"x"}`, nil); code != http.StatusNotFound {
		t.Errorf("bob edits alice's account: %d", code)
	}
}
