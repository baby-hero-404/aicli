package accountapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/transport/accountapi"
)

const secret = "sk-very-secret-value"

type fakeChecker struct{ res *run.CheckResult }

func (f fakeChecker) Check(context.Context, run.Request) (*run.CheckResult, error) { return f.res, nil }

type env struct {
	t     *testing.T
	srv   *httptest.Server
	h     *accountapi.Handler
	store *accountmock.Store
}

type tweak func(*accountapi.Config)

// Identity comes from headers: X-User, X-Groups (comma separated), X-Admin.
func newEnv(t *testing.T, tweaks ...tweak) *env {
	t.Helper()
	store := accountmock.New(nil)
	cfg := accountapi.Config{
		Store:    store,
		Profiles: []string{"claude_code", "openai_codex", "antigravity"},
		Models:   map[string][]string{"claude_code": {"sonnet", "opus"}},
		Authenticate: func(r *http.Request) (account.Subject, error) {
			u := r.Header.Get("X-User")
			if u == "" {
				return account.Subject{}, errors.New("no user")
			}
			s := account.Subject{UserID: u, IsAdmin: r.Header.Get("X-Admin") == "1"}
			if g := r.Header.Get("X-Groups"); g != "" {
				s.Groups = strings.Split(g, ",")
			}
			return s, nil
		},
		AllowNoOrigin: true,
	}
	for _, tw := range tweaks {
		tw(&cfg)
	}
	h, err := accountapi.NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, h: h, store: store}
}

type who struct {
	user, groups string
	admin        bool
}

var (
	alice = who{user: "alice", groups: "backend"}
	bob   = who{user: "bob", groups: "backend"}
	carol = who{user: "carol", groups: "web"}
	root  = who{user: "root", admin: true}
)

type reply struct {
	status int
	body   string
}

func (r reply) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.body), v); err != nil {
		t.Fatalf("not JSON (%d): %s", r.status, r.body)
	}
}

func (r reply) code(t *testing.T) string {
	var b struct{ Error struct{ Code string } }
	r.decode(t, &b)
	return b.Error.Code
}

func (e *env) do(w who, method, path, body string) reply {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if w.user != "" {
		req.Header.Set("X-User", w.user)
	}
	if w.groups != "" {
		req.Header.Set("X-Groups", w.groups)
	}
	if w.admin {
		req.Header.Set("X-Admin", "1")
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), secret) {
		e.t.Errorf("%s %s leaked a credential: %s", method, path, b)
	}
	return reply{resp.StatusCode, string(b)}
}

func (e *env) mustCreate(w who, body string) string {
	e.t.Helper()
	r := e.do(w, "POST", "/accounts", body)
	if r.status != http.StatusCreated {
		e.t.Fatalf("create: %d %s", r.status, r.body)
	}
	var v struct{ ID string }
	r.decode(e.t, &v)
	return v.ID
}

type listed struct {
	Items []struct {
		ID, Owner, Scope, State, CredentialKind string
		Models                                  []string
		CanManage, Mine                         bool
		Priority                                int
	}
}

func (e *env) list(w who) listed {
	e.t.Helper()
	var l listed
	e.do(w, "GET", "/accounts", "").decode(e.t, &l)
	return l
}

// S7.1.
func TestProviders(t *testing.T) {
	e := newEnv(t, func(c *accountapi.Config) { c.PTYLogin = true })
	var p struct {
		Items []struct {
			Provider string
			Methods  struct{ PTY, Import, APIKey bool }
			Models   []string
			Efforts  []string
		}
	}
	e.do(alice, "GET", "/providers", "").decode(t, &p)
	got := map[string]struct{ pty, imp, key bool }{}
	for _, it := range p.Items {
		got[it.Provider] = struct{ pty, imp, key bool }{it.Methods.PTY, it.Methods.Import, it.Methods.APIKey}
		if it.Provider == "cli:claude" && (len(it.Models) != 2 || len(it.Efforts) == 0) {
			t.Errorf("claude models/efforts = %v %v", it.Models, it.Efforts)
		}
	}
	if !got["cli:claude"].key || !got["cli:codex"].key || got["cli:antigravity"].key {
		t.Errorf("API key methods = %+v", got)
	}
	if !got["cli:antigravity"].pty || !got["cli:antigravity"].imp {
		t.Errorf("agy methods = %+v", got["cli:antigravity"])
	}
	if r := e.do(who{}, "GET", "/providers", ""); r.status != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.status)
	}
}

