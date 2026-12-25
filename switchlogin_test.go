package aicli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
)

// newLogins is a chat with two Codex logins, x and y, whose host lets callers change between them.
func newLogins(t *testing.T, change func(*conversation.Transfer)) *chat {
	c := newChat(t, transferWith(func(tr *conversation.Transfer) {
		tr.Logins = true
		if change != nil {
			change(tr)
		}
	}))
	c.second()
	return c
}

func (c *chat) otherLogin(h *Conversation, id string) {
	c.Helper()
	if v, err := h.SwitchLogin(c.Context(), id); err != nil || !v.AnotherLogin || v.SwitchTo != "" {
		c.Fatalf("%+v, %v", v, err)
	}
}

func TestSwitchLogin(t *testing.T) {
	t.Parallel()
	// Grant is about other providers. This one has seen the conversation.
	c := newLogins(t, func(tr *conversation.Transfer) { tr.Grant = nil })
	c.runner.evidence = effortEvidence
	h := c.open(WithTier(model.High), WithEffort(model.EffortLow))
	c.ok(h, "one")
	old := c.route(h)
	c.otherLogin(h, "")
	if info, err := h.Info(t.Context()); err != nil || !info.Route.AnotherLogin || len(c.runner.jobs) != 1 || c.route(h).Binding != old.Binding {
		t.Errorf("after the request: %+v, %v", info.Route, err)
	}
	// What this message names does not bind, as in any other message.
	turn := c.ok(h, "two", WithEffort(model.EffortHigh))
	req, now := c.lastJob(), c.route(h)
	if who(req.CredentialFiles) != "y" || req.ResumeSessionID != "" || strings.Contains(req.SessionDir, old.Binding.Dir) || req.Effort != "high" ||
		!strings.HasSuffix(req.Prompt, "> one\nAssistant:\n> re: one\nEND OF HISTORY\n\ntwo") || c.history(h) != conversation.HistoryComplete {
		t.Errorf("request = %+v", req)
	}
	want := old.Binding
	want.Login, want.SessionID, want.Dir, want.Revision = now.Binding.Login, "native-session-2", now.Binding.Dir, old.Binding.Revision+1
	if now.Binding != want || now.Binding.Login.AccountID != "y" || now.Selection != old.Selection || now.Switch != nil || now.Pending != nil || !slices.Equal(c.dirs(h), []string{now.Binding.Dir}) {
		t.Errorf("route = %+v, %v", now, c.dirs(h))
	}
	c.ok(h, "three")
	if req := c.lastJob(); who(req.CredentialFiles) != "y" || req.ResumeSessionID != "native-session-2" || req.Prompt != "three" || req.Effort != "low" || req.Model != "atlas" {
		t.Errorf("request = %+v", req)
	}
	if info, err := h.Info(t.Context()); err != nil || info.Route.AnotherLogin {
		t.Errorf("%+v, %v", info.Route, err)
	}
	if s := fmt.Sprintf("%+v", turn.Route); strings.Contains(s, "native") || turn.AccountID != "" {
		t.Errorf("the turn names what it must not: %s", s)
	}
	c.otherLogin(h, "x") // and back, by name
	c.ok(h, "four")
	if req := c.lastJob(); who(req.CredentialFiles) != "x" || strings.Count(req.Prompt, "Assistant:\n") != 3 {
		t.Errorf("request = %+v", req)
	}
}

func TestSwitchLoginAfterALimit(t *testing.T) {
	t.Parallel()
	c := newLogins(t, nil)
	h := c.open()
	c.ok(h, "one")
	c.tire("x")
	_, _, err := h.Send(t.Context(), "two", "m2")
	kind(t, err, routing.KindQuotaExhausted) // it never happens by itself
	c.otherLogin(h, "")
	c.ok(h, "two")
	if got := who(c.lastJob().CredentialFiles); got != "y" {
		t.Errorf("ran on %q", got)
	}
}

