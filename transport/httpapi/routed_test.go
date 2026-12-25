package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/aiclimock"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

type site struct {
	*testing.T
	host *aiclimock.Host
	h    http.Handler
}

func newSite(t *testing.T, change func(*aicli.Config)) *site {
	t.Helper()
	s := &site{T: t, host: aiclimock.New(t, change)}
	h, err := NewHandler(Config{
		Client: s.host.Client, AllowNoOrigin: true, SendsPerMinute: 1000,
		Subject: func(r *http.Request) (account.Subject, error) {
			user := r.Header.Get("X-User")
			if user == "" {
				return account.Subject{}, errors.New("no session")
			}
			return account.Subject{UserID: user, IsAdmin: user == "root"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.h = h
	return s
}

// call returns the status and body, and decodes it into out unless that is nil.
func (s *site) call(user, method, path string, body, out any) (int, string) {
	s.Helper()
	var in io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		in = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			s.Fatal(err)
		}
		in = strings.NewReader(string(raw))
	}
	r := httptest.NewRequestWithContext(s.Context(), method, path, in)
	r.Header.Set("X-User", user)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			s.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
	return w.Code, w.Body.String()
}

// fails checks the error code of a call and its status.
func (s *site) fails(user, method, path string, body any, want routing.Kind) {
	s.Helper()
	var e httpx.ErrorBody
	if status, _ := s.call(user, method, path, body, &e); e.Error.Code != string(want) || status != StatusOf(want) || e.Error.Message == "" {
		s.Errorf("%s %s: %d %+v, want %s", method, path, status, e, want)
	}
}

func (s *site) choices(use string) aicli.ChoiceList {
	s.Helper()
	var list aicli.ChoiceList
	if status, body := s.call("alice", "GET", "/models?for="+use, nil, &list); status != 200 {
		s.Fatal(body)
	}
	return list
}

func key(t *testing.T, list []aicli.Choice, name string) string {
	t.Helper()
	for _, c := range list {
		if c.Name == name {
			return c.Key
		}
	}
	t.Fatalf("no %q in %+v", name, list)
	return ""
}

func TestAskOverHTTP(t *testing.T) {
	s := newSite(t, nil)
	list := s.choices("ask")
	claude := list.Providers[1]
	for _, tt := range []struct {
		name string
		body map[string]any
		want string
		kind routing.Kind
	}{
		{"prompt only", map[string]any{"prompt": "hi"}, "codex brook", ""},
		{"quality", map[string]any{"prompt": "hi", "selection": map[string]any{"tier": key(t, list.Tiers, "high")}}, "codex atlas", ""},
		{"exact", map[string]any{"prompt": "hi", "selection": map[string]any{"provider": claude.Key, "model": key(t, list.Models, "atlas"), "effort": key(t, list.Efforts, "high")}}, "claude atlas-v2", ""},
		{"profile", map[string]any{"prompt": "hi", "profile": "claude_code_notools"}, "claude spring", ""},
		{"profile of another provider", map[string]any{"prompt": "hi", "profile": "openai_codex_notools", "selection": map[string]any{"provider": claude.Key}}, "", routing.KindSelectionConflict},
		{"profile with tools", map[string]any{"prompt": "hi", "profile": "claude_code"}, "", routing.KindUnsupportedCapability},
		{"names instead of keys", map[string]any{"prompt": "hi", "selection": map[string]any{"provider": "claude"}}, "", routing.KindChoiceExpired},
		{"an execution field", map[string]any{"prompt": "hi", "args": []string{"--dangerous"}}, "", routing.KindInvalidRequest},
		{"a nested execution field", map[string]any{"prompt": "hi", "selection": map[string]any{"rawModel": "x"}}, "", routing.KindInvalidRequest},
		{"no prompt", map[string]any{}, "", routing.KindInvalidRequest},
	} {
		if tt.kind != "" {
			s.fails("alice", "POST", "/ask", tt.body, tt.kind)
			continue
		}
		var res resultDTO
		status, body := s.call("alice", "POST", "/ask", tt.body, &res)
		if status != 200 || res.Text != "re: hi" || res.Route.Provider+" "+res.Route.RawModel != tt.want || res.Dispatches != 1 {
			t.Errorf("%s: %d %s", tt.name, status, body)
		}
	}
	s.fails("bob", "POST", "/ask", map[string]any{"prompt": "hi", "selection": map[string]any{"provider": claude.Key}}, routing.KindChoiceExpired)
	if status, _ := s.call("", "POST", "/ask", map[string]any{"prompt": "hi"}, nil); status != http.StatusUnauthorized {
		t.Errorf("without a caller: %d", status)
	}
}

func TestQuotaOverHTTP(t *testing.T) {
	s := newSite(t, nil)
	s.host.Runner.Ask = func(run.OneShotRequest) *run.OneShotResult {
		return &run.OneShotResult{ErrorKind: run.ErrorKindQuota, RetryAfter: time.Now().Add(time.Minute)}
	}
	r := httptest.NewRequest("POST", "/ask", strings.NewReader(`{"prompt":"hi"}`))
	r.Header.Set("X-User", "alice")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), `"quota_exhausted"`) {
		t.Errorf("%d %v %s", w.Code, w.Header(), w.Body)
	}
}

