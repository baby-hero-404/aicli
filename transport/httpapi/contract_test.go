package httpapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/transport/internal/contracttest"
	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

// The files are what the TypeScript client is tested with (web/src/contract.test.ts).
func TestAnswersMatchTheExamples(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	route := conversation.TurnRoute{
		Provider: "codex", Model: "vendor/big", RawModel: "big-2", Tier: "high", Effort: model.EffortHigh, RawEffort: "xhigh", ReportedModel: "big-2-0101",
	}
	conv := conversation.Conversation{ID: "conv-1", Title: "Fix the tests", Task: "task-7", Resumable: true, ActiveTurnID: "turn-2", CreatedAt: at, UpdatedAt: at.Add(time.Minute)}
	info := aicli.ConversationInfo{Conversation: conv, Route: conversation.RouteView{Now: route, SwitchTo: "claude", AnotherLogin: true, CanSwitchLogin: true, Locks: []routing.Field{routing.FieldModel, routing.FieldEffort}}}
	attempts := []aicli.Attempt{
		{Provider: "claude", RawModel: "large-5", Reason: routing.KindQuotaExhausted, Started: at, Elapsed: 1200 * time.Millisecond},
		{Provider: "codex", RawModel: "big-2", Started: at.Add(2 * time.Second), Elapsed: 3 * time.Second},
	}
	set := routing.Settings{
		Provider: new("codex"), Model: new("vendor/big"), Tier: new(model.Tier("high")), Effort: new(model.EffortHigh),
		ProviderOrder: []string{"codex", "claude"}, AutoTiers: []model.Tier{"high"},
		Distribution:     &routing.Distribution{Mode: routing.Weighted, Weights: map[string]int{"codex": 2, "claude": 1}},
		ModelPriority:    map[string]int{"codex/big-2": 1},
		ModelEffort:      map[string]model.Effort{"codex/big-2": model.EffortHigh},
		TierEffort:       map[model.Tier]model.Effort{"high": model.EffortMedium},
		ProviderFallback: new(true), ModelFallback: new(false), EffortFallback: new(true), TierFallback: new(false), AutoSwitch: new(true),
	}
	origin := map[routing.Field]routing.Source{}
	for _, f := range routing.Fields() {
		origin[f] = routing.SourcePersonal
	}
	status := map[routing.Kind]int{}
	for _, k := range routing.Kinds() {
		status[k] = StatusOf(k)
	}
	choice := func(name string) aicli.Choice { return aicli.Choice{Key: "key-" + name, Name: name} }

	contracttest.JSON(t, map[string]any{
		"choices.json": aicli.ChoiceList{
			Revision: "rev-1", ExpiresAt: at.Add(15 * time.Minute),
			Tiers: []aicli.Choice{choice("high")}, Efforts: []aicli.Choice{choice("high")}, Models: []aicli.Choice{choice("vendor/big")},
			Providers: []aicli.ProviderChoice{
				{Choice: choice("codex"), Stale: true, Static: true, LiveAt: at, Models: []aicli.ModelChoice{{
					Choice: choice("Big 2"), ID: "vendor/big", RawID: "big-2", Tier: "high", Hidden: true, OnlyNamed: true,
					Efforts: []model.Effort{model.EffortHigh}, RawEfforts: []aicli.Choice{choice("xhigh")},
				}}},
				{Choice: choice("claude"), Unavailable: routing.KindCatalogUnavailable, Models: []aicli.ModelChoice{}},
			},
			Fallbacks: []aicli.FallbackChoice{{Choice: choice("provider"), DenyKey: "deny-provider"}},
		},
		"result.json": toResult(aicli.Result{
			Text:      "Done.",
			Requested: routing.Selection{RawProvider: "codex", Model: "vendor/big", RawModel: "big-2", Tier: "high", Effort: model.EffortHigh, RawEffort: "xhigh"},
			Route: aicli.Route{
				Provider: "codex", Model: "vendor/big", RawModel: "big-2", Tier: "high", Effort: model.EffortHigh, RawEffort: "xhigh", ReportedModel: "big-2-0101",
				Relaxed: routing.Relaxed{Provider: true, Model: true, Effort: true, Tier: true},
			},
			Attempts: attempts, Dispatches: 2, Elapsed: 4 * time.Second, SchemaDelivered: true,
			Usage: &aicli.Usage{Tokens: 1234, CostUSD: 0.05}, Dropped: []routing.Field{routing.FieldTier},
		}),
		"error.json": errorDTO{
			httpx.ErrorBody{Error: httpx.ErrorDetail{Code: string(routing.KindQuotaExhausted), Message: "the quota is used up", RequestID: "req-1"}},
			toAttempts(attempts[:1]),
		},
		"settings.json": toSettings(aicli.Settings{
			Effective: routing.Effective{Settings: set, Origin: origin}, Own: set, Revision: 7, Editable: routing.Fields(),
		}),
		"conversations.json": routedPage{Items: []routedDTO{toInfo(info)}, NextCursor: "next-1"},
		"turn.json": toSent(conversation.Turn{
			ID: "turn-1", Status: conversation.TurnFailed, StartedAt: at, FinishedAt: at.Add(time.Minute),
			Failure: conversation.FailureCode(routing.KindTimeout), Reason: "it took too long", Route: &route,
		}),
		"names.json": map[string]any{
			"errorStatus": status, "operations": routing.Operations(), "modes": []routing.Mode{routing.Fixed, routing.RoundRobin, routing.Weighted},
		},
	})
}