// A page learns from the API how to sign in, so that it names no CLI itself.
func TestProvidersTellHowToSignIn(t *testing.T) {
	type signIn struct {
		Provider, Label string
		SignInHosts     []string
	}
	list := func(pty bool) map[string]signIn {
		e := newEnv(t, func(c *accountapi.Config) { c.PTYLogin = pty })
		var p struct{ Items []signIn }
		e.do(alice, "GET", "/providers", "").decode(t, &p)
		out := map[string]signIn{}
		for _, it := range p.Items {
			out[it.Provider] = it
		}
		return out
	}
	want := map[string]signIn{
		"cli:claude":      {"cli:claude", "Claude Code", []string{"claude.ai", "claude.com", "platform.claude.com"}},
		"cli:codex":       {"cli:codex", "Codex", []string{"auth.openai.com"}},
		"cli:antigravity": {"cli:antigravity", "Antigravity", []string{"accounts.google.com"}},
	}
	if got := list(true); !reflect.DeepEqual(got, want) {
		t.Errorf("providers = %+v\nwant %+v", got, want)
	}
	for id, got := range list(false) {
		if got.SignInHosts == nil || len(got.SignInHosts) != 0 || got.Label != want[id].Label {
			t.Errorf("%s without a terminal = %+v", id, got)
		}
	}
}

// S7.2, S7.3, S7.11: who sees and changes what.
func TestRightsMatrix(t *testing.T) {
	e := newEnv(t)
	mine := e.mustCreate(alice, `{"id":"alice-key","profile":"claude_code","apiKey":"`+secret+`","models":["sonnet"]}`)
	team := e.mustCreate(root, `{"id":"team","profile":"claude_code","scope":"group","groups":["backend"],"apiKey":"`+secret+`"}`)
	global := e.mustCreate(root, `{"id":"pool","profile":"openai_codex","scope":"global","apiKey":"`+secret+`"}`)

	// Alice: her own account in full, the group and global ones as summaries.
	l := e.list(alice)
	byID := map[string]int{}
	for i, it := range l.Items {
		byID[it.ID] = i
	}
	if len(l.Items) != 3 {
		t.Fatalf("alice sees %d accounts", len(l.Items))
	}
	if a := l.Items[byID[mine]]; !a.CanManage || !a.Mine || a.Owner != "alice" || a.CredentialKind != "apiKey" || a.Scope != "private" {
		t.Errorf("alice's own = %+v", a)
	}
	if g := l.Items[byID[team]]; g.CanManage || g.Owner != "" || g.Models != nil {
		t.Errorf("group summary shows management data: %+v", g)
	}
	// Carol (web): only the global pool.
	if l := e.list(carol); len(l.Items) != 1 || l.Items[0].ID != global {
		t.Errorf("carol sees %+v", l.Items)
	}
	// Root: everything, manageable.
	for _, it := range e.list(root).Items {
		if !it.CanManage {
			t.Errorf("admin cannot manage %s", it.ID)
		}
	}

	tests := []struct {
		name         string
		w            who
		method, path string
		body         string
		status       int
	}{
		{"bob cannot see alice's", bob, "PATCH", "/accounts/" + mine, `{"label":"x"}`, http.StatusNotFound},
		{"bob cannot delete alice's", bob, "DELETE", "/accounts/" + mine, "", http.StatusNotFound},
		{"bob uses but cannot manage team", bob, "PATCH", "/accounts/" + team, `{"priority":1}`, http.StatusForbidden},
		{"bob cannot re-login team", bob, "PUT", "/accounts/" + team + "/credentials", `{"apiKey":"k"}`, http.StatusForbidden},
		{"carol cannot see team", carol, "POST", "/accounts/" + team + "/clear-cooldown", "", http.StatusNotFound},
		{"alice edits hers", alice, "PATCH", "/accounts/" + mine, `{"label":"Work","priority":3,"disabled":true}`, http.StatusOK},
		{"alice cannot publish", alice, "PATCH", "/accounts/" + mine, `{"scope":"global"}`, http.StatusForbidden},
		{"alice model outside the list", alice, "PATCH", "/accounts/" + mine, `{"models":["gpt"]}`, http.StatusBadRequest},
		{"admin edits anyone's", root, "PATCH", "/accounts/" + mine, `{"disabled":false}`, http.StatusOK},
		{"unknown field", alice, "PATCH", "/accounts/" + mine, `{"owner":"bob"}`, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if r := e.do(tc.w, tc.method, tc.path, tc.body); r.status != tc.status {
				t.Errorf("status %d, want %d: %s", r.status, tc.status, r.body)
			}
		})
	}
	acc, _, _ := e.store.Get(context.Background(), mine)
	if acc.Label != "Work" || acc.Priority != 3 || acc.Disabled || acc.Owner != "alice" {
		t.Errorf("stored = %+v", acc)
	}
}

