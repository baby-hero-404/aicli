package aicli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

func transferWith(change func(*conversation.Transfer)) func(*Config, *chat) {
	return func(cfg *Config, _ *chat) { change(cfg.Conversations.Routing.Transfer) }
}

// summarizer answers the summary calls and counts them.
func (c *chat) summarizer(text string) *int {
	n := new(int)
	c.runner.answer = func(string) *run.OneShotResult {
		*n++
		return &run.OneShotResult{Success: true, FinalMessage: text}
	}
	return n
}

func (c *chat) talk(h *Conversation, from, to int) {
	c.Helper()
	for i := from; i <= to; i++ {
		c.ok(h, fmt.Sprintf("message %d", i))
	}
}

// checkpoint waits for the first summary.
func (c *chat) checkpoint(h *Conversation) conversation.Checkpoint {
	c.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		cp, err := c.store.LoadCheckpoint(c.Context(), h.ID())
		if err != nil {
			c.Fatal(err)
		}
		if cp.Text != "" {
			return cp
		}
		if time.Now().After(deadline) {
			c.Fatal("no checkpoint")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *chat) switchTo(h *Conversation, opts ...Option) {
	c.Helper()
	if _, err := h.SwitchProvider(c.Context(), opts...); err != nil {
		c.Fatal(err)
	}
}

// history is what the end of the last turn says about what its session was told.
func (c *chat) history(h *Conversation) string {
	c.Helper()
	events, err := h.Events(c.Context(), 0, 500)
	if err != nil {
		c.Fatal(err)
	}
	return events[len(events)-1].Meta[conversation.MetaHistory]
}

func TestSwitchProvider(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	calls := c.summarizer("never asked for")
	h := c.open()
	c.ok(h, "message 1")
	c.ok(h, "message 2 with tok-abc")
	old := c.route(h).Binding
	c.switchTo(h, WithProvider("claude"), WithTier(model.High))
	info, err := h.Info(t.Context())
	if err != nil || info.Route.SwitchTo != "claude" || info.Route.Now.Provider != "codex" || len(c.runner.jobs) != 2 {
		t.Errorf("after the request: %+v, %v", info.Route, err)
	}
	turn := c.ok(h, "message 3")
	if turn.Route.Provider != "claude" || turn.Route.RawModel != "atlas-v2" {
		t.Errorf("route = %+v", turn.Route)
	}
	// Everything fits, so it is sent word for word and no model is asked to summarize it.
	req, now := c.lastJob(), c.route(h)
	if req.ResumeSessionID != "" || strings.Contains(req.SessionDir, old.Dir) || !strings.HasSuffix(req.Prompt, "END OF HISTORY\n\nmessage 3") ||
		!strings.Contains(req.Prompt, "User:\n> message 1\nAssistant:\n> re: message 1\nUser:\n> message 2 with [REDACTED]\n") || *calls != 0 {
		t.Errorf("%d summary calls, request = %+v", *calls, req)
	}
	if got := c.history(h); got != conversation.HistoryComplete {
		t.Errorf("history = %q", got)
	}
	if now.Binding.Provider != "claude" || now.Binding.Login.AccountID != "c" || now.Binding.SessionID != "native-session-2" || now.Binding.Revision != old.Revision+1 ||
		now.Switch != nil || now.Pending != nil || !slices.Equal(c.dirs(h), []string{now.Binding.Dir}) {
		t.Errorf("route = %+v, %v", now, c.dirs(h))
	}
	c.ok(h, "message 4")
	if got := c.history(h); got != "" {
		t.Errorf("a turn that was told nothing says %q", got)
	}
	if req := c.lastJob(); req.ResumeSessionID != "native-session-2" || req.Prompt != "message 4" || !req.PromptViaStdin || req.Model != "atlas-v2" {
		t.Errorf("request = %+v", req)
	}
	// The history goes on under the same ID, with the provider of each turn.
	events, _ := h.Events(t.Context(), 0, 500)
	var providers []string
	for _, e := range events {
		if e.Kind == stream.KindTurnCompleted {
			providers = append(providers, e.Meta["provider"])
		}
		if strings.Contains(fmt.Sprint(e), "native-session") {
			t.Errorf("a native ID is in the history: %+v", e)
		}
	}
	if !slices.Equal(providers, []string{"codex", "codex", "claude", "claude"}) {
		t.Errorf("providers = %v", providers)
	}
}

// Codex counts the tokens of its whole session. A turn shows its own, also after the conversation left for
// another provider and came back to a new session.
func TestTurnsShowTheirOwnTokens(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	c.summarizer("s")
	h := c.open()
	n, scope := 0, stream.UsageCumulative
	c.fail = func(req run.Request) *run.Result {
		meta := map[string]string{"input_tokens": strconv.Itoa(n), "output_tokens": "0", "total_tokens": strconv.Itoa(n)}
		if scope != "" {
			meta[stream.MetaUsageScope] = scope
		}
		req.OnEvent(stream.Event{Kind: stream.KindTurnCompleted, Meta: meta})
		return nil
	}
	for i, tt := range []struct {
		to, scope string
		reported  int
		want      string
	}{
		{"", stream.UsageCumulative, 100, "100"},
		{"", stream.UsageCumulative, 250, "150"},
		{"claude", "", 40, "40"},
		{"", "", 45, "45"},
		{"codex", stream.UsageCumulative, 300, "300"}, // a new session: nothing to take off
		{"", stream.UsageCumulative, 330, "30"},
	} {
		if tt.to != "" {
			c.switchTo(h, WithProvider(tt.to))
		}
		c.set(func() { n, scope = tt.reported, tt.scope })
		turn := c.ok(h, fmt.Sprintf("message %d", i))
		events, err := h.Events(t.Context(), 0, 500)
		if err != nil {
			t.Fatal(err)
		}
		last := events[len(events)-1]
		if last.TurnID != turn.ID || last.Meta["total_tokens"] != tt.want {
			t.Errorf("message %d: %v, want %s", i, last.Meta, tt.want)
		}
		if strings.Contains(fmt.Sprint(last.Meta), "native-session") {
			t.Errorf("message %d: a native ID in %v", i, last.Meta)
		}
	}
}

func (c *chat) forbidProviders() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.perms.ForbidProviderFallback = true
}

// A message that names another provider than the one the conversation is about to go to is refused, also
// when it names nothing else.
func TestSwitchConflictsWithTheMessage(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	c.switchTo(h, WithProvider("claude"))
	for _, opts := range [][]Option{{WithProvider("codex")}, {WithProvider("codex"), WithTier(model.High)}, {WithRawModel("codex", "brook")}} {
		_, _, err := h.Send(t.Context(), "one", "m1", opts...)
		kind(t, err, routing.KindSelectionConflict)
	}
	if r := c.route(h); len(c.runner.jobs) != 0 || r.Switch == nil {
		t.Errorf("%d jobs, route %+v", len(c.runner.jobs), r)
	}
	if turn := c.ok(h, "one", WithProvider("claude")); turn.Route.Provider != "claude" {
		t.Errorf("route = %+v", turn.Route)
	}
}

