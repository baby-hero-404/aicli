//go:build unix

package filestore_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/conversation/filestore"
	"github.com/baby-hero-404/aicli/conversation/storetest"
	"github.com/baby-hero-404/aicli/run/stream"
)

func open(t *testing.T, dir string) *filestore.Store {
	t.Helper()
	s, err := filestore.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) conversation.Store { return open(t, filepath.Join(t.TempDir(), "c")) })
}

func TestRoutingStore(t *testing.T) {
	storetest.RunRouting(t, func(t *testing.T) conversation.RoutingStore { return open(t, filepath.Join(t.TempDir(), "c")) })
}

func text(s string) []conversation.Event {
	return []conversation.Event{{Kind: stream.KindAssistantText, Text: s}}
}

// Two stores on one directory stand for two processes.
func TestTwoProcesses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	a, b := open(t, dir), open(t, dir)
	ctx := t.Context()
	if err := a.CreateRouted(ctx, conversation.Conversation{ID: "one", Owner: "u"}, conversation.RouteState{}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	won := make(chan string, 2)
	for id, s := range map[string]*filestore.Store{"ta": a, "tb": b} {
		wg.Go(func() {
			if _, err := s.ClaimRoutedTurn(ctx, conversation.Turn{ID: id, ConversationID: "one", ClientMessageID: id}, 1); err == nil {
				won <- id
			} else if !errors.Is(err, conversation.ErrTurnInProgress) {
				t.Error(err)
			}
			for range 20 {
				if _, err := s.AppendEvents(ctx, "one", text(id)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	close(won)
	if len(won) != 1 {
		t.Fatalf("%d claims", len(won))
	}
	turn := <-won
	if err := b.RequestCancel(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if got, err := a.CancelRequested(ctx, []string{turn, "unknown"}); err != nil || len(got) != 1 {
		t.Errorf("CancelRequested = %v %v", got, err)
	}
	for _, s := range []*filestore.Store{a, b, open(t, dir)} {
		if got, err := s.ListEvents(ctx, "one", 0, 0); err != nil || len(got) != 40 || got[39].Seq != 40 {
			t.Errorf("%d events, %v", len(got), err)
		}
		if got, err := s.ListEvents(ctx, "one", 10, 5); err != nil || len(got) != 5 || got[0].Seq != 11 {
			t.Errorf("%v, %v", got, err)
		}
	}
}

func TestDamage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	ctx := t.Context()
	s := open(t, dir)
	for _, id := range []string{"torn", "bad", "good"} {
		if err := s.CreateConversation(ctx, conversation.Conversation{ID: id, Owner: "u", Profile: "p"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AppendEvents(ctx, id, text("first")); err != nil {
			t.Fatal(err)
		}
	}
	// A crash in the middle of an append.
	f, err := os.OpenFile(filepath.Join(dir, "torn.events"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"Seq":2,"Text":"ha`)
	_ = f.Close()
	s = open(t, dir)
	if got, err := s.ListEvents(ctx, "torn", 0, 0); err != nil || len(got) != 1 {
		t.Errorf("%v %v", got, err)
	}
	if got, err := s.AppendEvents(ctx, "torn", text("second")); err != nil || got[0].Seq != 2 {
		t.Errorf("%v %v", got, err)
	}
	if got, err := open(t, dir).ListEvents(ctx, "torn", 0, 0); err != nil || len(got) != 2 || got[1].Text != "second" {
		t.Errorf("%v %v", got, err)
	}

	for name, content := range map[string]string{"cut": `{"Conversation":{"ID":"ba`, "renamed": `{"Conversation":{"ID":"other"}}`, "newer": `{"Conversation":{"ID":"bad"},"Later":1}`} {
		if err := os.WriteFile(filepath.Join(dir, "bad.conversation"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetConversation(ctx, "bad"); !errors.Is(err, filestore.ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
		if err := s.CreateConversation(ctx, conversation.Conversation{ID: "bad"}); !errors.Is(err, filestore.ErrCorrupt) {
			t.Errorf("%s: created over it: %v", name, err)
		}
	}
	if list, _, err := s.ListConversations(ctx, "u", "", 0); err != nil || len(list) != 2 {
		t.Errorf("%v %v", list, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "good.events"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, dir).ListEvents(ctx, "good", 0, 0); !errors.Is(err, filestore.ErrCorrupt) {
		t.Error(err)
	}
}

func TestIDsStayInside(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	s := open(t, dir)
	ctx := t.Context()
	for _, id := range []string{"", "../x", "a/b", ".", "a.lock"} {
		if err := s.CreateConversation(ctx, conversation.Conversation{ID: id}); !errors.Is(err, conversation.ErrInvalidArgument) {
			t.Errorf("create %q: %v", id, err)
		}
		if _, err := s.ListEvents(ctx, id, 0, 0); !errors.Is(err, conversation.ErrNotFound) {
			t.Errorf("events %q: %v", id, err)
		}
		if err := s.RenewLease(ctx, id, time.Now()); !errors.Is(err, conversation.ErrNotFound) {
			t.Errorf("turn %q: %v", id, err)
		}
	}
	if got, _ := os.ReadDir(dir); len(got) != 1 {
		t.Errorf("files left: %v", got)
	}
}

func TestForeignDirectoryIsLeftAlone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	open(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "x.cred"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := filestore.New(dir); !errors.Is(err, filestore.ErrUnsupportedFormat) {
		t.Errorf("New: %v", err)
	}
}

// A page reads what it returns and one buffer at most, not the rest of the history.
func TestPageDoesNotReadTheRest(t *testing.T) {
	s, ctx := open(t, filepath.Join(t.TempDir(), "c")), t.Context()
	if err := s.CreateConversation(ctx, conversation.Conversation{ID: "c1", Owner: "alice"}); err != nil {
		t.Fatal(err)
	}
	events := make([]conversation.Event, 200)
	for i := range events {
		events[i] = conversation.Event{TurnID: "t", Text: strings.Repeat("x", 4096)}
	}
	if _, err := s.AppendEvents(ctx, "c1", events); err != nil {
		t.Fatal(err)
	}
	list := func(after int64) {
		if got, err := s.ListEvents(ctx, "c1", after, 1); err != nil || len(got) != 1 || got[0].Seq != after+1 {
			t.Fatalf("page after %d: %d events, %v", after, len(got), err)
		}
	}
	list(0)
	list(1)
	least := uint64(1 << 62)
	for range 5 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		list(0)
		runtime.ReadMemStats(&after)
		least = min(least, after.TotalAlloc-before.TotalAlloc)
	}
	if least > 256<<10 {
		t.Errorf("a page of one event takes %d bytes, the history is %d", least, 200*4096)
	}
}
