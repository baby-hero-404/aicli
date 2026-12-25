package aicli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/conversation"
	convmem "github.com/baby-hero-404/aicli/conversation/memstore"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

// keeperCLI keeps a session in one file and has tokens that start with "tok-".
type keeperCLI struct{ describes bool }

var tokenRe = regexp.MustCompile(`tok-[a-z0-9-]+`)

func (keeperCLI) Name() string                       { return "fake" }
func (keeperCLI) OutputFormat([]string) cli.Format   { return cli.FormatText }
func (keeperCLI) ParseVersion([]byte) (string, bool) { return "1.0.0", true }
func (keeperCLI) SessionFiles(id string, names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return filepath.Base(n) != id+".log" })
}

func (keeperCLI) SessionText(_ string, b []byte) (string, error) {
	if strings.HasPrefix(string(b), "PACKED") {
		return "", errors.New("unknown format")
	}
	return string(b), nil
}

type describingCLI struct{ keeperCLI }

func (describingCLI) SecretFormats() []*regexp.Regexp { return []*regexp.Regexp{tokenRe} }
func (describingCLI) LoginSecrets(_ string, b []byte) ([]string, bool) {
	return []string{string(b)}, true
}

// chat is a fixture with conversations. Its CLI writes a session file and answers "re: <prompt>".
type chat struct {
	*fixture
	store   *convmem.Store
	root    string
	granted map[string]bool

	cmu     sync.Mutex
	n       int
	prompts []string
	// fail, if set, decides how a run ends, after the session was reported.
	fail func(req run.Request) *run.Result
	// silent runs report no session; block holds a run until it is closed.
	silent bool
	block  chan struct{}
	extra  string // written to the session file
}