func TestSwitchRequests(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	for _, tt := range []struct {
		opts []Option
		want routing.Kind
	}{
		{nil, routing.KindInvalidRequest},
		{[]Option{WithTier(model.High)}, routing.KindInvalidRequest},
		{[]Option{WithProvider("codex")}, routing.KindSelectionConflict},
		{[]Option{WithProvider("claude"), WithModel("reed")}, routing.KindNoEligibleRoute},
	} {
		_, err := h.SwitchProvider(t.Context(), tt.opts...)
		kind(t, err, tt.want)
	}
	c.switchTo(h, WithProvider("claude"), WithTier(model.High))
	c.switchTo(h, WithProvider("claude"), WithTier(model.Medium)) // replaces the first
	c.set(func() { c.granted["claude"] = false })
	_, _, err := h.Send(t.Context(), "one", "m1")
	kind(t, err, routing.KindForbidden)
	if r := c.route(h); r.Switch != nil || r.Binding.Provider != "codex" {
		t.Errorf("route = %+v", r)
	}
	_, err = h.SwitchProvider(t.Context(), WithProvider("claude"))
	kind(t, err, routing.KindForbidden)
	c.set(func() { c.granted["claude"] = true })
	c.switchTo(h, WithProvider("claude"), WithTier(model.High))
	c.switchTo(h, WithProvider("claude"), WithTier(model.Medium))
	// An empty conversation has nothing to tell and spends nothing on a summary.
	if turn := c.ok(h, "one"); turn.Route.RawModel != "spring" || c.lastPrompt() != "one" || len(c.runner.asked) != 0 {
		t.Errorf("turn = %+v, prompt %q", turn.Route, c.lastPrompt())
	}
}

// long is a message of a known size; with its answer it takes about 240 bytes of a transfer.
func long(i int) string { return fmt.Sprintf("message %d %s", i, strings.Repeat("x", 100)) }

func (c *chat) talkLong(h *Conversation, from, to int) {
	c.Helper()
	for i := from; i <= to; i++ {
		c.ok(h, long(i))
	}
}

// quoted lists which of the long messages a prompt holds.
func quoted(prompt string) (out []int) {
	for i := range 100 {
		if strings.Contains(prompt, "> "+long(i)+"\n") && strings.Contains(prompt, "> re: "+long(i)+"\n") {
			out = append(out, i)
		}
	}
	return out
}

func limited(turns, bytes int) func(*conversation.Transfer) {
	return func(tr *conversation.Transfer) { tr.MaxTurns, tr.MaxBytes = turns, bytes }
}

// answers makes the next summaries, once nothing is summarized in the background any more. asked returns the
// prompts for them.
func (c *chat) answers(h *Conversation, texts ...string) (again *Conversation, asked func() []string) {
	c.Helper()
	again = c.restart(h)
	before, n := len(c.runner.asked), 0
	c.runner.answer = func(string) *run.OneShotResult {
		n++
		return &run.OneShotResult{Success: true, FinalMessage: texts[min(n, len(texts))-1]}
	}
	return again, func() (out []string) {
		for _, r := range c.runner.asked[before:] {
			out = append(out, r.Prompt)
		}
		return out
	}
}

func broken(string) *run.OneShotResult { return &run.OneShotResult{ErrorKind: run.ErrorKindExit} }

// A summary costs a call, so there is none while the messages themselves can be handed over.
func TestNoSummaryBelowTheLimit(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	calls := c.summarizer("never")
	h := c.open()
	c.talkLong(h, 1, 12)
	c.switchTo(h, WithProvider("claude"))
	c.ok(h, "next")
	p := c.lastPrompt()
	if got := quoted(p); len(got) != 12 || strings.Contains(p, "ummary") || strings.Contains(p, "missing") {
		t.Errorf("%v in prompt:\n%s", got, p)
	}
	if err := c.client.Close(t.Context()); err != nil || *calls != 0 {
		t.Errorf("%d calls, %v", *calls, err)
	}
}

func TestCheckpoints(t *testing.T) {
	t.Parallel()
	c := newChat(t, transferWith(limited(0, 2000)))
	calls := c.summarizer("the older ones, native-session-1")
	h := c.open()
	c.talkLong(h, 1, 7)
	if cp, _ := c.store.LoadCheckpoint(t.Context(), h.ID()); *calls != 0 || cp.Text != "" {
		t.Fatalf("%d calls below the limit, %+v", *calls, cp)
	}
	c.talkLong(h, 8, 8) // now it is too much
	c.checkpoint(h)
	c.talkLong(h, 9, 9)
	c.switchTo(h, WithProvider("claude"))
	c.ok(h, "next")
	p := c.lastPrompt()
	got := quoted(p)
	if *calls != 1 || !strings.Contains(p, "> the older ones, [REDACTED]\n") || len(got) < 3 || got[len(got)-1] != 9 || len(p)-len("next") > 2000 {
		t.Errorf("%d calls, %v in prompt:\n%s", *calls, got, p)
	}
	// Every message is either in the summary or in the prompt, and none in both.
	ask := c.runner.asked[0]
	if both := append(quoted(ask.Prompt), got...); !slices.Equal(both, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}) || ask.Profile != "openai_codex_notools" {
		t.Errorf("summarized and sent: %v", both)
	}
	if got := c.history(h); got != conversation.HistorySummary {
		t.Errorf("history = %q", got)
	}

	t.Run("no transfer", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, func(cfg *Config, _ *chat) { cfg.Conversations.Routing.Transfer = nil })
		calls := c.summarizer("never")
		h := c.open()
		c.talk(h, 1, 6)
		_, err := h.SwitchProvider(t.Context(), WithProvider("claude"))
		kind(t, err, routing.KindForbidden)
		if err := c.client.Close(t.Context()); err != nil || *calls != 0 {
			t.Errorf("%d calls, %v", *calls, err)
		}
	})
	t.Run("a failed summary changes nothing", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, transferWith(limited(0, 1000)))
		h := c.open()
		c.runner.answer = broken
		c.talkLong(h, 1, 6)
		if err := c.client.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if cp, _ := c.store.LoadCheckpoint(t.Context(), h.ID()); cp.Text != "" {
			t.Errorf("checkpoint = %+v", cp)
		}
	})
}

