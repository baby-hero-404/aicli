package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/aiclimock"
	"github.com/baby-hero-404/aicli/run"
)

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// about returns the records of one request.
func (l *logBuffer) about(t *testing.T, id string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for line := range strings.Lines(l.buf.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		if rec["request_id"] == id {
			out = append(out, rec)
		}
	}
	return out
}

func newLogged(t *testing.T, change func(*Config)) (*aiclimock.Host, http.Handler, *logBuffer) {
	t.Helper()
	l := &logBuffer{}
	log := slog.New(slog.NewJSONHandler(l, nil))
	host := aiclimock.New(t, func(c *aicli.Config) { c.Logger = log })
	cfg := Config{
		Client: host.Client, AllowNoOrigin: true, SendsPerMinute: 1000,
		Logger: log,
		Subject: func(r *http.Request) (account.Subject, error) {
			if u := r.Header.Get("X-User"); u != "mallory" {
				return account.Subject{UserID: u}, nil
			}
			return account.Subject{UserID: "mallory"}, errors.New("bad session")
		},
	}
	if change != nil {
		change(&cfg)
	}
	h, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return host, h, l
}

func ask(h http.Handler, headers map[string]string) *httptest.ResponseRecorder {
	return post(h, "/ask", `{"prompt":"PROMPT"}`, headers)
}

func post(h http.Handler, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-User", "alice")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEveryAnswerHasARequestIDAndOneRecord(t *testing.T) {
	quota := func(run.OneShotRequest) *run.OneShotResult { return &run.OneShotResult{ErrorKind: run.ErrorKindQuota} }
	for _, tt := range []struct {
		name     string
		change   func(*Config)
		answer   func(run.OneShotRequest) *run.OneShotResult
		headers  map[string]string
		status   int
		code     string
		attempts int
	}{
		{name: "an answer", status: 200, attempts: 1},
		{name: "quota", answer: quota, status: 429, code: "quota_exhausted", attempts: 5},
		{name: "not signed in", headers: map[string]string{"X-User": "mallory"}, status: 401, code: "unauthenticated"},
		{name: "another origin", headers: map[string]string{"Origin": "https://evil.example"}, status: 403, code: "origin_not_allowed"},
		{name: "a code that is rewritten", headers: map[string]string{"Content-Type": "text/plain"}, status: 415, code: "invalid_request"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host, h, l := newLogged(t, tt.change)
			host.Runner.Ask = tt.answer
			w := ask(h, tt.headers)
			id := w.Header().Get("X-Request-ID")
			if w.Code != tt.status || len(id) != 32 {
				t.Fatalf("%d, ID %q: %s", w.Code, id, w.Body)
			}
			var body struct {
				Error struct{ Code, RequestID string }
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tt.code != "" && (body.Error.Code != tt.code || body.Error.RequestID != id) {
				t.Errorf("body %s, ID %s", w.Body, id)
			}
			// What the CLI did to a login is not about the answer.
			recs := slices.DeleteFunc(l.about(t, id), func(r map[string]any) bool { return r["msg"] == "account: state" })
			if len(recs) != tt.attempts+1 {
				t.Fatalf("records %v", recs)
			}
			for _, rec := range recs[:tt.attempts] {
				if rec["msg"] != "dispatch: attempt" {
					t.Errorf("record %v", rec)
				}
			}
			last := recs[tt.attempts]
			code, _ := last["code"].(string)
			attempts, _ := last["attempts"].(float64)
			if last["msg"] != "http: request" || last["route"] != "POST /ask" || last["status"] != float64(tt.status) || code != tt.code || int(attempts) != tt.attempts {
				t.Errorf("record %v", last)
			}
			if s := l.buf.String(); strings.Contains(s, "mallory") || strings.Contains(s, "PROMPT") {
				t.Errorf("the log says too much: %s", s)
			}
		})
	}
}

func TestOnlyTheHostChoosesARequestID(t *testing.T) {
	headers := map[string]string{"X-Request-ID": "chosen"}
	_, h, _ := newLogged(t, nil)
	if id := ask(h, headers).Header().Get("X-Request-ID"); id == "chosen" || id == "" {
		t.Errorf("a client chose the ID: %q", id)
	}
	_, h, _ = newLogged(t, func(c *Config) { c.RequestID = func(r *http.Request) string { return r.Header.Get("X-Request-ID") } })
	if id := ask(h, headers).Header().Get("X-Request-ID"); id != "chosen" {
		t.Errorf("the host's ID was not used: %q", id)
	}
}