// S2.4 through the API: publishing follows the policy.
func TestPublishPolicy(t *testing.T) {
	closed := newEnv(t)
	if r := closed.do(alice, "POST", "/accounts", `{"profile":"claude_code","scope":"global","apiKey":"k"}`); r.status != http.StatusForbidden {
		t.Errorf("publish without policy = %d %s", r.status, r.body)
	}
	open := newEnv(t, func(c *accountapi.Config) { c.Policy.AllowUserPublish = true })
	id := open.mustCreate(alice, `{"profile":"claude_code","apiKey":"k"}`)
	if !strings.HasPrefix(id, "claude-") {
		t.Errorf("generated id = %q", id)
	}
	if r := open.do(alice, "PATCH", "/accounts/"+id, `{"scope":"group","groups":["web"]}`); r.status != http.StatusForbidden {
		t.Errorf("share to a foreign group = %d", r.status)
	}
	if r := open.do(alice, "PATCH", "/accounts/"+id, `{"scope":"group","groups":["backend"]}`); r.status != http.StatusOK {
		t.Errorf("share to own group = %d %s", r.status, r.body)
	}
	if l := open.list(bob); len(l.Items) != 1 || l.Items[0].CanManage {
		t.Errorf("bob after sharing = %+v", l.Items)
	}
	if r := open.do(alice, "PATCH", "/accounts/"+id, `{"scope":"private"}`); r.status != http.StatusOK {
		t.Errorf("unpublish = %d %s", r.status, r.body)
	}
	if l := open.list(bob); len(l.Items) != 0 {
		t.Errorf("bob after unpublish = %+v", l.Items)
	}
}

// S7.3, S7.5: credentials are checked against the profile and never returned.
func TestCredentials(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name, body string
		status     int
	}{
		{"foreign path", `{"profile":"antigravity","files":{"../../etc/passwd":"x"}}`, http.StatusBadRequest},
		{"no API key for agy", `{"profile":"antigravity","apiKey":"k"}`, http.StatusBadRequest},
		{"both", `{"profile":"claude_code","apiKey":"k","files":{".claude/.credentials.json":"{}"}}`, http.StatusBadRequest},
		{"neither", `{"profile":"claude_code"}`, http.StatusBadRequest},
		{"key with a newline", `{"profile":"claude_code","apiKey":"a\nb"}`, http.StatusBadRequest},
		{"profile not offered", `{"profile":"claude_code_notools","apiKey":"k"}`, http.StatusBadRequest},
		{"bad id", `{"id":"../x","profile":"claude_code","apiKey":"k"}`, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if r := e.do(alice, "POST", "/accounts", tc.body); r.status != tc.status {
				t.Errorf("status %d, want %d: %s", r.status, tc.status, r.body)
			}
		})
	}
	id := e.mustCreate(alice, `{"profile":"antigravity","files":{".gemini/antigravity-cli/antigravity-oauth-token":"`+secret+`"}}`)
	if r := e.do(alice, "POST", "/accounts", `{"id":"`+id+`","profile":"antigravity","files":{".gemini/antigravity-cli/antigravity-oauth-token":"x"}}`); r.status != http.StatusConflict {
		t.Errorf("duplicate id = %d", r.status)
	}
	// A re-login clears a quarantine.
	acc, _, _ := e.store.Get(context.Background(), id)
	l, _ := e.store.Acquire(context.Background(), account.AcquireRequest{Provider: acc.Provider})
	_ = e.store.Release(context.Background(), id, l.ID, l.Account.Revision, "", account.Outcome{AuthInvalidConfirmed: true})
	r := e.do(alice, "PUT", "/accounts/"+id+"/credentials", `{"files":{".gemini/antigravity-cli/antigravity-oauth-token":"new-`+secret+`"}}`)
	var v struct{ State string }
	r.decode(t, &v)
	if r.status != http.StatusOK || v.State != "ok" {
		t.Errorf("re-login = %d %s", r.status, r.body)
	}
	_, creds, _ := e.store.Get(context.Background(), id)
	if string(creds.Files[".gemini/antigravity-cli/antigravity-oauth-token"]) != "new-"+secret {
		t.Error("the new login was not stored")
	}
}