// A summary in the background uses a login. The next message stops it, and starts once it has let go.
func TestMessageWaitsForTheStoppedSummary(t *testing.T) {
	t.Parallel()
	begun, ended := make(chan struct{}), make(chan struct{})
	c := newChat(t, transferWith(func(tr *conversation.Transfer) {
		tr.MaxTurns = 1
		tr.Summarize = func(ctx context.Context, _ conversation.SummaryRequest) (string, error) {
			close(begun)
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			close(ended)
			return "", ctx.Err()
		}
	}))
	h := c.open()
	c.talk(h, 1, 2)
	<-begun
	c.fail = func(run.Request) *run.Result {
		select {
		case <-ended:
		default:
			t.Error("the message ran beside the summary")
		}
		return &run.Result{ErrorKind: run.ErrorKindExit} // and makes no summary itself
	}
	c.send(h, "three")
}

// What was not summarized before the switch is summarized then: only the oldest part, with the summary
// that there is.
func TestSummaryOnDemand(t *testing.T) {
	t.Parallel()
	c := newChat(t, transferWith(limited(0, 2000)))
	c.runner.answer = broken
	h := c.open()
	c.talkLong(h, 1, 9)
	h, asked := c.answers(h, "part one")
	c.switchTo(h, WithProvider("claude"))
	c.ok(h, "next")
	p, prompts := c.lastPrompt(), asked()
	if len(prompts) != 1 || !slices.Equal(append(quoted(prompts[0]), quoted(p)...), []int{1, 2, 3, 4, 5, 6, 7, 8, 9}) || !strings.Contains(p, "> part one\n") {
		t.Fatalf("%d calls, prompt:\n%s", len(prompts), p)
	}
	for _, heading := range []string{"Goal", "Constraints", "Progress", "Decisions", "Next steps", "Context"} {
		if !strings.Contains(prompts[0], "\n## "+heading) {
			t.Errorf("the summary is asked for without %q", heading)
		}
	}

	// Back again: what the summary covers is not read a second time.
	h = c.restart(h)
	c.runner.answer = broken
	c.talkLong(h, 10, 16)
	h, asked = c.answers(h, "parts one and two")
	c.switchTo(h, WithProvider("codex"))
	c.ok(h, "back")
	if prompts = asked(); len(prompts) != 1 || !strings.Contains(prompts[0], "> part one\n") || slices.Contains(quoted(prompts[0]), 1) || !strings.Contains(c.lastPrompt(), "> parts one and two\n") {
		t.Errorf("asked: %q", prompts)
	}
}

// A part too large for one call is summarized in several, so that nothing is lost unsaid.
func TestSummaryOfALongPart(t *testing.T) {
	t.Parallel()
	c := newChat(t, transferWith(limited(0, 2000)))
	c.runner.answer = broken
	h := c.open()
	c.fail = func(req run.Request) *run.Result {
		req.OnEvent(stream.Event{Kind: stream.KindAssistantText, Text: strings.Repeat("y", 100<<10) + "\n"})
		return nil
	}
	c.talk(h, 1, 4)
	c.set(func() { c.fail = nil })
	h, asked := c.answers(h, "part 1", "part 2")
	c.switchTo(h, WithProvider("claude"))
	c.ok(h, "next")
	if all := asked(); len(all) != 2 || !strings.Contains(all[0], "> message 1\n") || !strings.Contains(all[1], "> part 1\n") || !strings.Contains(all[1], "> message 4\n") || len(all[0]) > 300<<10 {
		t.Fatalf("%d calls", len(all))
	}
	if p := c.lastPrompt(); !strings.Contains(p, "> part 2\n") || len(p) > 2010 {
		t.Errorf("prompt:\n%s", p)
	}
}

func TestTransferWithoutASummary(t *testing.T) {
	t.Parallel()
	// A CLI without a text mode cannot be asked for a summary.
	noText := func(cfg *Config, c *chat) {
		evidence := c.runner.evidence
		c.runner.evidence = func(ref string) cli.Evidence {
			e := evidence(ref)
			e.Text = e.Text && ref != "openai_codex_notools"
			return e
		}
	}
	failing := func(_ *Config, c *chat) { c.runner.answer = broken }
	for name, change := range map[string]func(*Config, *chat){"no text mode": noText, "a failed call": failing} {
		t.Run(name+": the latest messages", func(t *testing.T) {
			t.Parallel()
			c := newChat(t, func(cfg *Config, c *chat) { change(cfg, c); limited(0, 2000)(cfg.Conversations.Routing.Transfer) })
			h := c.open()
			c.talkLong(h, 1, 9)
			c.switchTo(h, WithProvider("claude"))
			c.ok(h, "next")
			p := c.lastPrompt()
			if got := quoted(p); !slices.Equal(got, []int{3, 4, 5, 6, 7, 8, 9}) || !strings.Contains(p, "\nOlder messages are missing here.\n") || len(p)-len("next") > 2000 {
				t.Errorf("%v in prompt:\n%s", got, p)
			}
			if got := c.history(h); got != conversation.HistoryPartial {
				t.Errorf("history = %q", got)
			}
		})
		t.Run(name+": the host wants a summary", func(t *testing.T) {
			t.Parallel()
			c := newChat(t, func(cfg *Config, c *chat) {
				change(cfg, c)
				tr := cfg.Conversations.Routing.Transfer
				tr.MaxBytes, tr.NeedSummary = 1000, true
			})
			h := c.open()
			c.talkLong(h, 1, 5)
			old := c.route(h).Binding
			c.switchTo(h, WithProvider("claude"))
			kind(t, TurnError(c.send(h, "next")), routing.KindSummaryUnavailable)
			if r := c.route(h); r.Binding != old || r.Switch != nil || len(c.runner.jobs) != 5 {
				t.Errorf("route = %+v", r)
			}
			c.ok(h, "goes on") // with the source
		})
	}
	t.Run("an older summary and a gap", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, transferWith(limited(0, 2000)))
		c.summarizer("the beginning")
		h := c.open()
		c.talkLong(h, 1, 8)
		c.checkpoint(h)
		h = c.restart(h)
		c.runner.answer = broken
		c.talkLong(h, 9, 16)
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
		p := c.lastPrompt()
		if got := quoted(p); !strings.Contains(p, "> the beginning\n") || !strings.Contains(p, "\nMessages after the summary are missing here.\n") || len(got) == 0 || got[len(got)-1] != 16 {
			t.Errorf("%v in prompt:\n%s", got, p)
		}
		if got := c.history(h); got != conversation.HistoryPartial {
			t.Errorf("history = %q", got)
		}
	})
	t.Run("one message that is too large", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, transferWith(limited(0, 1000)))
		c.runner.answer = broken
		h := c.open()
		c.ok(h, "begin "+strings.Repeat("é", 2000)+" end")
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
		p := c.lastPrompt()
		if !strings.Contains(p, "> begin é") || !strings.Contains(p, "é end\n") || !strings.Contains(p, " bytes are missing here …]") || len(p)-len("next") > 1000 || !utf8.ValidString(p) {
			t.Errorf("%d bytes:\n%s", len(p), p)
		}
	})
	t.Run("the host's summarizer", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, transferWith(func(tr *conversation.Transfer) {
			tr.MaxBytes = 1000
			tr.Summarize = func(_ context.Context, r conversation.SummaryRequest) (string, error) {
				return fmt.Sprintf("%s said %d things in %d bytes", r.Provider, len(r.Exchanges), r.MaxBytes), nil
			}
		}))
		c.runner.answer = broken
		h := c.open()
		c.talkLong(h, 1, 5)
		c.tire("x") // the source could not do it
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
		if p := c.lastPrompt(); !strings.Contains(p, "> codex said ") || !strings.Contains(p, " things in 250 bytes\n") || !slices.Contains(quoted(p), 5) || slices.Contains(quoted(p), 1) || len(c.runner.asked) != 0 {
			t.Errorf("prompt:\n%s", p)
		}
	})
}