func TestRunsOverHTTP(t *testing.T) {
	s := newSite(t, nil)
	var res resultDTO
	if status, body := s.call("alice", "POST", "/runs", map[string]any{"task": "repo", "prompt": "fix it"}, &res); status != 200 || res.Text != "re: fix it" {
		t.Errorf("%d %s", status, body)
	}
	s.fails("alice", "POST", "/runs", map[string]any{"task": "/etc", "prompt": "fix it"}, routing.KindForbidden)
	s.fails("alice", "POST", "/runs", map[string]any{"task": "repo", "prompt": "x", "workspace": "/"}, routing.KindInvalidRequest)
}

func TestConversationOverHTTP(t *testing.T) {
	s := newSite(t, nil)
	list := s.choices("chat")
	var c routedDTO
	status, body := s.call("alice", "POST", "/conversations", map[string]any{"task": "repo", "title": "t", "selection": map[string]any{"tier": key(t, list.Tiers, "high")}}, &c)
	if status != 201 || c.Route == nil || c.Route.RawModel != "atlas" {
		t.Fatalf("%d %s", status, body)
	}
	at := "/conversations/" + c.ID
	message := map[string]any{"message": "one", "clientMessageId": "m1"}
	var turn turnDTO
	if status, body := s.call("alice", "POST", at+"/messages", message, &turn); status != 202 {
		t.Fatalf("%d %s", status, body)
	}
	if _, err := s.host.Client.Conversation(c.ID).Wait(aicli.ContextWithSubject(t.Context(), account.Subject{UserID: "alice"}), turn.ID); err != nil {
		t.Fatal(err)
	}
	// Repeated: the same turn, with what became of it, whatever the keys say.
	message["selection"] = map[string]any{"provider": "stale"}
	var again struct {
		turnDTO
		Route *routeDTO `json:"route"`
	}
	if status, _ := s.call("alice", "POST", at+"/messages", message, &again); status != 200 || again.ID != turn.ID || again.Route == nil || again.Route.Provider != "codex" {
		t.Errorf("%d %+v", status, again)
	}
	message["clientMessageId"] = "m2"
	s.fails("alice", "POST", at+"/messages", message, routing.KindChoiceExpired)

	list = s.choices("chat")
	to := map[string]any{"selection": map[string]any{"provider": list.Providers[1].Key}}
	if status, body := s.call("alice", "POST", at+"/switch", to, &c); status != 202 || c.SwitchTo != "claude" || c.Route.Provider != "codex" {
		t.Errorf("%d %s", status, body)
	}
	s.fails("alice", "POST", at+"/switch", map[string]any{"selection": map[string]any{"provider": list.Providers[0].Key}}, routing.KindSelectionConflict)

	for _, path := range []string{at, at + "/events", at + "/export"} {
		s.fails("mallory", "GET", path, nil, routing.KindNotFound)
		if status, body := s.call("alice", "GET", path, nil, nil); status != 200 || strings.Contains(body, "native-") || strings.Contains(body, `"x"`) {
			t.Errorf("%s: %d %s", path, status, body)
		}
	}
	s.fails("mallory", "POST", at+"/switch", to, routing.KindChoiceExpired)
	s.fails("alice", "POST", at+"/turns/"+turn.ID+"/cancel", nil, routing.KindConflict)
	var page struct{ Items []routedDTO }
	if s.call("alice", "GET", "/conversations", nil, &page); len(page.Items) != 1 || page.Items[0].ID != c.ID {
		t.Errorf("list = %+v", page)
	}
	if s.call("mallory", "GET", "/conversations", nil, &page); len(page.Items) != 0 {
		t.Errorf("a stranger's list = %+v", page)
	}
}