// S7.6.
func TestReorder(t *testing.T) {
	e := newEnv(t)
	a := e.mustCreate(alice, `{"id":"a","profile":"claude_code","apiKey":"k"}`)
	b := e.mustCreate(alice, `{"id":"b","profile":"claude_code","apiKey":"k"}`)
	c := e.mustCreate(alice, `{"id":"c","profile":"openai_codex","apiKey":"k"}`)
	theirs := e.mustCreate(bob, `{"id":"d","profile":"claude_code","apiKey":"k"}`)
	tests := []struct {
		name, body string
		status     int
	}{
		{"mixed providers", `{"ids":["` + a + `","` + c + `"]}`, http.StatusBadRequest},
		{"someone else's", `{"ids":["` + a + `","` + theirs + `"]}`, http.StatusNotFound},
		{"repeated", `{"ids":["` + a + `","` + a + `"]}`, http.StatusBadRequest},
		{"empty", `{"ids":[]}`, http.StatusBadRequest},
		{"ok", `{"ids":["` + b + `","` + a + `"]}`, http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if r := e.do(alice, "POST", "/accounts/reorder", tc.body); r.status != tc.status {
				t.Errorf("status %d, want %d: %s", r.status, tc.status, r.body)
			}
		})
	}
	ga, _, _ := e.store.Get(context.Background(), a)
	gb, _, _ := e.store.Get(context.Background(), b)
	if gb.Priority != 10 || ga.Priority != 20 {
		t.Errorf("priorities b=%d a=%d", gb.Priority, ga.Priority)
	}
}

// S7.7, S7.8, S7.9.
func TestRemoveCheckClearCooldown(t *testing.T) {
	e := newEnv(t)
	id := e.mustCreate(alice, `{"profile":"claude_code","files":{".claude/.credentials.json":"`+secret+`"}}`)
	if r := e.do(alice, "POST", "/accounts/"+id+"/check", ""); r.status != http.StatusNotImplemented {
		t.Errorf("check unconfigured = %d", r.status)
	}
	ctx := context.Background()
	l, err := e.store.Acquire(ctx, account.AcquireRequest{Provider: "cli:claude"})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.do(alice, "DELETE", "/accounts/"+id, ""); r.status != http.StatusConflict || r.code(t) != "lease_active" {
		t.Errorf("delete while leased = %d %s", r.status, r.body)
	}
	_ = e.store.Release(ctx, id, l.ID, l.Account.Revision, "", account.Outcome{QuotaExceeded: true, CooldownUntil: time.Now().Add(time.Hour)})
	type view struct {
		State          string
		CooldownUntil  *time.Time
		GroupCooldowns map[string]time.Time
	}
	var v view
	r := e.do(alice, "POST", "/accounts/"+id+"/clear-cooldown", "")
	r.decode(t, &v)
	if r.status != http.StatusOK || v.State != "ok" || v.CooldownUntil != nil {
		t.Errorf("clear-cooldown = %d %s", r.status, r.body)
	}
	if l, err = e.store.Acquire(ctx, account.AcquireRequest{Provider: "cli:claude"}); err != nil {
		t.Fatal(err)
	}
	_ = e.store.Release(ctx, id, l.ID, l.Account.Revision, "m", account.Outcome{QuotaExceeded: true, CooldownUntil: time.Now().Add(time.Hour), QuotaGroup: "g"})
	var list struct{ Items []view }
	e.do(alice, "GET", "/accounts", "").decode(t, &list)
	if len(list.Items) != 1 || list.Items[0].State != "ok" || list.Items[0].GroupCooldowns["g"].IsZero() {
		t.Errorf("a resting group: %+v", list)
	}
	v = view{}
	e.do(alice, "POST", "/accounts/"+id+"/clear-cooldown", "").decode(t, &v)
	if a, _, _ := e.store.Get(ctx, id); len(v.GroupCooldowns)+len(a.GroupCooldowns)+len(a.ModelCooldowns) != 0 {
		t.Errorf("after clear-cooldown: %+v, stored %+v", v, a)
	}

	checked := newEnv(t, func(c *accountapi.Config) {
		c.Checker = fakeChecker{&run.CheckResult{Checked: true}}
		c.CheckBase = func(context.Context) (run.Request, func(), error) {
			return run.Request{Workspace: t.TempDir()}, func() {}, nil
		}
	})
	cid := checked.mustCreate(alice, `{"profile":"claude_code","apiKey":"`+secret+`"}`)
	var st struct{ Status string }
	checked.do(alice, "POST", "/accounts/"+cid+"/check", "").decode(t, &st)
	if st.Status != "ok" {
		t.Errorf("check = %q", st.Status)
	}
	if r := checked.do(bob, "POST", "/accounts/"+cid+"/check", ""); r.status != http.StatusNotFound {
		t.Errorf("bob checks alice's = %d", r.status)
	}
	if r := e.do(alice, "DELETE", "/accounts/"+id+"?force=1", ""); r.status != http.StatusNoContent {
		t.Errorf("delete = %d", r.status)
	}
}