// A limit usually ends a turn halfway. Whoever goes on must know what was asked.
func TestTransferTellsUnfinishedTurns(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	c.ok(h, "one")
	c.fail = func(req run.Request) *run.Result {
		req.OnEvent(stream.Event{Kind: stream.KindAssistantText, Text: "I started"})
		return &run.Result{QuotaExceeded: true, ErrorKind: run.ErrorKindQuota}
	}
	kind(t, TurnError(c.send(h, "two")), routing.KindQuotaExhausted)
	c.set(func() { c.fail = nil })
	c.switchTo(h, WithProvider("claude"))
	c.ok(h, "go on")
	if p := c.lastPrompt(); !strings.Contains(p, "User:\n> two\nAssistant:\n> I started\n(This turn was not finished.)\nEND OF HISTORY\n\ngo on") || strings.Count(p, "not finished") != 1 {
		t.Errorf("prompt:\n%s", p)
	}
}

func TestTransferLimits(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		turns, bytes int
		summary      string
		want         []int
		history      string
		kind         routing.Kind
	}{
		{"two turns", 2, 0, "s", []int{5, 6}, conversation.HistorySummary, ""},
		{"bytes", 0, 1000, "s", []int{5, 6}, conversation.HistorySummary, ""},
		{"a summary that does not fit", 0, 1000, strings.Repeat("s", 1000), []int{4, 5, 6}, conversation.HistoryPartial, ""},
		{"no room for anything", 0, 100, "s", nil, "", routing.KindTransferRefused},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, transferWith(limited(tt.turns, tt.bytes)))
			c.runner.answer = broken
			h := c.open()
			c.talkLong(h, 1, 6)
			h, _ = c.answers(h, tt.summary)
			c.switchTo(h, WithProvider("claude"))
			turn := c.send(h, "next")
			kind(t, TurnError(turn), tt.kind)
			if tt.kind != "" {
				return
			}
			p := c.lastPrompt()
			if got := quoted(p); !slices.Equal(got, tt.want) || tt.bytes > 0 && len(p)-len("next") > tt.bytes || c.history(h) != tt.history {
				t.Errorf("%d bytes, %v, history %q:\n%s", len(p), got, c.history(h), p)
			}
		})
	}
}

// Whatever a login once was, it does not reach another provider.
func TestTransferLeavesSecretsBehind(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, a cli.Adapter) (*chat, *Conversation) {
		c := newChat(t, func(cfg *Config, _ *chat) { cfg.Conversations.Routing.MoveLogins = true })
		c.runner.adapter = a
		c.runner.models["tok-current"] = c.runner.models["x"]
		c.signIn("tok-current", "cli:codex", "openai_codex", nil)
		if err := c.accounts().Remove(t.Context(), "x", true); err != nil {
			t.Fatal(err)
		}
		c.refresh()
		h := c.open()
		c.ok(h, "keys: tok-current tok-rotated-long-ago native-session-1 end")
		return c, h
	}
	rotate := func(c *chat) {
		l, err := c.accounts().Acquire(c.Context(), account.AcquireRequest{AccountID: "tok-current", Provider: "cli:codex"})
		if err != nil {
			c.Fatal(err)
		}
		rev, err := c.accounts().SaveCredentials(c.Context(), "tok-current", l.ID, l.Account.Revision, account.Credentials{Files: map[string][]byte{"login": []byte("tok-after")}})
		if err != nil {
			c.Fatal(err)
		}
		if err := c.accounts().Release(c.Context(), "tok-current", l.ID, rev, "", account.Outcome{Success: true, FilesStored: true}); err != nil {
			c.Fatal(err)
		}
	}
	t.Run("declared formats", func(t *testing.T) {
		t.Parallel()
		c, h := setup(t, describingCLI{})
		rotate(c)
		c.runner.models["tok-after"] = c.runner.models["x"]
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
		if p := c.lastPrompt(); !strings.Contains(p, "keys: [REDACTED] [REDACTED] [REDACTED] end") {
			t.Errorf("prompt:\n%s", p)
		}
	})
	t.Run("summarized", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, transferWith(limited(0, 1000)))
		c.runner.answer = func(string) *run.OneShotResult {
			return &run.OneShotResult{Success: true, FinalMessage: "keys: tok-rotated-long-ago native-session-1 end"}
		}
		h := c.open()
		c.ok(h, "my key is tok-rotated-long-ago")
		c.talkLong(h, 2, 5)
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
		if p := c.lastPrompt(); !strings.Contains(p, "keys: [REDACTED] [REDACTED] end") {
			t.Errorf("prompt:\n%s", p)
		}
		for _, r := range c.runner.asked {
			if strings.Contains(r.Prompt, "tok-") {
				t.Errorf("the summarizer was told a secret:\n%s", r.Prompt)
			}
		}
	})
	t.Run("deleted, declared", func(t *testing.T) {
		t.Parallel()
		c, h := setup(t, describingCLI{})
		if err := c.accounts().Remove(t.Context(), "tok-current", true); err != nil {
			t.Fatal(err)
		}
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
	})
	for name, gone := range map[string]func(*chat){
		"rotated": rotate, "deleted": func(c *chat) { _ = c.accounts().Remove(c.Context(), "tok-current", true) },
	} {
		t.Run(name+" with unknown formats", func(t *testing.T) {
			t.Parallel()
			c, h := setup(t, keeperCLI{})
			gone(c)
			jobs := len(c.runner.jobs)
			c.switchTo(h, WithProvider("claude"))
			kind(t, TurnError(c.send(h, "next")), routing.KindTransferRefused)
			if len(c.runner.jobs) != jobs || len(c.runner.asked) != 0 {
				t.Error("something was sent")
			}
		})
	}
	t.Run("current with unknown formats", func(t *testing.T) {
		t.Parallel()
		c, h := setup(t, keeperCLI{})
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "next")
		if p := c.lastPrompt(); strings.Contains(p, "tok-current") {
			t.Errorf("prompt:\n%s", p)
		}
	})
}

