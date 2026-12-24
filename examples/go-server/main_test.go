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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

func TestDemoUserHeader(t *testing.T) {
	for _, tc := range []struct {
		header, want string
	}{
		{"Jane Doe", "Jane Doe"},
		{"Jane%20Doe", "Jane Doe"},
		{"José", "José"},
		{"Jos%C3%A9", "José"},
		{"A+B", "A+B"},
		{"A%2BB", "A+B"},
		{"100%25", "100%"},
		{"Jane%2520Doe", "Jane%20Doe"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-Demo-User", tc.header)
		subj, err := subjectOf(r)
		if err != nil || subj.UserID != tc.want {
			t.Errorf("header %q: user = %q, err = %v, want %q", tc.header, subj.UserID, err, tc.want)
		}
	}
}

func TestDemoUserRejectsInvalidIdentity(t *testing.T) {
	_, api, _ := newDemoServer(t)
	for _, header := range []string{"admin%", "a%ZZ", "%20", "%FF", "a%00b", "a%0Db", "a%C2%85b"} {
		status, _ := api.do(http.MethodGet, "/api/login/status", header, "")
		if status != http.StatusUnauthorized {
			t.Errorf("header %q: login status = %d, want 401", header, status)
		}
	}
}

func TestDemoChecks(t *testing.T) {
	mux := http.NewServeMux()
	mountChecks(mux, nil)
	for _, tc := range []struct {
		user, origin string
		code         int
	}{
		{"", "", 401}, {"bad%XX", "", 401}, {"demo", "https://other.example", 403}, {"demo", "http://example.com", 200},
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
	p, _ := profileset.Lookup("antigravity")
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
			p, _ := profileset.Lookup(ref)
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

func TestRoutingExampleJSONValid(t *testing.T) {
	rf, err := readRoutingFile("routing.example.json")
	if err != nil {
		t.Fatalf("readRoutingFile: %v", err)
	}
	rules, err := model.NewRules(rf.ModelRules...)
	if err != nil {
		t.Fatalf("model.NewRules: %v", err)
	}
	cache, err := modelstore.New(filepath.Join(t.TempDir(), "models"))
	if err != nil {
		t.Fatalf("modelstore.New: %v", err)
	}
	_, err = discovery.New(discovery.Config{
		Accounts: accountmock.New(nil),
		Cache:    cache,
		Runner:   &run.Runner{Runtime: &sandboxmock.Runtime{}},
		Rules:    rules,
		Static:   rf.StaticModels,
	})
	if err != nil {
		t.Fatalf("discovery.New: %v", err)
	}
	// A static list is for one exact version: that of the image, which the profiles are pinned to. agy lists the models of its login itself.
	versions := map[string]string{}
	for _, s := range rf.StaticModels {
		versions[s.CLI] = s.Version
	}
	if _, agy := versions["agy"]; agy || versions["claude"] != pintest.Version("claude_code_notools") || versions["codex"] != pintest.Version("openai_codex_notools") {
		t.Errorf("static versions = %v, want those the text profiles are pinned to and no agy", versions)
	}
	// The effort is part of the names that agy lists, so it decides the tier.
	for _, family := range []string{"gemini-helium", "gemini-4-hydrogen"} {
		for effort, want := range map[string]model.Tier{"low": model.Low, "medium": model.Medium, "high": model.High, "xhigh": model.High} {
			if class, ok := rules.Classify("agy", family+"-"+effort); !ok || class.Tier != want {
				t.Errorf("agy %s-%s: tier = %q, classified = %v, want %q", family, effort, class.Tier, ok, want)
			}
		}
	}
}

// claudeRuntime answers for the pinned claude. Every model but those in works has reached its limit.
type claudeRuntime struct {
	sandboxmock.Runtime
	works []string
	mu    sync.Mutex
	ran   []string
}

func (r *claudeRuntime) Run(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	if slices.Contains(req.Command, "--version") {
		return &sandbox.CommandResult{Stdout: pintest.Version("claude_code_notools") + " (Claude Code)\n"}, nil
	}
	name := ""
	if i := slices.Index(req.Command, "--model"); i >= 0 {
		name = req.Command[i+1]
	}
	r.mu.Lock()
	r.ran = append(r.ran, name)
	r.mu.Unlock()
	out := &sandbox.CommandResult{Stdout: `{"type":"system","subtype":"init","session_id":"s1","model":"` + name + `"}` + "\n"}
	if slices.Contains(r.works, name) {
		out.Stdout += `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]},"session_id":"s1"}` + "\n" +
			`{"type":"result","subtype":"success","is_error":false,"result":"hi","session_id":"s1"}` + "\n"
	} else {
		out.ExitCode = 1
		out.Stdout += `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Claude usage limit reached","session_id":"s1"}` + "\n"
	}
	if req.Output != nil {
		_, _ = io.WriteString(req.Output, out.Stdout)
	}
	return out, nil
}

func TestFableRunsOnlyWhenNamed(t *testing.T) {
	const fable = "claude-fable-5-2"
	rf, err := readRoutingFile("routing.example.json")
	if err != nil {
		t.Fatal(err)
	}
	rt := &claudeRuntime{works: []string{fable}}
	h, client, _, err := newServer(serverConfig{
		rt: rt, data: t.TempDir(), store: accountmock.New(nil), origin: "http://localhost:5173",
		staticModels: rf.StaticModels, modelRules: rf.ModelRules,
	})
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	t.Cleanup(func() { _ = client.Close(context.Background()) })
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	api := apiHelper{t: t, ts: ts, origin: "http://localhost:5173"}
	if status, body := api.do(http.MethodPost, "/api/pool/accounts", "alice", `{"profile":"claude_code","files":{".claude/.credentials.json":"{}"}}`); status != http.StatusCreated {
		t.Fatalf("add account = %d %s", status, body)
	}

	// Fable is the only model that would answer, and still nothing falls back to it.
	status, body := api.do(http.MethodPost, "/api/aicli/ask", "alice", `{"prompt":"hello"}`)
	if status != http.StatusTooManyRequests || len(rt.ran) == 0 || slices.Contains(rt.ran, fable) {
		t.Fatalf("ask without a model = %d %s, ran %q", status, body, rt.ran)
	}

	status, body = api.do(http.MethodGet, "/api/aicli/models?for=ask", "alice", "")
	var choices choiceListDTO
	if err := json.Unmarshal(body, &choices); status != http.StatusOK || err != nil {
		t.Fatalf("GET /models = %d %s, %v", status, body, err)
	}
	var provider, key string
	for _, p := range choices.Providers {
		for _, m := range p.Models {
			if m.RawID == fable {
				provider, key = p.Key, m.Key
			}
		}
	}
	if key == "" {
		t.Fatalf("Fable cannot be chosen: %s", body)
	}
	rt.ran = nil
	status, body = api.do(http.MethodPost, "/api/aicli/ask", "alice", `{"prompt":"hello","selection":{"provider":"`+provider+`","model":"`+key+`"}}`)
	if status != http.StatusOK || !slices.Equal(rt.ran, []string{fable}) {
		t.Errorf("ask for Fable = %d %s, ran %q", status, body, rt.ran)
	}
}

func TestReadRoutingFileRejectsUnknownFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(p, []byte(`{"unknown": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRoutingFile(p); err == nil {
		t.Fatal("expected error for unknown field")
	}
}

type apiHelper struct {
	t      *testing.T
	ts     *httptest.Server
	origin string
}

func (h apiHelper) do(method, path, user, body string) (int, []byte) {
	h.t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, h.ts.URL+path, r)
	if err != nil {
		h.t.Fatal(err)
	}
	if user != "" {
		req.Header.Set("X-Demo-User", user)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if h.origin != "" {
		req.Header.Set("Origin", h.origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.StatusCode, b
}

func (h apiHelper) waitTurnDone(user, convID string, count int) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, body := h.do(http.MethodGet, "/api/aicli/conversations/"+convID+"/events?limit=500", user, "")
		if status != http.StatusOK {
			h.t.Fatalf("events status = %d, body = %s", status, body)
		}
		var page struct {
			Items []struct {
				Kind string `json:"kind"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			h.t.Fatal(err)
		}
		done := 0
		for _, item := range page.Items {
			if item.Kind == "turn.completed" || item.Kind == "turn.failed" || item.Kind == "turn.cancelled" {
				done++
			}
		}
		if done >= count {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("conversation %s did not finish %d turn(s) in time", convID, count)
}

type choiceListDTO struct {
	Providers []struct {
		Name        string `json:"name"`
		Key         string `json:"key"`
		Unavailable string `json:"unavailable"`
		Models      []struct {
			RawID string `json:"rawId"`
			Key   string `json:"key"`
		} `json:"models"`
	} `json:"providers"`
}

func newDemoServer(t *testing.T) (*httptest.Server, apiHelper, *bytes.Buffer) {
	t.Helper()
	store, err := demoStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	handler, client, j, err := newServer(serverConfig{
		rt:     &demoRuntime{},
		data:   t.TempDir(),
		store:  store,
		origin: "http://localhost:5173",
		logger: logger,
	})
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Close(ctx)
	})
	j.RunOnce(t.Context())
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts, apiHelper{t: t, ts: ts, origin: "http://localhost:5173"}, &logs
}

func TestClientAskDefaultAndSelectedRoute(t *testing.T) {
	_, api, logs := newDemoServer(t)

	// Unauthenticated request returns 401.
	if status, _ := api.do(http.MethodGet, "/api/aicli/conversations", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}

	// Prompt with no selection.
	status, body := api.do(http.MethodPost, "/api/aicli/ask", "alice", `{"prompt":"hello auto"}`)
	if status != http.StatusOK {
		t.Fatalf("ask auto = %d %s", status, body)
	}
	var res struct {
		Text  string `json:"text"`
		Route struct {
			Provider string `json:"provider"`
			RawModel string `json:"rawModel"`
		} `json:"route"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "hello auto") || res.Route.Provider == "" || res.Route.RawModel == "" {
		t.Fatalf("unexpected ask result: %+v", res)
	}

	// Fetch choices and ask with an explicit provider + model key.
	status, body = api.do(http.MethodGet, "/api/aicli/models?for=ask", "alice", "")
	if status != http.StatusOK {
		t.Fatalf("GET /models = %d %s", status, body)
	}
	var choices choiceListDTO
	if err := json.Unmarshal(body, &choices); err != nil {
		t.Fatal(err)
	}
	var provKey, modelKey string
	for _, p := range choices.Providers {
		if p.Name == "codex" {
			provKey = p.Key
			for _, m := range p.Models {
				if m.RawID == "demo-codex-mini" {
					modelKey = m.Key
				}
			}
		}
	}
	if provKey == "" || modelKey == "" {
		t.Fatalf("missing codex demo-codex-mini keys in %s", body)
	}
	reqBody := `{"prompt":"hello codex","selection":{"provider":"` + provKey + `","model":"` + modelKey + `"}}`
	status, body = api.do(http.MethodPost, "/api/aicli/ask", "alice", reqBody)
	if status != http.StatusOK {
		t.Fatalf("ask selected = %d %s", status, body)
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	if res.Route.Provider != "codex" || res.Route.RawModel != "demo-codex-mini" {
		t.Fatalf("selected route = %+v, want codex/demo-codex-mini", res.Route)
	}
	if strings.Contains(logs.String(), "unsafe cleanup root") {
		t.Fatalf("janitor rejected cleanup root:\n%s", logs.String())
	}
}

func TestClientChoiceExpiredAfterPolicyChange(t *testing.T) {
	_, api, _ := newDemoServer(t)

	status, body := api.do(http.MethodGet, "/api/aicli/models?for=ask", "alice", "")
	if status != http.StatusOK {
		t.Fatalf("GET /models = %d %s", status, body)
	}
	var choices choiceListDTO
	if err := json.Unmarshal(body, &choices); err != nil {
		t.Fatal(err)
	}
	var provKey string
	for _, p := range choices.Providers {
		if p.Name == "claude" {
			provKey = p.Key
		}
	}
	if provKey == "" {
		t.Fatalf("missing claude key in %s", body)
	}

	// Non-admin alice cannot edit policy; admin can.
	status, body = api.do(http.MethodPatch, "/api/aicli/routing/policy", "alice", `{"revision":0,"set":{"tier":"high"}}`)
	if status != http.StatusForbidden {
		t.Fatalf("alice PATCH policy = %d %s, want 403", status, body)
	}
	status, body = api.do(http.MethodPatch, "/api/aicli/routing/policy", "admin", `{"revision":0,"set":{"tier":"high"}}`)
	if status != http.StatusOK {
		t.Fatalf("admin PATCH policy = %d %s, want 200", status, body)
	}

	// Earlier choice key is now expired.
	status, body = api.do(http.MethodPost, "/api/aicli/ask", "alice", `{"prompt":"stale","selection":{"provider":"`+provKey+`"}}`)
	if status != http.StatusConflict || !strings.Contains(string(body), "choice_expired") {
		t.Fatalf("stale key ask = %d %s, want 409 choice_expired", status, body)
	}
}

func TestClientConversationDuplicateSwitchAndIsolation(t *testing.T) {
	_, api, _ := newDemoServer(t)

	// Unknown task rejected.
	status, body := api.do(http.MethodPost, "/api/aicli/conversations", "alice", `{"task":"unknown"}`)
	if status != http.StatusForbidden {
		t.Fatalf("unknown task create = %d %s, want 403", status, body)
	}
	status, body = api.do(http.MethodPost, "/api/aicli/runs", "alice", `{"task":"unknown","prompt":"hi"}`)
	if status != http.StatusForbidden {
		t.Fatalf("unknown task run = %d %s, want 403", status, body)
	}

	// Fetch job choices to create on claude and switch to codex.
	status, body = api.do(http.MethodGet, "/api/aicli/models?for=jobs", "alice", "")
	if status != http.StatusOK {
		t.Fatalf("GET /models?for=jobs = %d %s", status, body)
	}
	var choices choiceListDTO
	if err := json.Unmarshal(body, &choices); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, p := range choices.Providers {
		keys[p.Name] = p.Key
	}

	// Create conversation on claude.
	status, body = api.do(http.MethodPost, "/api/aicli/conversations", "alice", `{"task":"workspace","selection":{"provider":"`+keys["claude"]+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	var conv struct {
		ID    string `json:"id"`
		Route struct {
			Provider string `json:"provider"`
		} `json:"route"`
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		t.Fatal(err)
	}
	if conv.Route.Provider != "claude" {
		t.Fatalf("initial route = %+v, want claude", conv.Route)
	}

	// Bob cannot view Alice's conversation.
	if status, _ := api.do(http.MethodGet, "/api/aicli/conversations/"+conv.ID, "bob", ""); status != http.StatusNotFound {
		t.Fatalf("bob GET alice conv = %d, want 404", status)
	}

	// Send message and verify duplicate clientMessageId returns 200 with same turn ID.
	status, body = api.do(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/messages", "alice", `{"message":"first","clientMessageId":"m1"}`)
	if status != http.StatusAccepted {
		t.Fatalf("send m1 = %d %s", status, body)
	}
	var firstResp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(body, &firstResp); err != nil {
		t.Fatal(err)
	}
	api.waitTurnDone("alice", conv.ID, 1)

	status, body = api.do(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/messages", "alice", `{"message":"first","clientMessageId":"m1"}`)
	if status != http.StatusOK {
		t.Fatalf("duplicate m1 = %d %s, want 200", status, body)
	}
	var dupResp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(body, &dupResp); err != nil {
		t.Fatal(err)
	}
	if dupResp.Turn.ID != firstResp.Turn.ID {
		t.Fatalf("duplicate returned turn %q, want %q", dupResp.Turn.ID, firstResp.Turn.ID)
	}

	// Switch provider from claude to codex.
	status, body = api.do(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/switch", "alice", `{"selection":{"provider":"`+keys["codex"]+`"}}`)
	if status != http.StatusAccepted {
		t.Fatalf("switch = %d %s", status, body)
	}

	// Next message completes on codex.
	status, body = api.do(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/messages", "alice", `{"message":"after switch","clientMessageId":"m2"}`)
	if status != http.StatusAccepted {
		t.Fatalf("send m2 = %d %s", status, body)
	}
	api.waitTurnDone("alice", conv.ID, 2)

	status, body = api.do(http.MethodGet, "/api/aicli/conversations/"+conv.ID, "alice", "")
	if status != http.StatusOK {
		t.Fatalf("get after switch = %d %s", status, body)
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		t.Fatal(err)
	}
	if conv.Route.Provider != "codex" {
		t.Fatalf("route after switch = %+v, want codex", conv.Route)
	}
}

func TestDemoCodexTurnsShowTheirOwnTokens(t *testing.T) {
	_, api, _ := newDemoServer(t)
	status, body := api.do(http.MethodGet, "/api/aicli/models?for=jobs", "alice", "")
	if status != http.StatusOK {
		t.Fatalf("GET /models?for=jobs = %d %s", status, body)
	}
	var choices choiceListDTO
	if err := json.Unmarshal(body, &choices); err != nil {
		t.Fatal(err)
	}
	var codex string
	for _, p := range choices.Providers {
		if p.Name == "codex" {
			codex = p.Key
		}
	}
	status, body = api.do(http.MethodPost, "/api/aicli/conversations", "alice", `{"task":"workspace","selection":{"provider":"`+codex+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	var conv struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"m1", "m2", "m3"} {
		status, body = api.do(http.MethodPost, "/api/aicli/conversations/"+conv.ID+"/messages", "alice", `{"message":"hi","clientMessageId":"`+id+`"}`)
		if status != http.StatusAccepted {
			t.Fatalf("send %s = %d %s", id, status, body)
		}
		api.waitTurnDone("alice", conv.ID, i+1)
	}

	_, body = api.do(http.MethodGet, "/api/aicli/conversations/"+conv.ID+"/events?limit=500", "alice", "")
	var page struct {
		Items []struct {
			Kind string            `json:"kind"`
			Meta map[string]string `json:"meta"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Items {
		if e.Kind == "turn.completed" {
			got = append(got, e.Meta["total_tokens"])
		}
	}
	if want := []string{"20", "20", "20"}; !slices.Equal(got, want) {
		t.Fatalf("tokens of the turns = %q, want %q", got, want)
	}
}

// A routed request has no task ID, and the demo must still give every conversation a session of its own.
func TestDemoSessionsAreSeparate(t *testing.T) {
	p, _ := profileset.Lookup("openai_codex")
	runner := run.Runner{Runtime: &demoRuntime{}}
	seen := map[string]bool{}
	for _, model := range []string{"demo-codex-mini", "demo-codex-standard"} {
		req := run.Request{Profile: "openai_codex", Command: p.Command, Args: p.Args, Model: model, Prompt: "hi", Workspace: t.TempDir(), SessionDir: t.TempDir(), OnEvent: func(stream.Event) {}}
		res, err := runner.Run(t.Context(), req)
		if err != nil || !strings.HasPrefix(res.FinalMessage, "First turn") || res.Telemetry == nil || res.Telemetry.TokensUsed != 20 {
			t.Fatalf("first turn = %+v, err = %v", res, err)
		}
		if seen[res.SessionID] {
			t.Fatalf("session %q was given twice", res.SessionID)
		}
		seen[res.SessionID] = true
		req.ResumeSessionID = res.SessionID
		res, err = runner.Run(t.Context(), req)
		if err != nil || !strings.HasPrefix(res.FinalMessage, "Session resumed") || res.Telemetry == nil || res.Telemetry.TokensUsed != 40 {
			t.Fatalf("second turn = %+v, err = %v", res, err)
		}
	}
}

func TestClientRunSingleJobCreatesWorkspace(t *testing.T) {
	dataDir := t.TempDir()
	store, err := demoStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	handler, client, j, err := newServer(serverConfig{
		rt:     &demoRuntime{},
		data:   dataDir,
		store:  store,
		origin: "http://localhost:5173",
	})
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	t.Cleanup(func() { _ = client.Close(t.Context()) })
	j.RunOnce(t.Context())
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	api := apiHelper{t: t, ts: ts, origin: "http://localhost:5173"}

	status, body := api.do(http.MethodPost, "/api/aicli/runs", "alice", `{"task":"workspace","prompt":"single job"}`)
	if status != http.StatusOK {
		t.Fatalf("POST /runs = %d %s", status, body)
	}
	runs, err := filepath.Glob(filepath.Join(dataDir, "workspaces", "run-*"))
	if err != nil || len(runs) != 1 {
		t.Fatalf("run workspaces = %v, err = %v, want 1", runs, err)
	}
}

// Jobs that start at the same time share nothing; the race detector watches.
func TestClientRunsJobsAtTheSameTime(t *testing.T) {
	ts, _, _ := newDemoServer(t)
	codes := make(chan int, 6)
	for range cap(codes) {
		go func() {
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/aicli/runs", strings.NewReader(`{"task":"workspace","prompt":"job"}`))
			req.Header.Set("X-Demo-User", "alice")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:5173")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				codes <- 0
				return
			}
			_ = resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	for range cap(codes) {
		if code := <-codes; code != http.StatusOK && code != http.StatusTooManyRequests && code != http.StatusServiceUnavailable {
			t.Errorf("status %d", code)
		}
	}
}

func TestClientPersistsConversationsAcrossRestart(t *testing.T) {
	dataDir := t.TempDir()
	store := accountmock.New(nil)
	rf, err := readRoutingFile("routing.example.json")
	if err != nil {
		t.Fatal(err)
	}

	// Fake runtime answering --version for the pinned claude so discovery serves static_models from filestore.
	rt := &sandboxmock.Runtime{
		Results: []*sandbox.CommandResult{
			{Stdout: pintest.Version("claude_code_notools") + " (Claude Code)\n"},
			{Stdout: pintest.Version("claude_code_notools") + " (Claude Code)\n"},
		},
	}
	start := func() (*httptest.Server, apiHelper, func()) {
		h, client, _, err := newServer(serverConfig{
			rt:           rt,
			data:         dataDir,
			store:        store,
			origin:       "http://localhost:5173",
			staticModels: rf.StaticModels,
			modelRules:   rf.ModelRules,
		})
		if err != nil {
			t.Fatalf("newServer: %v", err)
		}
		ts := httptest.NewServer(h)
		return ts, apiHelper{t: t, ts: ts, origin: "http://localhost:5173"}, func() {
			ts.Close()
			_ = client.Close(context.Background())
		}
	}

	_, api1, close1 := start()
	// Add the account through /api/pool/accounts so discovery.Watch records the sign-in and enables static_models.
	status, body := api1.do(http.MethodPost, "/api/pool/accounts", "alice", `{"profile":"claude_code","apiKey":"fake-key"}`)
	if status != http.StatusCreated {
		close1()
		t.Fatalf("add account = %d %s", status, body)
	}
	status, body = api1.do(http.MethodPost, "/api/aicli/conversations", "alice", `{"task":"workspace","title":"survives restart"}`)
	if status != http.StatusCreated {
		close1()
		t.Fatalf("create = %d %s", status, body)
	}
	var conv struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		close1()
		t.Fatal(err)
	}
	close1()

	// Ensure persistent directories exist and old sessions directory is not created.
	for _, sub := range []string{"models", "routing", "conversations"} {
		if _, err := os.Stat(filepath.Join(dataDir, sub)); err != nil {
			t.Errorf("expected persistent dir %s: %v", sub, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "sessions")); !os.IsNotExist(err) {
		t.Errorf("legacy sessions dir should not exist, err=%v", err)
	}

	// Restart with a fresh server on the same dataDir.
	_, api2, close2 := start()
	defer close2()
	status, body = api2.do(http.MethodGet, "/api/aicli/conversations/"+conv.ID, "alice", "")
	if status != http.StatusOK || !strings.Contains(string(body), "survives restart") {
		t.Fatalf("after restart GET conv = %d %s", status, body)
	}
}

type spyOrphanPruner struct{ calls int }

func (s *spyOrphanPruner) PruneOrphaned(context.Context, time.Duration) (int, error) {
	s.calls++
	return 0, nil
}

func TestOrphanPrunerOffByDefault(t *testing.T) {
	spy := &spyOrphanPruner{}
	store, err := demoStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, client, j, err := newServer(serverConfig{
		rt:      &demoRuntime{},
		data:    t.TempDir(),
		store:   store,
		orphans: spy,
	})
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Close(c)
	}()
	var def serverConfig
	if def.pruneContainers {
		t.Fatal("pruneContainers must default to false")
	}
	j.RunOnce(context.Background())
	if spy.calls != 1 {
		t.Errorf("explicit orphans calls = %d, want 1", spy.calls)
	}
}

func TestDemoDiscoveryIsSimulatedAndFiltersHidden(t *testing.T) {
	dr := &demoRunner{}
	if ev, err := dr.ModelEvidence("claude_code", "9.9.9"); err != nil || ev.Safe {
		t.Fatalf("demo runner must not mark non-demo version safe: %+v, %v", ev, err)
	}
	if ev := dr.Evidence("claude_code", "9.9.9"); ev.Agent || ev.Text {
		t.Fatalf("demo runner must not return evidence for non-demo version: %+v", ev)
	}

	_, api, _ := newDemoServer(t)
	status, body := api.do(http.MethodGet, "/api/pool/models", "alice", "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/pool/models = %d %s", status, body)
	}
	if strings.Contains(string(body), "demo-claude-hidden") || strings.Contains(string(body), "demo-codex-hidden") {
		t.Fatalf("hidden demo model leaked: %s", body)
	}
	var out struct {
		Simulated bool `json:"simulated"`
		Items     []struct {
			AccountID string `json:"accountId"`
			Simulated bool   `json:"simulated"`
			Available bool   `json:"available"`
			Models    []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Simulated {
		t.Errorf("expected simulated=true, got %+v", out)
	}
	foundAliceClaude := false
	for _, it := range out.Items {
		if it.AccountID == "bob-codex" {
			t.Errorf("alice must not see bob's private account models")
		}
		if it.AccountID == "alice-claude" {
			foundAliceClaude = true
			if !it.Simulated || !it.Available || len(it.Models) != 2 {
				t.Errorf("alice-claude catalog = %+v", it)
			}
		}
	}
	if !foundAliceClaude {
		t.Errorf("missing alice-claude in %s", body)
	}
}