// Someone who signs in again under the same ID has another login.
func TestSwitchLoginToANewSignIn(t *testing.T) {
	t.Parallel()
	c := newLogins(t, nil)
	c.runner.adapter = wholeCLI{}
	h := c.open()
	c.ok(h, "one")
	a, creds, err := c.accounts().Get(t.Context(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.accounts().Put(t.Context(), a, &creds, account.PutReplace); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	_, _, err = h.Send(t.Context(), "two", "m2")
	kind(t, err, routing.KindLoginUnavailable)
	c.otherLogin(h, "x")
	c.ok(h, "two")
	if got := who(c.lastJob().CredentialFiles); got != "x" {
		t.Errorf("ran on %q", got)
	}
}

func TestSwitchLoginRefused(t *testing.T) {
	t.Parallel()
	one := func(c *chat, h *Conversation) { c.ok(h, "one") }
	for _, tt := range []struct {
		name   string
		logins bool
		id     string
		before func(*chat, *Conversation)
		want   routing.Kind
	}{
		{"not allowed by the host", false, "", one, routing.KindForbidden},
		{"no message yet", true, "", nil, routing.KindSelectionConflict},
		{"the login that it has", true, "x", one, routing.KindSelectionConflict},
		{"an unknown login", true, "nobody", one, routing.KindLoginUnavailable},
		{"a login of another provider", true, "c", one, routing.KindLoginUnavailable},
		{"the others are at their limit", true, "", func(c *chat, h *Conversation) { one(c, h); c.tire("y") }, routing.KindQuotaExhausted},
		{"the others are broken", true, "", func(c *chat, h *Conversation) {
			one(c, h)
			c.outcome("y", account.Outcome{AuthInvalidConfirmed: true})
		}, routing.KindLoginUnavailable},
		{"there is no other", true, "", func(c *chat, h *Conversation) {
			one(c, h)
			if err := c.accounts().Remove(c.Context(), "y", true); err != nil {
				c.Fatal(err)
			}
		}, routing.KindLoginUnavailable},
		{"a running turn", true, "", func(c *chat, h *Conversation) {
			one(c, h)
			c.set(func() { c.block = make(chan struct{}) })
			c.Cleanup(func() { close(c.block) })
			if _, _, err := h.Send(c.Context(), "two", "m2"); err != nil {
				c.Fatal(err)
			}
		}, routing.KindConflict},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newLogins(t, func(tr *conversation.Transfer) { tr.Logins = tt.logins })
			h := c.open()
			if tt.before != nil {
				tt.before(c, h)
			}
			_, err := h.SwitchLogin(t.Context(), tt.id)
			kind(t, err, tt.want)
			if r := c.route(h); r.Switch != nil {
				t.Errorf("route = %+v", r)
			}
		})
	}
}

// What was possible when it was asked for may no longer be when the next message comes.
func TestSwitchLoginNoLongerPossible(t *testing.T) {
	t.Parallel()
	c := newLogins(t, nil)
	h := c.open()
	c.ok(h, "one")
	c.otherLogin(h, "")
	c.tire("y")
	_, _, err := h.Send(t.Context(), "two", "m2")
	kind(t, err, routing.KindQuotaExhausted)
	c.switchTo(h, WithProvider("claude")) // another request replaces it
	if turn := c.ok(h, "two"); turn.Route.Provider != "claude" {
		t.Errorf("route = %+v", turn.Route)
	}

	c = newLogins(t, nil)
	h = c.open()
	c.ok(h, "one")
	c.otherLogin(h, "")
	c.client.cfg.Conversations.Routing.Transfer.Logins = false
	h = c.restart(h)
	_, _, err = h.Send(t.Context(), "two", "m2")
	kind(t, err, routing.KindForbidden)
	c.ok(h, "two") // the request is gone
	if got := who(c.lastJob().CredentialFiles); got != "x" {
		t.Errorf("ran on %q", got)
	}
}

func TestSwitchLoginFailsOnTheFirstMessage(t *testing.T) {
	t.Parallel()
	c := newLogins(t, nil)
	h := c.open()
	c.ok(h, "one")
	old := c.route(h).Binding
	c.otherLogin(h, "")
	c.set(func() {
		c.fail = func(run.Request) *run.Result {
			return &run.Result{QuotaExceeded: true, ErrorKind: run.ErrorKindQuota}
		}
	})
	kind(t, TurnError(c.send(h, "two")), routing.KindQuotaExhausted)
	if r := c.route(h); r.Binding != old || r.Switch != nil || r.Pending != nil || !slices.Equal(c.dirs(h), []string{old.Dir}) {
		t.Errorf("route = %+v", r)
	}
	c.set(func() { c.fail = nil })
	c.ok(h, "three")
	if req := c.lastJob(); who(req.CredentialFiles) != "x" || req.ResumeSessionID != old.SessionID {
		t.Errorf("request = %+v", req)
	}
}