// A tool is one short line, and only where the host allows it.
func TestTools(t *testing.T) {
	t.Parallel()
	for _, include := range []bool{false, true} {
		c := newChat(t, transferWith(func(tr *conversation.Transfer) { tr.IncludeTools = include }))
		h := c.open()
		c.fail = func(req run.Request) *run.Result {
			for _, e := range []stream.Event{
				{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: "read", Summary: "plan.txt"}},
				{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: "shell", Summary: "make\n\n  test"}},
				{Kind: stream.KindToolResult, Tool: &stream.Tool{Name: "shell", Summary: "it broke", IsError: true}},
				{Kind: stream.KindToolResult, Tool: &stream.Tool{Name: "read", Summary: "secret plan\n" + strings.Repeat("z", 1000)}},
			} {
				req.OnEvent(e)
			}
			return nil
		}
		c.ok(h, "one")
		c.set(func() { c.fail = nil })
		c.switchTo(h, WithProvider("claude"))
		c.ok(h, "two")
		p := c.lastPrompt()
		if !include {
			if strings.Contains(p, "secret plan") || strings.Contains(p, "Tool") {
				t.Errorf("tools were not allowed:\n%s", p)
			}
			continue
		}
		_, after, _ := strings.Cut(p, "Tools:\n")
		lines := strings.Split(after, "\n")
		if len(lines) < 3 || !strings.HasPrefix(lines[0], "> read plan.txt → secret plan zzz") || len(lines[0]) > 250 || lines[1] != "> shell make test → failed: it broke" || lines[2] != "Assistant:" {
			t.Errorf("prompt:\n%s", p)
		}
	}
}

// The other provider is shown what was said before and after a tool as separate paragraphs.
func TestTransferSeparatesTextAroundATool(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	c.fail = func(req run.Request) *run.Result {
		req.OnEvent(stream.Event{Kind: stream.KindAssistantText, Text: "I will look."})
		req.OnEvent(stream.Event{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: "read"}})
		return nil
	}
	c.ok(h, "one")
	c.switchTo(h, WithProvider("claude"))
	c.ok(h, "two")
	if p := c.lastPrompt(); !strings.Contains(p, "> I will look.\n> \n> ") {
		t.Errorf("prompt:\n%s", p)
	}
}

func TestDestinationFails(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		silent bool
		fail   *run.Result
		want   routing.Kind
	}{
		"rejected as too long": {true, &run.Result{ErrorKind: run.ErrorKindExit, SafeError: "exit"}, routing.KindCLIFailed},
		"no session named":     {true, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, nil)
			c.summarizer("s")
			h := c.open()
			c.ok(h, "one")
			old := c.route(h).Binding
			c.switchTo(h, WithProvider("claude"))
			c.set(func() { c.silent, c.fail = tt.silent, func(run.Request) *run.Result { return tt.fail } })
			turn := c.send(h, "two")
			kind(t, TurnError(turn), tt.want)
			if turn.Route == nil || turn.Route.Provider != "claude" {
				t.Errorf("the turn hides where it ran: %+v", turn.Route)
			}
			if r := c.route(h); r.Binding != old || r.Switch != nil || r.Pending != nil || !slices.Equal(c.dirs(h), []string{old.Dir}) {
				t.Errorf("route = %+v", r)
			}
			c.set(func() { c.silent, c.fail = false, nil })
			c.ok(h, "three")
			if req := c.lastJob(); req.ResumeSessionID != old.SessionID || req.Prompt != "three" {
				t.Errorf("request = %+v", req)
			}
		})
	}
}

// CLIs name their session before the model has seen the input. A destination that then says that it
// failed has not taken the conversation over, unless it already did something.
func TestDestinationFailsAfterNamingItsSession(t *testing.T) {
	t.Parallel()
	text := stream.Event{Kind: stream.KindAssistantText, Text: "Prompt is too long"}
	tool := stream.Event{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: "write"}}
	for name, tt := range map[string]struct {
		events []stream.Event
		fail   run.Result
		want   routing.Kind
		stays  bool // with the source
	}{
		"rejected as too long":      {nil, run.Result{ErrorKind: run.ErrorKindExit}, routing.KindCLIFailed, true},
		"rejected in an answer":     {[]stream.Event{text}, run.Result{ErrorKind: run.ErrorKindTurnFailed}, routing.KindCLIFailed, true},
		"no quota":                  {nil, run.Result{QuotaExceeded: true, ErrorKind: run.ErrorKindQuota}, routing.KindQuotaExhausted, true},
		"signed out":                {nil, run.Result{AuthInvalid: true, ErrorKind: run.ErrorKindAuth}, routing.KindAuthFailed, true},
		"failed after using a tool": {[]stream.Event{tool}, run.Result{ErrorKind: run.ErrorKindTurnFailed}, routing.KindCLIFailed, false},
		"stalled":                   {nil, run.Result{IdleTimeoutHit: true, ErrorKind: run.ErrorKindIdleTimeout}, routing.KindTimeout, false},
		"the stream broke off":      {nil, run.Result{ErrorKind: run.ErrorKindIncompleteStream}, routing.KindCLIFailed, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, nil)
			c.summarizer("s")
			h := c.open(WithTier(model.Medium))
			c.ok(h, "one")
			old := c.route(h)
			c.switchTo(h, WithProvider("claude"), WithTier(model.High))
			c.set(func() {
				c.fail = func(req run.Request) *run.Result {
					// A cleanup in the middle of the turn must leave the way back open.
					if _, err := c.client.ConversationService().CleanSessions(context.Background()); err != nil {
						t.Error(err)
					}
					if !slices.Contains(c.dirs(h), old.Binding.Dir) {
						t.Error("the old session was deleted during the turn")
					}
					for _, e := range tt.events {
						req.OnEvent(e)
					}
					return &tt.fail
				}
			})
			kind(t, TurnError(c.send(h, "two")), tt.want)
			r := c.route(h)
			if (r.Binding == old.Binding) != tt.stays || (r.Selection.Tier == model.Medium) != tt.stays || r.Switch != nil || r.Pending != nil || r.Leaving != "" ||
				!slices.Equal(c.dirs(h), []string{r.Binding.Dir}) {
				t.Fatalf("route = %+v, %v", r, c.dirs(h))
			}
			c.set(func() { c.fail = nil })
			if !tt.stays {
				return
			}
			c.ok(h, "three")
			if req := c.lastJob(); req.ResumeSessionID != old.Binding.SessionID || req.Prompt != "three" || len(c.runner.jobs) != 3 {
				t.Errorf("request = %+v", req)
			}
		})
	}
}