func TestTheStreamMatchesTheExample(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	list := []conversation.Event{
		{TurnID: "turn-1", Kind: stream.KindUserMessage, Text: "Run the tests", Meta: map[string]string{"request_id": "req-1"}},
		{TurnID: "turn-1", Kind: stream.KindTurnStarted},
		{TurnID: "turn-1", Kind: stream.KindAssistantText, Text: "I will run them.\nOne moment — đợi chút."},
		{TurnID: "turn-1", Kind: stream.KindToolUse, Tool: &stream.Tool{Name: "Bash", Summary: "go test ./..."}},
		{TurnID: "turn-1", Kind: stream.KindToolResult, Tool: &stream.Tool{Name: "Bash", Summary: "exit 1", IsError: true, Denied: true}},
		{TurnID: "turn-1", Kind: stream.KindTurnCompleted, Meta: map[string]string{
			"provider": "codex", "model": "vendor/big", "raw_model": "big-2", "tier": "high", "effort": "xhigh", "reported_model": "big-2-0101",
			"history": conversation.HistoryPartial, "input_tokens": "100", "output_tokens": "20", "total_tokens": "120",
		}},
		{TurnID: "turn-2", Kind: stream.KindUserMessage, Text: "Again"},
		{TurnID: "turn-2", Kind: stream.KindTurnFailed, Meta: map[string]string{
			"failure": string(routing.KindQuotaExhausted), "reason": "the quota is used up", "retry_after_seconds": "90",
		}},
		{TurnID: "turn-3", Kind: stream.KindUserMessage, Text: "Stop"},
		{TurnID: "turn-3", Kind: stream.KindTurnCancelled},
	}
	ch := make(chan conversation.Event, len(list))
	var sent []eventDTO
	for i, e := range list {
		e.Seq, e.Time = int64(i+1), at.Add(time.Duration(i)*time.Second)
		ch <- e
		sent = append(sent, toEvent(e))
	}
	close(ch)
	if unset := contracttest.Unset(sent); len(unset) > 0 {
		t.Errorf("the example leaves out %v", unset)
	}
	w, a, last := httptest.NewRecorder(), &api{cfg: Config{Heartbeat: time.Hour}, log: slog.New(slog.DiscardHandler)}, int64(0)
	cause := a.copyEvents(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), http.NewResponseController(w), ch, &last)
	if cause != streamEnded || last != int64(len(list)) {
		t.Fatalf("the stream ended with %q after event %d", cause, last)
	}
	contracttest.Bytes(t, "events.sse", w.Body.Bytes())
}