func TestSettingsOverHTTP(t *testing.T) {
	s := newSite(t, func(c *aicli.Config) {
		c.Permissions = func(_ context.Context, who account.Subject) (routing.Permissions, error) {
			return routing.Permissions{Providers: []routing.ProviderPermission{{Name: "codex"}, {Name: "claude"}}, EditPolicy: true}, nil
		}
	})
	var got settingsDTO
	if status, body := s.call("alice", "PATCH", "/routing/preferences", `{"revision":0,"set":{"provider":"claude"}}`, &got); status != 200 ||
		got.Effective.Provider == nil || *got.Effective.Provider != "claude" || got.Sources["provider"] != routing.SourcePersonal || got.Revision != 1 {
		t.Fatalf("%d %s", status, body)
	}
	s.fails("alice", "PATCH", "/routing/preferences", `{"revision":0,"set":{"provider":"codex"}}`, routing.KindConflict)
	s.fails("alice", "PATCH", "/routing/preferences", `{"set":{"provider":"codex"}}`, routing.KindInvalidRequest)
	s.fails("alice", "PATCH", "/routing/preferences", `{"revision":1,"set":{"provider":"codex","subject":"bob"}}`, routing.KindInvalidRequest)
	s.fails("alice", "PATCH", "/routing/preferences", `{"revision":1,"set":{"provider_order":["claude"]}}`, routing.KindForbidden)
	s.fails("alice", "PATCH", "/routing/policy", `{"revision":0,"set":{"provider_order":["claude"]}}`, routing.KindForbidden)
	var policy settingsDTO
	if status, body := s.call("root", "PATCH", "/routing/policy", `{"revision":0,"set":{"provider_order":["claude","codex"]}}`, &policy); status != 200 || len(policy.Editable) == 0 {
		t.Errorf("%d %s", status, body)
	}
	if s.call("alice", "GET", "/routing/policy", nil, &policy); len(policy.Editable) != 0 || policy.Effective.ProviderOrder[0] != "claude" {
		t.Errorf("policy = %+v", policy)
	}
	var reset settingsDTO
	if status, body := s.call("alice", "PATCH", "/routing/preferences", `{"revision":1,"reset":["provider"]}`, &reset); status != 200 || reset.Settings.Provider != nil {
		t.Errorf("%d %s", status, body)
	}
}

// Every kind has the status of the table in the specification.
func TestStatusOf(t *testing.T) {
	want := map[int]string{
		400: "invalid_request", 401: "unauthenticated", 403: "forbidden", 404: "not_found no_eligible_route",
		409: "choice_expired model_unavailable login_unavailable conflict", 422: "selection_conflict unsupported_capability unsupported_effort transfer_refused",
		429: "rate_limited quota_exhausted", 503: "attempts_exhausted busy catalog_unavailable summary_unavailable",
		502: "auth_failed cli_failed output_limit", 504: "timeout", 500: "internal cancelled interrupted",
	}
	seen := 0
	for status, kinds := range want {
		for k := range strings.FieldsSeq(kinds) {
			seen++
			if got := StatusOf(routing.Kind(k)); got != status {
				t.Errorf("%s = %d, want %d", k, got, status)
			}
		}
	}
	if seen != len(routing.Kinds()) {
		t.Errorf("%d kinds checked of %d", seen, len(routing.Kinds()))
	}
}