// failingStore refuses to save a confirmed session once.
type failingStore struct {
	conversation.RoutingStore
	refuse func(conversation.RouteState) bool
}

func (s failingStore) SaveRoute(ctx context.Context, id, turn string, r conversation.RouteState) (conversation.RouteState, error) {
	if s.refuse(r) {
		return conversation.RouteState{}, errors.New("disk full")
	}
	return s.RoutingStore.SaveRoute(ctx, id, turn, r)
}

func TestConfirmationIsNotSaved(t *testing.T) {
	t.Parallel()
	var refuse bool
	c := newChat(t, func(cfg *Config, c *chat) {
		cfg.Conversations.Store = failingStore{c.store, func(r conversation.RouteState) bool { return refuse && r.Binding.Provider == "claude" }}
	})
	c.summarizer("s")
	h := c.open()
	c.ok(h, "one")
	old := c.route(h).Binding
	c.switchTo(h, WithProvider("claude"))
	refuse = true
	kind(t, TurnError(c.send(h, "two")), routing.KindInternal)
	if r := c.route(h); r.Binding != old || r.Pending != nil {
		t.Errorf("route = %+v", r)
	}
	c.ok(h, "three")
}

// wholeCLI declares a format that the login of account x has.
type wholeCLI struct{ describingCLI }

func (wholeCLI) SecretFormats() []*regexp.Regexp {
	return []*regexp.Regexp{regexp.MustCompile(`\b[xyc]\b`)}
}

func TestAutomaticSwitch(t *testing.T) {
	t.Parallel()
	yes := true
	on := func(cfg *Config, c *chat) {
		cfg.Settings.AutoSwitch = &yes
	}
	quota := func(c *chat) { c.tire("x") }
	auth := func(c *chat) { c.outcome("x", account.Outcome{AuthInvalidConfirmed: true}) }
	// Its secrets have a declared format; without one, only the conversation's own turn may find out.
	declared := func(cfg *Config, c *chat) { on(cfg, c); c.fixture.runner.adapter = wholeCLI{} }
	for _, tt := range []struct {
		name   string
		change func(*Config, *chat)
		open   []Option
		stop   func(*chat)
		want   routing.Kind
	}{
		{"quota", on, nil, quota, ""},
		{"auth", declared, nil, auth, ""},
		{"auth, undeclared", on, nil, auth, routing.KindTransferRefused},
		{"off", nil, nil, quota, routing.KindQuotaExhausted},
		{"only quota allowed, auth", func(cfg *Config, c *chat) {
			on(cfg, c)
			cfg.Conversations.Routing.Transfer.Automatic = []routing.Kind{routing.KindQuotaExhausted}
		}, nil, auth, routing.KindLoginUnavailable},
		{"pinned", on, []Option{WithProvider("codex")}, quota, routing.KindQuotaExhausted},
		{"pinned with permission", on, []Option{WithProvider("codex"), WithProviderFallback(true)}, quota, ""},
		{"pinned model", on, []Option{WithModel("brook")}, quota, routing.KindQuotaExhausted},
		{"model on both", on, []Option{WithModel("atlas")}, quota, ""},
		{"not granted", func(cfg *Config, c *chat) { on(cfg, c); c.granted["claude"] = false }, nil, quota, routing.KindQuotaExhausted},
		{"another login is left", on, nil, func(c *chat) { c.second(); quota(c) }, routing.KindQuotaExhausted},
		{"every login is out", on, nil, func(c *chat) { c.second(); quota(c); c.tire("y") }, ""},
		{"the destination is out too", on, nil, func(c *chat) { quota(c); c.tire("c") }, routing.KindQuotaExhausted},
		{"disabled is no reason", on, nil, func(c *chat) {
			a, _, _ := c.accounts().Get(c.Context(), "x")
			a.Disabled = true
			_, _ = c.accounts().Put(c.Context(), a, nil, account.PutUpdate)
		}, routing.KindLoginUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, tt.change)
			h := c.open(tt.open...)
			c.ok(h, "one")
			tt.stop(c)
			turn, _, err := h.Send(t.Context(), "two", "m2")
			if tt.want == routing.KindTransferRefused {
				turn, _ = h.Wait(t.Context(), turn.ID)
				err = TurnError(turn)
			}
			kind(t, err, tt.want)
			if tt.want != "" {
				if len(c.runner.jobs) != 1 {
					t.Error("something was sent")
				}
				return
			}
			turn, err = h.Wait(t.Context(), turn.ID)
			if err != nil || TurnError(turn) != nil || turn.Route.Provider != "claude" || !strings.Contains(c.lastPrompt(), "> one\n") {
				t.Errorf("%+v, %v", turn, err)
			}
		})
	}
	// The host's prohibition wins over the setting and over what the conversation was created with.
	for name, opts := range map[string][]Option{"auto": nil, "pinned with permission": {WithProvider("codex"), WithProviderFallback(true)}} {
		t.Run("forbidden by the host, "+name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, on)
			h := c.open(opts...)
			c.ok(h, "one")
			c.forbidProviders()
			c.tire("x")
			_, _, err := h.Send(t.Context(), "two", "m2")
			kind(t, err, routing.KindQuotaExhausted)
			if len(c.runner.jobs) != 1 {
				t.Error("something was sent")
			}
		})
	}
	t.Run("forbidden after planning", func(t *testing.T) {
		t.Parallel()
		var armed atomic.Bool
		c := newChat(t, func(cfg *Config, c *chat) {
			on(cfg, c)
			work := cfg.Workspace
			cfg.Workspace = func(ctx context.Context, s account.Subject, task, id string) (Task, error) {
				if armed.Load() {
					c.forbidProviders()
				}
				return work(ctx, s, task, id)
			}
		})
		h := c.open()
		c.ok(h, "one")
		c.tire("x")
		armed.Store(true)
		kind(t, TurnError(c.send(h, "two")), routing.KindForbidden)
		if r := c.route(h); len(c.runner.jobs) != 1 || r.Binding.Provider != "codex" || r.Pending != nil {
			t.Errorf("%d jobs, route %+v", len(c.runner.jobs), r)
		}
	})
	for name, opts := range map[string][]Option{
		"the message names the provider":  {WithProvider("codex")},
		"the message names it, strictly":  {WithProvider("codex"), WithProviderFallback(false)},
		"the message forbids another one": {WithProviderFallback(false)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, on)
			h := c.open()
			c.ok(h, "one")
			c.tire("x")
			_, _, err := h.Send(t.Context(), "two", "m2", opts...)
			kind(t, err, routing.KindQuotaExhausted)
			if len(c.runner.jobs) != 1 {
				t.Error("something was sent")
			}
			// It bound that message only.
			if turn := c.ok(h, "three", WithProvider("codex"), WithProviderFallback(true)); turn.Route.Provider != "claude" {
				t.Errorf("route = %+v", turn.Route)
			}
		})
	}
	t.Run("not in the same turn", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, on)
		h := c.open()
		c.fail = func(run.Request) *run.Result {
			return &run.Result{QuotaExceeded: true, QuotaCooldown: time.Hour, ErrorKind: run.ErrorKindQuota, SafeError: "limit"}
		}
		turn := c.send(h, "one")
		kind(t, TurnError(turn), routing.KindQuotaExhausted)
		if turn.RetryAfter <= 0 || len(c.runner.jobs) != 1 {
			t.Errorf("turn = %+v, %d jobs", turn, len(c.runner.jobs))
		}
	})
}

