package storetest

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
)

// RoutingFactory returns a new, empty store for one test.
type RoutingFactory func(t *testing.T) conversation.RoutingStore

func routed(id string) conversation.Conversation {
	c := conv(id, "alice", 0)
	c.Profile, c.Task = "", "repo"
	return c
}

func route() conversation.RouteState {
	yes := true
	one := account.Login{AccountID: "a", Generation: "g1"}
	return conversation.RouteState{
		Selection: routing.Selection{Provider: "p", Tier: model.High, ProviderFallback: &yes},
		Locks:     []routing.Field{routing.FieldEffort},
		Binding: conversation.Binding{
			Revision: 3, Provider: "p", Model: "m", RawModel: "m-1", Tier: model.High, Effort: model.EffortLow,
			Login: one, SessionID: "native", Dir: "d", Answered: true,
		},
		Switch:   &conversation.Switch{Selection: routing.Selection{Provider: "q"}, Login: true, AccountID: "b"},
		Pending:  &conversation.Pending{State: conversation.PendingLaunched, Login: one, Dir: "e"},
		Leaving:  "c",
		Sessions: []string{"older", "native"},
		Logins:   []conversation.LoginUse{{Login: one, Provider: "p", Revision: 7, Covered: true}},
		Refused:  []account.Login{{AccountID: "b", Generation: "g2"}},
	}
}

// RunRouting executes the suite of the routing extension.
func RunRouting(t *testing.T, newStore RoutingFactory) {
	t.Helper()
	for _, tt := range []struct {
		name string
		fn   func(t *testing.T, s conversation.RoutingStore)
	}{
		{"RouteIsKeptWhole", testRouteKept},
		{"RouteNeedsItsRevisionAndTurn", testRouteGuard},
		{"RouteHasOneWinner", testRouteRace},
		{"ClaimChecksTheRoute", testClaimRouted},
		{"TurnKeepsItsRoute", testTurnRoute},
		{"Checkpoint", testCheckpoint},
	} {
		t.Run(tt.name, func(t *testing.T) { tt.fn(t, newStore(t)) })
	}
}

func testRouteKept(t *testing.T, s conversation.RoutingStore) {
	ctx := context.Background()
	want := route()
	must(t, s.CreateRouted(ctx, routed("c1"), want))
	c, err := s.GetConversation(ctx, "c1")
	must(t, err)
	if !c.Routed() || c.Task != "repo" {
		t.Errorf("conversation = %+v", c)
	}
	got, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	want.Revision = got.Revision
	if !reflect.DeepEqual(got, want) {
		t.Errorf("route = %+v\nwant    %+v", got, want)
	}
	got.Sessions[0], *got.Selection.ProviderFallback, got.Pending.Dir = "x", false, "x"
	again, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	if !reflect.DeepEqual(again, want) {
		t.Error("a caller changed the stored route")
	}
	want.Switch, want.Pending, want.Sessions = nil, nil, nil
	saved, err := s.SaveRoute(ctx, "c1", "", want)
	must(t, err)
	if saved.Revision == want.Revision || saved.Switch != nil || saved.Pending != nil || len(saved.Sessions) != 0 {
		t.Errorf("saved = %+v", saved)
	}
	must(t, s.CreateConversation(ctx, conv("plain", "alice", 1)))
	for _, id := range []string{"plain", "nope"} {
		if _, err := s.LoadRoute(ctx, id); !errors.Is(err, conversation.ErrNotFound) {
			t.Errorf("LoadRoute(%s): %v", id, err)
		}
	}
	if _, err := s.SaveRoute(ctx, "nope", "", want); !errors.Is(err, conversation.ErrNotFound) {
		t.Errorf("SaveRoute: %v", err)
	}
	if err := s.CreateRouted(ctx, routed("c1"), want); err == nil {
		t.Error("an ID was used twice")
	}
}

func testRouteGuard(t *testing.T, s conversation.RoutingStore) {
	ctx := context.Background()
	must(t, s.CreateRouted(ctx, routed("c1"), route()))
	r, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	if _, err := s.SaveRoute(ctx, "c1", "t1", r); !errors.Is(err, conversation.ErrTurnNotRunning) {
		t.Errorf("a turn that does not exist: %v", err)
	}
	_, err = s.ClaimRoutedTurn(ctx, turn("t1", "c1", "m1"), r.Revision)
	must(t, err)
	if _, err := s.SaveRoute(ctx, "c1", "", r); !errors.Is(err, conversation.ErrTurnInProgress) {
		t.Errorf("beside a turn: %v", err)
	}
	next, err := s.SaveRoute(ctx, "c1", "t1", r)
	must(t, err)
	if _, err := s.SaveRoute(ctx, "c1", "t1", r); !errors.Is(err, conversation.ErrRouteChanged) {
		t.Errorf("an old revision: %v", err)
	}
	must(t, s.FinishTurn(ctx, withStatus(turn("t1", "c1", "m1"), conversation.TurnCompleted), "", true))
	if _, err := s.SaveRoute(ctx, "c1", "t1", next); !errors.Is(err, conversation.ErrTurnNotRunning) {
		t.Errorf("a finished turn: %v", err)
	}
	if got, _ := s.LoadRoute(ctx, "c1"); got.Revision != next.Revision {
		t.Error("a refused save changed the route")
	}
}