func TestClientConfig(t *testing.T) {
	c := aiclimock.New(t, nil).Client
	subject := func(*http.Request) (account.Subject, error) { return account.Subject{}, nil }
	for name, cfg := range map[string]Config{
		"nothing": {}, "client without subject": {Client: c}, "both": {Client: c, Subject: subject, Service: c.ConversationService()},
	} {
		if _, err := NewHandler(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStreamAndOriginWithAClient(t *testing.T) {
	s := newSite(t, nil)
	var c routedDTO
	s.call("alice", "POST", "/conversations", map[string]any{"task": "repo"}, &c)
	s.call("alice", "POST", "/conversations/"+c.ID+"/messages", map[string]any{"message": "one", "clientMessageId": "m1"}, nil)
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	get := func(user, origin string) (*http.Response, error) {
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		t.Cleanup(stop)
		r, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/conversations/"+c.ID+"/stream", nil)
		if err != nil {
			return nil, err
		}
		r.Header.Set("X-User", user)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return http.DefaultClient.Do(r)
	}
	res, err := get("alice", "")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var seen strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(seen.String(), "event: turn.completed") {
		n, err := res.Body.Read(buf)
		seen.Write(buf[:n])
		if err != nil {
			t.Fatalf("%v after %q", err, seen.String())
		}
	}
	if !strings.Contains(seen.String(), "re: one") || !strings.Contains(seen.String(), `"provider":"codex"`) || strings.Contains(seen.String(), "native-") {
		t.Errorf("stream = %s", seen.String())
	}
	for name, tt := range map[string]struct {
		user, origin string
		status       int
	}{"a stranger": {"mallory", "", 404}, "nobody": {"", "", 401}, "another site": {"alice", "https://evil.example", 403}} {
		res, err := get(tt.user, tt.origin)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != tt.status {
			t.Errorf("%s: %d, want %d", name, res.StatusCode, tt.status)
		}
	}
}

// A page asks for another login and is told that the next message uses one, but never which there are.
func TestSwitchLoginOverHTTP(t *testing.T) {
	s := newSite(t, func(cfg *aicli.Config) { cfg.Conversations.Routing.Transfer.Logins = true })
	s.host.Runner.Models["another-codex-login"] = s.host.Runner.Models["x"]
	if _, err := s.host.Accounts.Put(t.Context(), account.Account{ID: "another-codex-login", Provider: "cli:codex", Profile: "openai_codex"},
		&account.Credentials{Files: map[string][]byte{"login": []byte("another-codex-login")}}, account.PutCreate); err != nil {
		t.Fatal(err)
	}
	if err := s.host.Models.Refresh(t.Context(), "another-codex-login"); err != nil {
		t.Fatal(err)
	}
	list := s.choices("chat")
	var c routedDTO
	if status, body := s.call("alice", "POST", "/conversations", map[string]any{"task": "repo", "selection": map[string]any{"provider": list.Providers[0].Key}}, &c); status != 201 || c.CanSwitchLogin {
		t.Fatalf("%d %s", status, body)
	}
	at, other := "/conversations/"+c.ID, map[string]any{"anotherLogin": true}
	s.fails("alice", "POST", at+"/switch", other, routing.KindSelectionConflict) // it has none yet
	send := func(id string) {
		t.Helper()
		var turn turnDTO
		if status, body := s.call("alice", "POST", at+"/messages", map[string]any{"message": id, "clientMessageId": id}, &turn); status != 202 {
			t.Fatalf("%d %s", status, body)
		}
		if _, err := s.host.Client.Conversation(c.ID).Wait(aicli.ContextWithSubject(t.Context(), account.Subject{UserID: "alice"}), turn.ID); err != nil {
			t.Fatal(err)
		}
	}
	send("one")
	first := string(s.host.Runner.Jobs()[0].CredentialFiles["login"])
	both := map[string]any{"anotherLogin": true, "selection": map[string]any{"provider": list.Providers[1].Key}}
	s.fails("alice", "POST", at+"/switch", both, routing.KindInvalidRequest)
	s.fails("alice", "POST", at+"/switch", map[string]any{"anotherLogin": "another-codex-login"}, routing.KindInvalidRequest)
	s.fails("mallory", "POST", at+"/switch", other, routing.KindNotFound)
	c = routedDTO{}
	status, body := s.call("alice", "POST", at+"/switch", other, &c)
	if status != 202 || !c.AnotherLogin || !c.CanSwitchLogin || c.SwitchTo != "" || c.Route.Provider != "codex" {
		t.Errorf("%d %s", status, body)
	}
	send("two")
	if job := s.host.Runner.Jobs()[1]; string(job.CredentialFiles["login"]) == first || job.ResumeSessionID != "" {
		t.Errorf("the second message ran on the first login: %+v", job)
	}
	_, events := s.call("alice", "GET", at+"/export", nil, nil)
	for _, text := range []string{body, events} {
		if strings.Contains(text, "another-codex") {
			t.Errorf("an account is named: %s", text)
		}
	}
}