func TestChoices(t *testing.T) {
	t.Parallel()
	c := newChat(t, func(cfg *Config, _ *chat) { cfg.AllowUnverifiedJobs = true })
	c.perms.Providers[0].RawEfforts = map[string][]string{"brook": {"ultra"}}
	c.perms.ForbidTierFallback = true
	list, err := c.client.ChoiceList(t.Context(), routing.OpAsk)
	if err != nil {
		t.Fatal(err)
	}
	find := func(list []Choice, name string) string {
		t.Helper()
		for _, x := range list {
			if x.Name == name {
				return x.Key
			}
		}
		t.Fatalf("no choice %q in %+v", name, list)
		return ""
	}
	var brook ModelChoice
	for _, m := range list.Providers[0].Models {
		if m.ID == "brook" {
			brook = m
		}
	}
	if len(list.Tiers) != 3 || len(list.Efforts) != 3 || len(list.Models) != 4 || len(list.Fallbacks) != 3 || strings.Contains(brook.Key, "brook") {
		t.Errorf("list = %+v", list)
	}
	atlas, high := find(list.Models, "atlas"), find(list.Efforts, "high")
	claude := list.Providers[1].Key
	ultra := find(brook.RawEfforts, "ultra")
	for _, tt := range []struct {
		name string
		keys []string
		want string
		kind routing.Kind
	}{
		{"all three", []string{claude, atlas, high}, "claude/atlas-v2@high", ""},
		{"a tier", []string{find(list.Tiers, "low")}, "codex/reed@", ""},
		{"raw with raw effort", []string{brook.Key, ultra}, "codex/brook@ultra", ""},
		{"raw effort alone", []string{ultra}, "", routing.KindInvalidRequest},
		{"raw effort of another model", []string{list.Providers[1].Models[0].Key, ultra}, "", routing.KindSelectionConflict},
		{"twice", []string{atlas, atlas}, "", routing.KindInvalidRequest},
		{"forged", []string{atlas[:len(atlas)-2] + "zz"}, "", routing.KindChoiceExpired},
		{"a name", []string{"claude"}, "", routing.KindChoiceExpired},
	} {
		res, err := c.ask(WithChoices(tt.keys...))
		kind(t, err, tt.kind)
		if got := fmt.Sprintf("%s/%s@%s", res.Route.Provider, res.Route.RawModel, res.Route.RawEffort); err == nil && got != tt.want {
			t.Errorf("%s: %s", tt.name, got)
		}
	}
	expired := func(name string) {
		t.Helper()
		if _, err := c.ask(WithChoices(atlas)); routing.KindOf(err) != routing.KindChoiceExpired {
			t.Errorf("%s: %v", name, err)
		}
	}
	c.subject.UserID = "bob"
	expired("another caller")
	c.subject.UserID = "alice"
	c.now = c.now.Add(ChoiceTTL - time.Second)
	if _, err := c.ask(WithChoices(atlas)); err != nil {
		t.Errorf("just in time: %v", err)
	}
	c.now = c.now.Add(time.Second)
	expired("too old")
	list, _ = c.client.ChoiceList(t.Context(), routing.OpAsk)
	atlas = find(list.Models, "atlas")
	if _, err := c.client.UpdatePreferences(t.Context(), routing.Patch{Set: routing.Settings{Provider: ptr("claude")}}, 0); err != nil {
		t.Fatal(err)
	}
	expired("a changed preference")
	list, _ = c.client.ChoiceList(t.Context(), routing.OpAsk)
	atlas = find(list.Models, "atlas")
	c.runner.models["x"] = c.runner.models["x"][:2]
	c.refresh()
	expired("a changed model list")
}

func ptr[T any](v T) *T { return &v }

func TestWithProfile(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	for _, tt := range []struct {
		opts []Option
		want routing.Kind
	}{
		{[]Option{WithProfile("claude_code_notools")}, ""},
		{[]Option{WithProfile("claude_code_notools"), WithProvider("claude")}, ""},
		{[]Option{WithProfile("claude_code_notools"), WithProvider("codex")}, routing.KindSelectionConflict},
		{[]Option{WithProfile("claude_code")}, routing.KindUnsupportedCapability},
		{[]Option{WithProfile("antigravity")}, routing.KindNoEligibleRoute},
		{[]Option{WithProfile("made_up")}, routing.KindNoEligibleRoute},
	} {
		res, err := c.ask(tt.opts...)
		kind(t, err, tt.want)
		if err == nil && res.Route.Provider != "claude" {
			t.Errorf("route = %+v", res.Route)
		}
	}
	if res, err := c.client.RunTask(t.Context(), "nope", "do", nil); routing.KindOf(err) != routing.KindForbidden {
		t.Errorf("%+v, %v", res, err)
	}
}

// The grant is withdrawn while the summary is made, after the turn was planned.
func TestGrantWithdrawnDuringTheTransfer(t *testing.T) {
	t.Parallel()
	var armed atomic.Bool
	c := newChat(t, func(cfg *Config, c *chat) {
		tr := cfg.Conversations.Routing.Transfer
		tr.MaxBytes = 1000
		tr.Summarize = func(context.Context, conversation.SummaryRequest) (string, error) {
			if !armed.Load() {
				return "", errors.New("not yet")
			}
			c.set(func() { c.granted["claude"] = false })
			return "s", nil
		}
	})
	h := c.open()
	c.talkLong(h, 1, 4)
	h = c.restart(h)
	old := c.route(h).Binding
	c.switchTo(h, WithProvider("claude"))
	armed.Store(true)
	kind(t, TurnError(c.send(h, "two")), routing.KindForbidden)
	if r := c.route(h); len(c.runner.jobs) != 4 || r.Binding != old || r.Pending != nil || r.Switch != nil {
		t.Errorf("%d jobs, route %+v", len(c.runner.jobs), r)
	}
	c.ok(h, "three")
}