func TestRequestsAtOnceKeepTheirOwnIDs(t *testing.T) {
	_, h, l := newLogged(t, nil)
	ids := make([]string, 30)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() { ids[i] = ask(h, nil).Header().Get("X-Request-ID") })
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, id := range ids {
		// The logins are shared, so a call may also have passed over a busy one.
		requests, runs := 0, map[any]bool{}
		for _, rec := range l.about(t, id) {
			if rec["msg"] == "http: request" {
				requests++
			} else {
				runs[rec["run_id"]] = true
			}
		}
		if seen[id] || requests != 1 || len(runs) != 1 {
			t.Errorf("ID %s: %v", id, l.about(t, id))
		}
		seen[id] = true
	}
}

// A turn goes on after its request was answered, and is still found by the ID of that request.
func TestATurnKeepsTheIDOfItsRequest(t *testing.T) {
	_, h, l := newLogged(t, nil)
	var c struct{ ID string }
	created := post(h, "/conversations", `{"task":"repo"}`, nil)
	if err := json.Unmarshal(created.Body.Bytes(), &c); err != nil || c.ID == "" {
		t.Fatal(created.Body)
	}
	sent := post(h, "/conversations/"+c.ID+"/messages", `{"message":"PROMPT","clientMessageId":"m1"}`, nil)
	if sent.Code != http.StatusAccepted {
		t.Fatal(sent.Body)
	}
	id := sent.Header().Get("X-Request-ID")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		for _, rec := range l.about(t, id) {
			if rec["conversation_id"] == c.ID && rec["outcome"] == "completed" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no record of the end of the turn with ID %s: %s", id, l.buf.String())
		}
	}
}

// The history names the request of each message, so that a page can show it with a turn that failed later.
func TestAMessageNamesItsRequest(t *testing.T) {
	_, h, _ := newLogged(t, nil)
	var c struct{ ID string }
	if err := json.Unmarshal(post(h, "/conversations", `{"task":"repo"}`, nil).Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	id := post(h, "/conversations/"+c.ID+"/messages", `{"message":"PROMPT","clientMessageId":"m1"}`, nil).Header().Get("X-Request-ID")
	r := httptest.NewRequest("GET", "/conversations/"+c.ID+"/events", nil)
	r.Header.Set("X-User", "alice")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var page struct {
			Items []struct {
				Kind string
				Meta map[string]string
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 0 {
			if first := page.Items[0]; first.Kind != "user.message" || id == "" || first.Meta["request_id"] != id {
				t.Errorf("first event %+v, want request %s", first, id)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no events")
		}
	}
}

// The caller may see what was tried and why it moved on, but not on which account.
func TestAnswersListTheAttempts(t *testing.T) {
	type attempt struct{ Provider, RawModel, Reason, StartedAt string }
	brief := func(list []attempt) string {
		var out []string
		for _, a := range list {
			out = append(out, a.Provider+"/"+a.RawModel+"="+a.Reason)
			if a.StartedAt == "" {
				t.Errorf("no start in %+v", a)
			}
		}
		return strings.Join(out, " ")
	}
	const codex = "codex/brook=quota_exhausted codex/atlas=quota_exhausted codex/reed=quota_exhausted"
	for _, tt := range []struct {
		name, limited string
		status        int
		want          string
	}{
		{"moved on", "openai_codex", 200, codex + " claude/spring="},
		{"failed", "", 429, codex + " claude/spring=quota_exhausted claude/atlas-v2=quota_exhausted"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host, h, _ := newLogged(t, nil)
			host.Runner.Ask = func(r run.OneShotRequest) *run.OneShotResult {
				if strings.HasPrefix(r.Profile, tt.limited) {
					return &run.OneShotResult{ErrorKind: run.ErrorKindQuota}
				}
				return nil
			}
			w := ask(h, nil)
			var body struct{ Attempts []attempt }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if got := brief(body.Attempts); w.Code != tt.status || got != tt.want {
				t.Errorf("%d, attempts %s\nwant %s", w.Code, got, tt.want)
			}
			if strings.Contains(strings.ToLower(w.Body.String()), "account") {
				t.Errorf("body %s", w.Body)
			}
		})
	}
}