func newChat(t *testing.T, change func(*Config, *chat)) *chat {
	t.Helper()
	c := &chat{store: convmem.New(), root: filepath.Join(t.TempDir(), "sessions"), granted: map[string]bool{"codex": true, "claude": true}}
	work := t.TempDir()
	c.fixture = newFixture(t, func(cfg *Config, f *fixture) {
		c.fixture = f
		f.runner.adapter = describingCLI{}
		f.runner.evidence = func(ref string) cli.Evidence {
			text := strings.HasSuffix(ref, "_notools")
			return cli.Evidence{Text: text, Agent: !text, Stream: !text, Resume: !text, ResumeOtherLogin: true}
		}
		f.runner.job = c.run
		cfg.Workspace = func(_ context.Context, _ account.Subject, task, _ string) (Task, error) {
			if task != "repo" {
				return Task{}, errors.New("unknown task")
			}
			return Task{Workspace: work, Image: "img"}, nil
		}
		cfg.Conversations = &conversation.Config{
			Store: c.store, CancelPoll: 5 * time.Millisecond, EventPoll: 5 * time.Millisecond,
			Routing: &conversation.Routing{StateRoot: c.root, Transfer: &conversation.Transfer{
				Grant: func(_ context.Context, _ conversation.Principal, _ conversation.Conversation, p string) (bool, error) {
					c.cmu.Lock()
					defer c.cmu.Unlock()
					return c.granted[p], nil
				},
			}},
		}
		if change != nil {
			change(cfg, c)
		}
	})
	t.Cleanup(func() {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := c.client.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return c
}

func (c *chat) run(req run.Request) (*run.Result, error) {
	c.cmu.Lock()
	id := req.ResumeSessionID
	if id == "" {
		c.n++
		id = fmt.Sprintf("native-session-%d", c.n)
	}
	c.prompts = append(c.prompts, req.Prompt)
	fail, silent, block, extra := c.fail, c.silent, c.block, c.extra
	c.cmu.Unlock()
	file := filepath.Join(req.SessionDir, "state", id+".log")
	if req.ResumeSessionID != "" {
		if _, err := os.Stat(file); err != nil {
			return &run.Result{SessionMismatch: true}, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	old, _ := os.ReadFile(file)
	if err := os.WriteFile(file, append(old, req.Prompt+"\n"+extra...), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(req.SessionDir, "state", "login"), []byte(who(req.CredentialFiles)), 0o600); err != nil {
		return nil, err
	}
	if block != nil {
		<-block
	}
	if !silent {
		req.OnSession(id)
	} else {
		id = ""
	}
	if fail != nil {
		if r := fail(req); r != nil {
			return r, nil
		}
	}
	req.OnEvent(stream.Event{Kind: stream.KindAssistantText, Text: "re: " + req.Prompt[strings.LastIndex(req.Prompt, "\n")+1:]})
	return &run.Result{Success: true, SessionID: id, FinalMessage: "ok"}, nil
}

func (c *chat) set(change func()) { c.cmu.Lock(); defer c.cmu.Unlock(); change() }

func (c *chat) open(opts ...Option) *Conversation {
	c.Helper()
	h, err := c.client.NewConversation(c.Context(), ConversationSettings{Title: "t", Task: "repo"}, opts...)
	if err != nil {
		c.Fatal(err)
	}
	return h
}

func (c *chat) send(h *Conversation, text string, opts ...Option) conversation.Turn {
	c.Helper()
	id := "m-" + strings.ReplaceAll(text, " ", "-")
	if len(id) > 64 || strings.Contains(id, ":") {
		id = fmt.Sprintf("m-%x", sha256.Sum256([]byte(text)))[:64]
	}
	turn, dup, err := h.Send(c.Context(), text, id, opts...)
	if err != nil || dup {
		c.Fatalf("send %q: %v, duplicate %v", text, err, dup)
	}
	ctx, stop := context.WithTimeout(c.Context(), 10*time.Second)
	defer stop()
	turn, err = h.Wait(ctx, turn.ID)
	if err != nil {
		c.Fatal(err)
	}
	return turn
}

func (c *chat) ok(h *Conversation, text string, opts ...Option) conversation.Turn {
	c.Helper()
	t := c.send(h, text, opts...)
	if err := TurnError(t); err != nil {
		c.Fatalf("%q: %v", text, err)
	}
	return t
}

func (c *chat) route(h *Conversation) conversation.RouteState {
	c.Helper()
	r, err := c.store.LoadRoute(c.Context(), h.ID())
	if err != nil {
		c.Fatal(err)
	}
	return r
}

func (c *chat) dirs(h *Conversation) []string {
	entries, _ := os.ReadDir(filepath.Join(c.root, h.ID()))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func (c *chat) lastPrompt() string {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	return c.prompts[len(c.prompts)-1]
}

func (c *chat) lastJob() run.Request { return c.runner.jobs[len(c.runner.jobs)-1] }

// tire makes an account hit its limit for a while.
func (c *chat) tire(id string) {
	c.Helper()
	c.outcome(id, account.Outcome{QuotaExceeded: true, CooldownUntil: c.clock().Add(time.Hour)})
}

func (c *chat) outcome(id string, o account.Outcome) {
	c.Helper()
	l, err := c.accounts().Acquire(c.Context(), account.AcquireRequest{AccountID: id, Provider: c.provider(id), Inspect: true})
	if err != nil {
		c.Fatal(err)
	}
	o.FilesStored = true
	if err := c.accounts().Release(c.Context(), id, l.ID, l.Account.Revision, "", o); err != nil {
		c.Fatal(err)
	}
}

func (c *chat) accounts() account.Store { return c.fixture.store }

func (c *chat) provider(id string) string {
	a, _, err := c.accounts().Get(c.Context(), id)
	if err != nil {
		c.Fatal(err)
	}
	return a.Provider
}

// restart ends the client with all that it does in the background, and returns h in a new one over the same
// stores.
func (c *chat) restart(h *Conversation) *Conversation {
	c.Helper()
	cfg := c.client.cfg
	if err := c.client.Close(c.Context()); err != nil {
		c.Fatal(err)
	}
	again, err := NewClient(cfg)
	if err != nil {
		c.Fatal(err)
	}
	c.client = again
	if h, err = again.OpenConversation(c.Context(), h.ID()); err != nil {
		c.Fatal(err)
	}
	return h
}

// second adds another Codex login, y, with the same models.
func (c *chat) second() {
	c.runner.models["y"] = c.runner.models["x"]
	c.signIn("y", "cli:codex", "openai_codex", func(a *account.Account) { a.Priority = 9 })
	c.refresh()
}

func TestConversationKeepsItsRoute(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	if r := c.route(h); r.Binding.Provider != "codex" || r.Binding.RawModel != "brook" || r.Binding.Login != (account.Login{}) {
		t.Fatalf("route at creation = %+v", r.Binding)
	}
	if a, _, _ := c.accounts().Get(t.Context(), "x"); a.ActiveLeases != 0 {
		t.Error("an idle conversation holds a login")
	}
	first := c.ok(h, "one")
	if first.Route == nil || first.Route.Provider != "codex" || first.Route.RawModel != "brook" {
		t.Errorf("turn route = %+v", first.Route)
	}
	bound := c.route(h).Binding
	if bound.Login.AccountID != "x" || bound.SessionID != "native-session-1" || !bound.Answered {
		t.Errorf("binding = %+v", bound)
	}

	// Another client over the same stores goes on with the same session.
	h = c.restart(h)
	c.ok(h, "two")
	if req := c.lastJob(); req.ResumeSessionID != "native-session-1" || req.Prompt != "two" || req.Model != "brook" || !req.PromptViaStdin || !strings.HasSuffix(req.SessionDir, bound.Dir+"/home") {
		t.Errorf("request = %+v", req)
	}
	if after := c.route(h).Binding; after != bound {
		t.Errorf("binding changed: %+v", after)
	}
}

// effortEvidence records that an open session can change its model and its effort.
func effortEvidence(string) cli.Evidence {
	return cli.Evidence{Agent: true, Stream: true, Resume: true, ResumeModel: true, ResumeEffort: true}
}

func TestConversationOverrides(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open(WithTier(model.High), WithEffort(model.EffortLow))
	c.ok(h, "one")
	for name, opts := range map[string][]Option{"another provider": {WithProvider("claude")}, "raw of another": {WithRawModel("claude", "spring")}} {
		_, _, err := h.Send(t.Context(), "x", "k1", opts...)
		if routing.KindOf(err) != routing.KindSelectionConflict {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Nothing is recorded about changing an open session.
	_, _, err := h.Send(t.Context(), "x", "k1", WithModel("brook"))
	kind(t, err, routing.KindUnsupportedCapability)
	c.runner.evidence = effortEvidence
	if turn := c.ok(h, "medium", WithTier(model.Medium)); turn.Route.RawModel != "brook" {
		t.Errorf("route = %+v", turn.Route)
	}
	if turn := c.ok(h, "harder", WithEffort(model.EffortHigh)); turn.Route.RawModel != "atlas" || turn.Route.Effort != model.EffortHigh {
		t.Errorf("route = %+v", turn.Route)
	}
	if turn := c.ok(h, "default"); turn.Route.RawModel != "atlas" || turn.Route.Effort != model.EffortLow {
		t.Errorf("route = %+v", turn.Route)
	}
}

func TestConversationLocks(t *testing.T) {
	t.Parallel()
	c := newChat(t, func(cfg *Config, _ *chat) { cfg.AllowUnverifiedJobs = true })
	h, err := c.client.NewConversation(t.Context(), ConversationSettings{Task: "repo", LockModel: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = h.Send(t.Context(), "x", "k1", WithTier(model.Low), WithEffort(model.EffortHigh))
	kind(t, err, routing.KindSelectionConflict)
	c.ok(h, "effort is free", WithEffort(model.EffortHigh))
}

func TestConversationChecksInOrder(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	turn := c.ok(h, "one")
	calls := len(c.runner.jobs)
	// A repeated message is answered before its choices are looked at.
	got, dup, err := h.Send(t.Context(), "one", "m-one", WithChoices("stale"))
	if err != nil || !dup || got.ID != turn.ID || len(c.runner.jobs) != calls {
		t.Errorf("%+v, %v, %v", got, dup, err)
	}
	_, _, err = h.Send(t.Context(), "two", "m2", WithChoices("stale"))
	kind(t, err, routing.KindChoiceExpired)
	_, _, err = h.Send(t.Context(), "two", "no spaces please")
	kind(t, err, routing.KindInvalidRequest)
	_, _, err = h.Send(t.Context(), "two", "m2", WithSchema([]byte(`{}`)))
	kind(t, err, routing.KindInvalidRequest)

	c.mu.Lock()
	c.subject = account.Subject{UserID: "mallory"}
	c.mu.Unlock()
	_, _, err = h.Send(t.Context(), "one", "m-one")
	kind(t, err, routing.KindNotFound)
	if _, err := c.client.OpenConversation(t.Context(), h.ID()); routing.KindOf(err) != routing.KindNotFound {
		t.Errorf("a stranger: %v", err)
	}
}

func TestConversationPermissionBeforeDuplicate(t *testing.T) {
	t.Parallel()
	var denied bool
	c := newChat(t, func(cfg *Config, _ *chat) {
		cfg.Conversations.Authorizer = authorize(func(p conversation.Principal, a conversation.Action, cv *conversation.Conversation) error {
			if denied && a == conversation.ActionSend {
				return conversation.ErrForbidden
			}
			return conversation.OwnerOnly{}.Authorize(context.Background(), p, a, cv)
		})
	})
	h := c.open()
	c.ok(h, "one")
	denied = true
	turn, dup, err := h.Send(t.Context(), "one", "m-one")
	kind(t, err, routing.KindForbidden)
	if dup || turn.ID != "" {
		t.Errorf("turn = %+v", turn)
	}
}

type authorize func(conversation.Principal, conversation.Action, *conversation.Conversation) error

func (f authorize) Authorize(_ context.Context, p conversation.Principal, a conversation.Action, c *conversation.Conversation) error {
	return f(p, a, c)
}

func TestConversationHasOneTurnAtATime(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	block := make(chan struct{})
	c.set(func() { c.block = block })
	first, _, err := h.Send(t.Context(), "one", "m1")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = h.Send(t.Context(), "two", "m2")
	kind(t, err, routing.KindConflict)
	_, err = h.SwitchProvider(t.Context(), WithProvider("claude"))
	kind(t, err, routing.KindConflict)
	close(block)
	if got, err := h.Wait(t.Context(), first.ID); err != nil || TurnError(got) != nil {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestBoundLogin(t *testing.T) {
	t.Parallel()
	disable := func(on bool) func(*chat) {
		return func(c *chat) {
			a, _, _ := c.accounts().Get(c.Context(), "x")
			a.Disabled = on
			if _, err := c.accounts().Put(c.Context(), a, nil, account.PutUpdate); err != nil {
				c.Fatal(err)
			}
		}
	}
	for _, tt := range []struct {
		name   string
		change func(*chat)
		want   routing.Kind
		back   func(*chat)
	}{
		{"disabled", disable(true), routing.KindLoginUnavailable, disable(false)},
		{"quota", func(c *chat) { c.tire("x") }, routing.KindQuotaExhausted, func(c *chat) {
			c.mu.Lock()
			c.now = c.now.Add(2 * time.Hour)
			c.mu.Unlock()
		}},
		{"signed out", func(c *chat) { c.outcome("x", account.Outcome{AuthInvalidConfirmed: true}) }, routing.KindLoginUnavailable, nil},
		{"deleted", func(c *chat) { _ = c.accounts().Remove(c.Context(), "x", true) }, routing.KindLoginUnavailable, nil},
		{"uncertain", func(c *chat) {
			l, err := c.accounts().Acquire(c.Context(), account.AcquireRequest{AccountID: "x", Provider: "cli:codex"})
			if err != nil {
				c.Fatal(err)
			}
			_ = c.accounts().Release(c.Context(), "x", l.ID, l.Account.Revision, "", account.Outcome{Uncertain: true})
		}, routing.KindLoginUnavailable, nil},
		{"signed in again", func(c *chat) {
			a, creds, _ := c.accounts().Get(c.Context(), "x")
			if _, err := c.accounts().Put(c.Context(), a, &creds, account.PutReplace); err != nil {
				c.Fatal(err)
			}
			c.refresh()
		}, routing.KindLoginUnavailable, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, nil)
			c.second() // strict binding: it is there and not used
			h := c.open()
			c.ok(h, "one")
			before := c.route(h)
			tt.change(c)
			_, _, err := h.Send(t.Context(), "two", "m2")
			kind(t, err, tt.want)
			if after := c.route(h); after.Binding != before.Binding || len(c.runner.jobs) != 1 {
				t.Errorf("something moved: %+v", after.Binding)
			}
			if tt.back != nil {
				tt.back(c)
				if turn := c.ok(h, "three"); c.lastJob().ResumeSessionID == "" || turn.Route.Provider != "codex" {
					t.Errorf("turn = %+v", turn)
				}
			}
		})
	}
}

func TestMoveToAnotherLogin(t *testing.T) {
	t.Parallel()
	moving := func(cfg *Config, _ *chat) { cfg.Conversations.Routing.MoveLogins = true }
	setup := func(t *testing.T) (*chat, *Conversation, conversation.Binding) {
		c := newChat(t, moving)
		c.second()
		h := c.open()
		c.ok(h, "one")
		return c, h, c.route(h).Binding
	}
	t.Run("after quota", func(t *testing.T) {
		t.Parallel()
		c, h, old := setup(t)
		c.tire("x")
		c.ok(h, "two")
		now := c.route(h).Binding
		if now.Login.AccountID != "y" || now.SessionID != old.SessionID || now.Dir == old.Dir || now.Revision != old.Revision+1 {
			t.Errorf("binding = %+v", now)
		}
		if req := c.lastJob(); req.ResumeSessionID != old.SessionID || req.Prompt != "two" {
			t.Errorf("request = %+v", req)
		}
		if got := c.dirs(h); !slices.Equal(got, []string{now.Dir}) {
			t.Errorf("the old copy stayed: %v", got)
		}
		b, _ := os.ReadFile(filepath.Join(c.root, h.ID(), now.Dir, "home", "state", "login"))
		if string(b) != "y" {
			t.Errorf("a login file came along: %q", b)
		}
	})
	t.Run("without a record", func(t *testing.T) {
		t.Parallel()
		c, h, old := setup(t)
		c.runner.evidence = func(string) cli.Evidence { return cli.Evidence{Agent: true, Stream: true, Resume: true} }
		c.tire("x")
		_, _, err := h.Send(t.Context(), "two", "m2")
		kind(t, err, routing.KindQuotaExhausted)
		if c.route(h).Binding != old {
			t.Error("it moved")
		}
	})
	for name, content := range map[string]string{"a declared token": "tok-old-and-rotated", "a file nobody can read": "PACKED"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, h, old := setup(t)
			log := filepath.Join(c.root, h.ID(), old.Dir, "home", "state", old.SessionID+".log")
			if err := os.WriteFile(log, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			c.tire("x")
			kind(t, TurnError(c.send(h, "two")), routing.KindTransferRefused)
			r := c.route(h)
			if len(c.runner.jobs) != 1 || r.Binding != old || r.Pending != nil || !slices.Equal(c.dirs(h), []string{old.Dir}) {
				t.Errorf("state = %+v, %v", r, c.dirs(h))
			}
			// The refused login no longer counts as a way out.
			_, _, err := h.Send(t.Context(), "three", "m3")
			kind(t, err, routing.KindQuotaExhausted)
		})
	}
	t.Run("the session is not confirmed", func(t *testing.T) {
		t.Parallel()
		c, h, old := setup(t)
		c.set(func() { c.silent = true })
		c.fail = func(run.Request) *run.Result { return &run.Result{SessionMismatch: true} }
		c.tire("x")
		kind(t, TurnError(c.send(h, "two")), routing.KindCLIFailed)
		if r := c.route(h); r.Binding != old || r.Pending != nil || !slices.Equal(c.dirs(h), []string{old.Dir}) {
			t.Errorf("state = %+v, %v", r, c.dirs(h))
		}
	})
	t.Run("a busy login is waited for, not left", func(t *testing.T) {
		t.Parallel()
		c, h, old := setup(t)
		if _, err := c.accounts().Acquire(t.Context(), account.AcquireRequest{AccountID: "x", Provider: "cli:codex"}); err != nil {
			t.Fatal(err)
		}
		kind(t, TurnError(c.send(h, "two")), routing.KindBusy)
		if c.route(h).Binding != old {
			t.Error("it moved")
		}
	})
}

// A lost worker leaves the route as it last saved it.
func TestLostTurn(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	c.ok(h, "one")
	r := c.route(h)
	lost := conversation.Turn{ID: "lost", ConversationID: h.ID(), ClientMessageID: "m2", LeaseUntil: c.clock().Add(-time.Minute)}
	if _, err := c.store.ClaimRoutedTurn(t.Context(), lost, r.Revision); err != nil {
		t.Fatal(err)
	}
	r.Pending = &conversation.Pending{State: conversation.PendingLaunched, Login: account.Login{AccountID: "c"}, Dir: "half"}
	if _, err := c.store.SaveRoute(t.Context(), h.ID(), "lost", r); err != nil {
		t.Fatal(err)
	}
	// Its directory may hold the only copy of a token, for as long as the login is uncertain.
	half := filepath.Join(c.root, h.ID(), "half")
	if err := os.MkdirAll(filepath.Join(half, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, _, _ := c.accounts().Get(t.Context(), "c")
	if err := os.WriteFile(filepath.Join(half, "login.json"), fmt.Appendf(nil, `{"AccountID":"c","Generation":%q}`, a.Generation), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := c.accounts().Acquire(t.Context(), account.AcquireRequest{AccountID: "c", Provider: "cli:claude"})
	if err != nil {
		t.Fatal(err)
	}
	s := c.client.ConversationService()
	if n, err := s.RecoverStale(t.Context()); n != 1 || err != nil {
		t.Fatalf("recovered %d, %v", n, err)
	}
	if turn, _ := h.Turn(t.Context(), "lost"); routing.KindOf(TurnError(turn)) != routing.KindInterrupted || !strings.Contains(turn.Reason, "may not remember") {
		t.Errorf("turn = %+v", turn)
	}
	if got := c.route(h); got.Pending != nil || got.Binding != r.Binding {
		t.Errorf("route = %+v", got)
	}
	if n, err := s.CleanSessions(t.Context()); n != 0 || err != nil {
		t.Errorf("cleaned %d, %v", n, err)
	}
	if err := c.accounts().Release(t.Context(), "c", l.ID, l.Account.Revision, "", account.Outcome{Success: true, FilesStored: true}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CleanSessions(t.Context()); n != 1 || err != nil {
		t.Errorf("cleaned %d, %v", n, err)
	}
	c.ok(h, "three")
	if req := c.lastJob(); req.ResumeSessionID != r.Binding.SessionID || req.Prompt != "three" {
		t.Errorf("request = %+v", req)
	}
}

func TestRetiredModel(t *testing.T) {
	t.Parallel()
	c := newChat(t, func(cfg *Config, _ *chat) {
		cfg.Conversations.Routing.Replace = map[string]map[string]string{"codex": {"brook": "reed"}}
	})
	h := c.open()
	c.ok(h, "one")
	c.runner.models["x"] = c.runner.models["x"][1:]
	c.refresh()
	_, _, err := h.Send(t.Context(), "two", "m2")
	kind(t, err, routing.KindUnsupportedCapability) // no record of a resume with another model
	c.runner.evidence = func(string) cli.Evidence {
		return cli.Evidence{Agent: true, Stream: true, Resume: true, ResumeModel: true}
	}
	if turn := c.ok(h, "two"); turn.Route.RawModel != "reed" || c.route(h).Binding.RawModel != "reed" {
		t.Errorf("turn = %+v", turn.Route)
	}
	c.runner.models["x"] = c.runner.models["x"][:1] // reed is gone too, and has no successor
	c.refresh()
	_, _, err = h.Send(t.Context(), "three", "m3")
	kind(t, err, routing.KindModelUnavailable)
}

func TestConversationConfig(t *testing.T) {
	t.Parallel()
	base := newChat(t, nil).client.cfg
	for name, change := range map[string]func(*Config){
		"no workspace": func(c *Config) { c.Workspace = nil },
		"no routing":   func(c *Config) { c.Conversations.Routing = nil },
		"no state":     func(c *Config) { c.Conversations.Routing.StateRoot = "" },
		"plain store":  func(c *Config) { c.Conversations.Store = struct{ conversation.Store }{c.Conversations.Store} },
		"unknown content": func(c *Config) {
			dir := t.TempDir()
			_ = os.Chmod(dir, 0o700)
			_ = os.WriteFile(filepath.Join(dir, "old"), nil, 0o600)
			c.Conversations.Routing.StateRoot = dir
		},
		"no grant":  func(c *Config) { c.Conversations.Routing.Transfer = &conversation.Transfer{} },
		"short key": func(c *Config) { c.ChoiceKey = []byte("short") },
	} {
		cfg := base
		conv, r := *base.Conversations, *base.Conversations.Routing
		conv.Routing, cfg.Conversations = &r, &conv
		change(&cfg)
		if _, err := NewClient(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A workspace that leads to the sessions is refused.
	c := newChat(t, func(cfg *Config, c *chat) {
		cfg.Workspace = func(context.Context, account.Subject, string, string) (Task, error) {
			return Task{Workspace: filepath.Dir(c.root)}, nil
		}
	})
	_, err := c.client.NewConversation(t.Context(), ConversationSettings{Task: "repo"})
	kind(t, err, routing.KindInternal)
}

// A turn ID of somebody else's conversation gets nothing out of one's own.
func TestTurnOfAnotherConversation(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	theirs := c.open()
	secret := c.ok(theirs, "secret")
	c.mu.Lock()
	c.subject = account.Subject{UserID: "mallory"}
	c.mu.Unlock()
	mine := c.open()
	for name, read := range map[string]func(context.Context, string) (conversation.Turn, error){"Turn": mine.Turn, "Wait": mine.Wait} {
		got, err := read(t.Context(), secret.ID)
		kind(t, err, routing.KindNotFound)
		if got != (conversation.Turn{}) {
			t.Errorf("%s returned %+v", name, got)
		}
	}
}

// The limit of the usual model does not stop a message that names another one, and the other way round.
func TestOverrideWhileAModelRests(t *testing.T) {
	t.Parallel()
	c := newChat(t, func(cfg *Config, _ *chat) { cfg.AllowUnverifiedJobs = true })
	h := c.open(WithModel("brook"))
	c.ok(h, "one")
	rest := func(model string) {
		l, err := c.accounts().Acquire(t.Context(), account.AcquireRequest{AccountID: "x", Provider: "cli:codex", Inspect: true})
		if err != nil {
			t.Fatal(err)
		}
		o := account.Outcome{QuotaExceeded: true, CooldownUntil: c.clock().Add(time.Hour), FilesStored: true}
		if err := c.accounts().Release(t.Context(), "x", l.ID, l.Account.Revision, model, o); err != nil {
			t.Fatal(err)
		}
	}
	rest("brook")
	if turn := c.ok(h, "two", WithModel("atlas")); turn.Route.RawModel != "atlas" {
		t.Errorf("route = %+v", turn.Route)
	}
	_, _, err := h.Send(t.Context(), "three", "m3")
	kind(t, err, routing.KindQuotaExhausted)
	rest("atlas")
	_, _, err = h.Send(t.Context(), "three", "m3", WithModel("atlas"))
	kind(t, err, routing.KindQuotaExhausted)
	if turn := c.ok(h, "four", WithModel("reed")); turn.Route.RawModel != "reed" {
		t.Errorf("route = %+v", turn.Route)
	}
}

// The same for a limit that brook and atlas share: neither runs, on whatever login it is used up, and
// reed goes on where the conversation is.
func TestConversationWhileAGroupRests(t *testing.T) {
	t.Parallel()
	c := newChat(t, func(cfg *Config, c *chat) {
		cfg.AllowUnverifiedJobs, cfg.Conversations.Routing.MoveLogins = true, true
		c.runner.adapter = termsCLI{group: []string{"brook", "atlas"}}
	})
	c.second()
	h := c.open(WithModel("brook"))
	c.ok(h, "one")
	until := c.clock().Add(time.Hour)
	for _, id := range []string{"x", "y"} {
		l, err := c.accounts().Acquire(t.Context(), account.AcquireRequest{AccountID: id, Provider: "cli:codex", Inspect: true})
		if err != nil {
			t.Fatal(err)
		}
		o := account.Outcome{QuotaExceeded: true, CooldownUntil: until, QuotaGroup: "g", FilesStored: true}
		if err := c.accounts().Release(t.Context(), id, l.ID, l.Account.Revision, "some-other-model", o); err != nil {
			t.Fatal(err)
		}
	}
	for name, opts := range map[string][]Option{"no name": nil, "its neighbour": {WithModel("atlas")}} {
		_, _, err := h.Send(t.Context(), "two", "m2", opts...)
		kind(t, err, routing.KindQuotaExhausted)
		var e *routing.Error
		if !errors.As(err, &e) || !e.RetryAfter.Equal(until) {
			t.Errorf("%s: %+v, want the reset time", name, err)
		}
	}
	turn := c.ok(h, "three", WithModel("reed"))
	if turn.Route.RawModel != "reed" || c.route(h).Binding.Login.AccountID != "x" {
		t.Errorf("route = %+v", turn.Route)
	}
}

// Naming a model when a conversation is created names it for all its messages. In one message it holds
// for that message, and what nobody named is not started.
func TestConversationWithAModelThatRunsOnlyWhenNamed(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, change func(*Config)) *chat {
		return newChat(t, func(cfg *Config, c *chat) {
			cfg.AllowUnverifiedJobs = true
			c.runner.adapter = termsCLI{onlyNamed: []string{"reed", "dear"}}
			c.runner.models["x"] = append(slices.Clone(c.runner.models["x"]), entry("dear"))
			if change != nil {
				change(cfg)
			}
		})
	}
	ran := func(t *testing.T, turn conversation.Turn, want string) {
		t.Helper()
		if turn.Route.RawModel != want {
			t.Errorf("%s ran, want %s", turn.Route.RawModel, want)
		}
	}
	for name, opt := range map[string]Option{"reed": WithModel("reed"), "dear": WithRawModel("codex", "dear")} {
		t.Run("named at creation: "+name, func(t *testing.T) {
			t.Parallel()
			c := setup(t, nil)
			h := c.open(opt)
			ran(t, c.ok(h, "one"), name)
			ran(t, c.ok(h, "two"), name)
			cfg := c.client.cfg
			if err := c.client.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			var err error
			if c.client, err = NewClient(cfg); err != nil {
				t.Fatal(err)
			}
			if h, err = c.client.OpenConversation(t.Context(), h.ID()); err != nil {
				t.Fatal(err)
			}
			ran(t, c.ok(h, "after a restart"), name)

			// It is not kept when it may no longer be used.
			c.perms.Providers[0].Models = []string{"brook"}
			jobs := len(c.runner.jobs)
			_, _, err = h.Send(t.Context(), "withdrawn", "m9")
			kind(t, err, routing.KindModelUnavailable)
			if len(c.runner.jobs) != jobs {
				t.Error("a CLI was started")
			}
		})
	}
	t.Run("named in one message", func(t *testing.T) {
		t.Parallel()
		c := setup(t, nil)
		h := c.open()
		ran(t, c.ok(h, "one"), "brook")
		ran(t, c.ok(h, "two", WithModel("reed")), "reed")
		ran(t, c.ok(h, "three"), "brook")
	})
	t.Run("only preferred", func(t *testing.T) {
		t.Parallel()
		c := setup(t, nil)
		if _, err := c.client.UpdatePreferences(t.Context(), routing.Patch{Set: routing.Settings{Model: ptr("reed")}}, 0); err != nil {
			t.Fatal(err)
		}
		ran(t, c.ok(c.open(), "one"), "brook")
	})
	t.Run("the successor of a model that is gone", func(t *testing.T) {
		t.Parallel()
		c := setup(t, func(cfg *Config) {
			cfg.Conversations.Routing.Replace = map[string]map[string]string{"codex": {"brook": "reed"}}
		})
		h := c.open()
		ran(t, c.ok(h, "one"), "brook")
		c.runner.models["x"] = c.runner.models["x"][1:]
		c.refresh()
		_, _, err := h.Send(t.Context(), "two", "m2")
		kind(t, err, routing.KindModelUnavailable)
		if got := c.route(h).Binding.RawModel; got != "brook" {
			t.Errorf("bound to %s", got)
		}
		ran(t, c.ok(h, "three", WithModel("reed")), "reed")
	})
}