// The store fails just when a failed change should be cleared. The turn ends, so no recovery finds it, and
// the next message or switch has to get past what it left.
func TestAbandonedChangeDoesNotBlock(t *testing.T) {
	for _, next := range []string{"message", "switch"} {
		t.Run(next, func(t *testing.T) {
			t.Parallel()
			var launched, refuse atomic.Bool
			c := newChat(t, func(cfg *Config, c *chat) {
				cfg.Conversations.Store = failingStore{c.store, func(r conversation.RouteState) bool {
					if r.Pending != nil && r.Pending.State == conversation.PendingLaunched {
						launched.Store(true)
						return false
					}
					return launched.Load() && refuse.Load()
				}}
			})
			c.summarizer("s")
			h := c.open()
			c.ok(h, "one")
			old := c.route(h).Binding
			c.switchTo(h, WithProvider("claude"))
			refuse.Store(true)
			c.set(func() { c.silent = true })
			c.fail = func(run.Request) *run.Result { return &run.Result{ErrorKind: run.ErrorKindExit} }
			kind(t, TurnError(c.send(h, "two")), routing.KindCLIFailed)
			if r := c.route(h); r.Pending == nil {
				t.Fatalf("the test left nothing behind: %+v", r)
			}
			refuse.Store(false)
			c.set(func() { c.silent, c.fail = false, nil })
			want := "codex"
			if next == "switch" {
				want = "claude"
				c.switchTo(h, WithProvider("claude"))
			}
			if turn := c.ok(h, "three"); turn.Route.Provider != want {
				t.Errorf("route = %+v", turn.Route)
			}
			if r := c.route(h); r.Pending != nil || r.Switch != nil || want == "codex" && r.Binding.SessionID != old.SessionID {
				t.Errorf("route = %+v", r)
			}
		})
	}
}

// What a message names goes on top of a requested switch, within the conversation's locks.
func TestSwitchWithOverrides(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		opts []Option
		want string
	}{
		{"nothing", nil, "atlas-v2@low"},
		{"effort", []Option{WithEffort(model.EffortHigh)}, "atlas-v2@high"},
		{"model", []Option{WithModel("spring")}, "spring@low"},
		{"both", []Option{WithTier(model.Medium), WithEffort(model.EffortHigh)}, "spring@high"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newChat(t, nil)
			h := c.open()
			c.switchTo(h, WithProvider("claude"), WithTier(model.High), WithEffort(model.EffortLow))
			r := c.ok(h, "one", tt.opts...).Route
			if got := r.RawModel + "@" + string(r.Effort); got != tt.want {
				t.Errorf("ran %s, want %s", got, tt.want)
			}
		})
	}
	t.Run("locked", func(t *testing.T) {
		t.Parallel()
		c := newChat(t, nil)
		h, err := c.client.NewConversation(t.Context(), ConversationSettings{Task: "repo", LockModel: true, LockEffort: true})
		if err != nil {
			t.Fatal(err)
		}
		c.switchTo(h, WithProvider("claude"))
		for _, opt := range []Option{WithTier(model.High), WithEffort(model.EffortHigh)} {
			_, _, err := h.Send(t.Context(), "one", "m1", opt)
			kind(t, err, routing.KindSelectionConflict)
		}
		if turn := c.ok(h, "one"); turn.Route.Provider != "claude" {
			t.Errorf("route = %+v", turn.Route)
		}
	})
}

// No setting lets another provider serve a call that names a profile.
func TestProfileExcludesFallback(t *testing.T) {
	t.Parallel()
	c := newChat(t, func(cfg *Config, _ *chat) { cfg.Settings.ProviderFallback = ptr(true) })
	c.tire("c")
	res, err := c.ask(WithProfile("claude_code_notools"))
	kind(t, err, routing.KindQuotaExhausted)
	if len(c.runner.asked) != 0 {
		t.Errorf("ran on %+v", res.Route)
	}
	_, err = c.ask(WithProfile("claude_code_notools"), WithProviderFallback(true))
	kind(t, err, routing.KindSelectionConflict)
	if res, err = c.ask(WithProvider("claude")); err != nil || res.Route.Provider != "codex" {
		t.Errorf("without the profile: %+v, %v", res.Route, err)
	}
}

// A key is no longer good once the account may not use the model any more.
func TestChoiceKeysFollowAccountRestrictions(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	before, err := c.client.Catalog(t.Context(), routing.OpAsk)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := c.accounts().Get(t.Context(), "x")
	if err != nil {
		t.Fatal(err)
	}
	a.Models = []string{"brook", "reed"}
	if _, err := c.accounts().Put(t.Context(), a, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	after, err := c.client.Catalog(t.Context(), routing.OpAsk)
	if err != nil || after.Revision == before.Revision {
		t.Errorf("revision %q stayed, %v", after.Revision, err)
	}
}

// A conversation that chooses its routes has no profile, so the export does not name one.
func TestExportOfARoutedConversation(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	h := c.open()
	c.ok(h, "one")
	out, err := h.Export(c.Context(), conversation.FormatMarkdown, "")
	if err != nil {
		t.Fatal(err)
	}
	if md := string(out.Data); strings.Contains(md, "Profile") || !strings.HasPrefix(md, "# t\n\n## You\n\none\n") {
		t.Errorf("export = %q", md)
	}
}

// The login of the conversation is refused in its own turn. Without declared secret formats the history
// cannot be cleaned for another provider afterwards, so a switch is accepted and then refused.
func TestSwitchAfterTheLoginWasRefused(t *testing.T) {
	t.Parallel()
	c := newChat(t, nil)
	c.summarizer("s")
	h := c.open()
	c.ok(h, "one")
	old := c.route(h).Binding
	c.fail = func(run.Request) *run.Result {
		return &run.Result{AuthInvalid: true, AuthInvalidConfirmed: true, ErrorKind: run.ErrorKindAuth}
	}
	kind(t, TurnError(c.send(h, "two")), routing.KindAuthFailed)
	c.set(func() { c.fail = nil })
	c.switchTo(h, WithProvider("claude"))
	kind(t, TurnError(c.send(h, "three")), routing.KindTransferRefused)
	if r := c.route(h); r.Binding.Provider != old.Provider || r.Switch != nil || r.Pending != nil {
		t.Errorf("route = %+v", r)
	}
}