// The server starts the login of the ticket's profile, in a container: its command must not wait for a
// browser there.
func TestLoginSession(t *testing.T) {
	h := newEnv(t).h
	for ref, want := range map[string]string{
		"antigravity": "agy login --no-browser", "openai_codex": "codex login --device-auth", "claude_code": "claude auth login", "unknown": "",
	} {
		tk := ticket.Ticket{Value: `{"profile":"` + ref + `"}`}
		opts := h.LoginSession(tk)
		if want == "" {
			if opts.Command != nil || opts.Profile != "" {
				t.Errorf("%s: %+v", ref, opts)
			}
			continue
		}
		if opts.Profile != ref || !strings.HasSuffix(strings.Join(opts.Command, " "), " "+want) {
			t.Errorf("%s: %+v", ref, opts)
		}
		if got := h.LoginBanner(tk); !strings.Contains(got, want) {
			t.Errorf("%s: banner = %q", ref, got)
		}
	}
}

// A login that fails, for example because its code ran out, starts again on a new line and saves nothing
// before it succeeds.
func TestLoginSessionStartsAgain(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho \"asked $*\"\n[ -e " + bin + "/failed ] && exit 0\ntouch " + bin + "/failed\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	command := newEnv(t).h.LoginSession(ticket.Ticket{Value: `{"profile":"claude_code"}`}).Command
	for _, tt := range []struct {
		name, input string
		asked       int
		ok          bool
	}{{"a new line", "\n", 2, true}, {"the user leaves", "", 1, false}} {
		t.Run(tt.name, func(t *testing.T) {
			_ = os.Remove(filepath.Join(bin, "failed"))
			cmd := exec.Command(command[0], command[1:]...)
			cmd.Stdin = strings.NewReader(tt.input)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tt.ok || strings.Count(string(out), "asked auth login") != tt.asked || strings.Count(string(out), accountapi.LoginFailed) != 1 {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

// S7.10: a terminal login creates or replaces an account, only with the profile's files.
func TestLoginTicketAndCompleteLogin(t *testing.T) {
	if r := newEnv(t).do(alice, "POST", "/login/ticket", `{"profile":"antigravity"}`); r.status != http.StatusNotImplemented {
		t.Errorf("unconfigured = %d", r.status)
	}
	tickets := ticket.NewMemory(time.Minute)
	e := newEnv(t, func(c *accountapi.Config) { c.PTYLogin, c.Tickets = true, tickets })
	if r := e.do(alice, "POST", "/login/ticket", `{"profile":"antigravity","scope":"global"}`); r.status != http.StatusForbidden {
		t.Errorf("publish by ticket = %d %s", r.status, r.body)
	}
	var tk struct{ Ticket, AccountID string }
	e.do(alice, "POST", "/login/ticket", `{"profile":"antigravity","label":"Laptop"}`).decode(t, &tk)
	tt, ok, err := tickets.Consume(context.Background(), tk.Ticket, accountapi.TicketScope)
	if !ok || err != nil {
		t.Fatalf("ticket: %v %v", ok, err)
	}
	if err := e.h.CompleteLogin(tt, capture.Result{Files: map[string]string{".bashrc": "x"}}); err == nil {
		t.Error("a session without login files must fail")
	}
	file := ".gemini/antigravity-cli/antigravity-oauth-token"
	if err := e.h.CompleteLogin(tt, capture.Result{Files: map[string]string{file: secret, ".bash_history": "noise"}}); err != nil {
		t.Fatal(err)
	}
	acc, creds, err := e.store.Get(context.Background(), tk.AccountID)
	if err != nil || acc.Owner != "alice" || acc.Label != "Laptop" || acc.Scope != account.ScopePrivate || len(creds.Files) != 1 {
		t.Fatalf("stored = %+v, %d files, %v", acc, len(creds.Files), err)
	}

	// Re-login: only someone who manages the account gets a ticket.
	if r := e.do(bob, "POST", "/login/ticket", `{"profile":"antigravity","accountId":"`+acc.ID+`"}`); r.status != http.StatusNotFound {
		t.Errorf("bob re-login = %d", r.status)
	}
	e.do(alice, "POST", "/login/ticket", `{"profile":"antigravity","accountId":"`+acc.ID+`"}`).decode(t, &tk)
	tt, _, _ = tickets.Consume(context.Background(), tk.Ticket, accountapi.TicketScope)
	if err := e.h.CompleteLogin(tt, capture.Result{Files: map[string]string{file: "fresh"}}); err != nil {
		t.Fatal(err)
	}
	if _, creds, _ = e.store.Get(context.Background(), acc.ID); string(creds.Files[file]) != "fresh" {
		t.Error("re-login did not replace the file")
	}
}

func TestOriginAndAuth(t *testing.T) {
	e := newEnv(t, func(c *accountapi.Config) { c.AllowNoOrigin = false })
	if r := e.do(alice, "POST", "/accounts", `{"profile":"claude_code","apiKey":"k"}`); r.status != http.StatusForbidden {
		t.Errorf("POST without Origin = %d", r.status)
	}
	if r := e.do(who{}, "GET", "/accounts", ""); r.status != http.StatusUnauthorized {
		t.Errorf("anonymous = %d", r.status)
	}
}

// A terminal login of agy 1.6.1 leaves its token under a "-unified" name.
func TestCompleteLoginAntigravityNewName(t *testing.T) {
	const canonical = ".gemini/antigravity-cli/antigravity-oauth-token"
	tickets := ticket.NewMemory(time.Minute)
	e := newEnv(t, func(c *accountapi.Config) { c.PTYLogin, c.Tickets = true, tickets })
	var tk struct{ Ticket, AccountID string }
	e.do(alice, "POST", "/login/ticket", `{"profile":"antigravity","label":"Laptop"}`).decode(t, &tk)
	tt, _, err := tickets.Consume(context.Background(), tk.Ticket, accountapi.TicketScope)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.CompleteLogin(tt, capture.Result{Files: map[string]string{canonical + "-unified": "fresh"}}); err != nil {
		t.Fatal(err)
	}
	_, creds, err := e.store.Get(context.Background(), tk.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds.Files) != 1 || string(creds.Files[canonical]) != "fresh" {
		t.Errorf("stored files = %q, want the login under %s", creds.Files, canonical)
	}
}

// Managing an account is not being allowed to spend its quota: an administrator sees another
// user's private account and cannot use it, and the list says so.
func TestListSaysWhetherTheCallerMayUseTheAccount(t *testing.T) {
	e := newEnv(t)
	id := e.mustCreate(alice, `{"profile":"claude_code","apiKey":"k"}`)
	for name, tt := range map[string]struct {
		w    who
		want bool
	}{"owner": {alice, true}, "administrator": {root, false}} {
		var l struct {
			Items []struct {
				ID                string
				CanManage, CanUse bool
			}
		}
		e.do(tt.w, "GET", "/accounts", "").decode(t, &l)
		if len(l.Items) != 1 || l.Items[0].ID != id || !l.Items[0].CanManage || l.Items[0].CanUse != tt.want {
			t.Errorf("%s: items = %+v, want canUse %v", name, l.Items, tt.want)
		}
	}
}