func testRouteRace(t *testing.T, s conversation.RoutingStore) {
	ctx := context.Background()
	must(t, s.CreateRouted(ctx, routed("c1"), route()))
	r, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, errs[i] = s.SaveRoute(ctx, "c1", "", r) })
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else if !errors.Is(err, conversation.ErrRouteChanged) {
			t.Errorf("err = %v", err)
		}
	}
	if won != 1 {
		t.Errorf("%d saves won", won)
	}
}

func testClaimRouted(t *testing.T, s conversation.RoutingStore) {
	ctx := context.Background()
	must(t, s.CreateRouted(ctx, routed("c1"), route()))
	r, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	if _, err := s.ClaimRoutedTurn(ctx, turn("t1", "c1", "m1"), r.Revision+1); !errors.Is(err, conversation.ErrRouteChanged) {
		t.Errorf("another revision: %v", err)
	}
	if _, err := s.FindTurn(ctx, "c1", "m1"); !errors.Is(err, conversation.ErrNotFound) {
		t.Errorf("a refused claim left a turn: %v", err)
	}
	_, err = s.ClaimRoutedTurn(ctx, turn("t1", "c1", "m1"), r.Revision)
	must(t, err)
	if got, err := s.ClaimRoutedTurn(ctx, turn("t2", "c1", "m1"), r.Revision+1); !errors.Is(err, conversation.ErrDuplicate) || got.ID != "t1" {
		t.Errorf("a repeated message: %+v, %v", got, err)
	}
	if _, err := s.ClaimRoutedTurn(ctx, turn("t2", "c1", "m2"), r.Revision+1); !errors.Is(err, conversation.ErrTurnInProgress) {
		t.Errorf("a second message: %v", err)
	}
	if got, err := s.FindTurn(ctx, "c1", "m1"); err != nil || got.ID != "t1" {
		t.Errorf("FindTurn = %+v, %v", got, err)
	}
	if _, err := s.ClaimRoutedTurn(ctx, turn("t3", "nope", "m1"), 1); !errors.Is(err, conversation.ErrNotFound) {
		t.Errorf("an unknown conversation: %v", err)
	}
}

func testTurnRoute(t *testing.T, s conversation.RoutingStore) {
	ctx := context.Background()
	must(t, s.CreateRouted(ctx, routed("c1"), route()))
	r, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	_, err = s.ClaimRoutedTurn(ctx, turn("t1", "c1", "m1"), r.Revision)
	must(t, err)
	done := withStatus(turn("t1", "c1", "m1"), conversation.TurnFailed)
	done.Failure, done.Reason = conversation.FailureCode(routing.KindBusy), "why"
	done.Route = &conversation.TurnRoute{Provider: "p", Model: "m", RawModel: "m-1", Tier: model.High, Effort: model.EffortLow, RawEffort: "low", ReportedModel: "m-1"}
	want := *done.Route
	must(t, s.FinishTurn(ctx, done, "", true))
	got, err := s.GetTurn(ctx, "t1")
	must(t, err)
	if got.Route == nil || *got.Route != want || got.Reason != "why" || got.Failure != done.Failure {
		t.Errorf("turn = %+v", got)
	}
}

func testCheckpoint(t *testing.T, s conversation.RoutingStore) {
	ctx := context.Background()
	must(t, s.CreateRouted(ctx, routed("c1"), route()))
	if c, err := s.LoadCheckpoint(ctx, "c1"); err != nil || c != (conversation.Checkpoint{}) {
		t.Errorf("no checkpoint = %+v, %v", c, err)
	}
	before, err := s.LoadRoute(ctx, "c1")
	must(t, err)
	good := conversation.Checkpoint{Text: "so far", CoveredSeq: 9, Binding: 3, Tools: true}
	_, err = s.ClaimRoutedTurn(ctx, turn("t1", "c1", "m1"), before.Revision)
	must(t, err)
	must(t, s.SaveCheckpoint(ctx, "c1", good)) // an active turn does not matter
	for _, bad := range []conversation.Checkpoint{
		{Text: "older", CoveredSeq: 9, Binding: 3, Tools: true}, {Text: "another binding", CoveredSeq: 20, Binding: 2},
	} {
		if err := s.SaveCheckpoint(ctx, "c1", bad); !errors.Is(err, conversation.ErrRouteChanged) {
			t.Errorf("%s: %v", bad.Text, err)
		}
	}
	if c, err := s.LoadCheckpoint(ctx, "c1"); err != nil || c != good {
		t.Errorf("checkpoint = %+v, %v", c, err)
	}
	must(t, s.SaveCheckpoint(ctx, "c1", conversation.Checkpoint{Text: "narrower", CoveredSeq: 5, Binding: 3}))
	if after, _ := s.LoadRoute(ctx, "c1"); after.Revision != before.Revision {
		t.Error("a checkpoint changed the route's revision")
	}
	if _, err := s.LoadCheckpoint(ctx, "nope"); !errors.Is(err, conversation.ErrNotFound) {
		t.Errorf("an unknown conversation: %v", err)
	}
	if err := s.SaveCheckpoint(ctx, "nope", good); !errors.Is(err, conversation.ErrNotFound) {
		t.Errorf("an unknown conversation: %v", err)
	}
}
