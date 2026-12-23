// Package codexstream decodes the JSONL that `codex exec --json` prints into stream events.
//
// The format is not versioned by Codex. The fixtures in testdata are synthetic, written from
// the public event names, and must be replaced by recordings from the pinned binary (Phase 0
// of the v0.4.0 spec) before the decoder is relied on for a new Codex release. Each line is
// one of:
//
//	{"type":"thread.started","thread_id":…}
//	{"type":"turn.started"}
//	{"type":"item.started"|"item.completed","item":{"id":…,"type":…,…}}
//	{"type":"turn.completed","usage":{…}}
//	{"type":"turn.failed","error":{"message":…}}
//	{"type":"error","message":…}
//
// Lines with an unknown type or item type are ignored so a Codex upgrade that adds new kinds
// does not break decoding. Codex does not report a refused tool call differently from a failed
// one, so Tool.Denied is never set.
package codexstream

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Decoder implements stream.Decoder for codex. The zero value is ready to use.
type Decoder struct {
	// MaxSummary caps Tool.Summary in bytes; zero means stream.DefaultMaxSummary.
	MaxSummary int
	failure    string
}

var _ stream.Decoder = (*Decoder)(nil)

type line struct {
	Type     string          `json:"type"`
	ThreadID string          `json:"thread_id"`
	Item     *item           `json:"item"`
	Usage    *usage          `json:"usage"`
	Error    json.RawMessage `json:"error"`
	Message  string          `json:"message"`
}

type item struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Text             string `json:"text"`
	Command          string `json:"command"`
	AggregatedOutput string `json:"aggregated_output"`
	ExitCode         *int   `json:"exit_code"`
	Status           string `json:"status"`
	Server           string `json:"server"`
	Tool             string `json:"tool"`
	Query            string `json:"query"`
	Error            *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type usage struct {
	InputTokens       int64 `json:"input_tokens"`
	CachedInputTokens int64 `json:"cached_input_tokens"`
	OutputTokens      int64 `json:"output_tokens"`
}

// FailureDetail returns the vendor diagnostic for classification only.
func (d *Decoder) FailureDetail() string { return d.failure }

// Decode implements stream.Decoder.
func (d *Decoder) Decode(raw []byte) ([]stream.Event, error) {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("codex: decode line: %w", err)
	}
	switch l.Type {
	case "thread.started":
		return []stream.Event{{Kind: stream.KindTurnStarted, SessionID: l.ThreadID}}, nil
	case "item.started", "item.completed":
		if l.Item == nil {
			return nil, nil
		}
		return d.item(l.Type == "item.completed", l.Item), nil
	case "turn.completed":
		ev := stream.Event{Kind: stream.KindTurnCompleted, Meta: map[string]string{}}
		if l.Usage != nil {
			ev.Meta[stream.MetaUsageScope] = stream.UsageCumulative
			ev.Meta["input_tokens"] = strconv.FormatInt(l.Usage.InputTokens, 10)
			ev.Meta["output_tokens"] = strconv.FormatInt(l.Usage.OutputTokens, 10)
			ev.Meta["total_tokens"] = strconv.FormatInt(l.Usage.InputTokens+l.Usage.OutputTokens, 10)
		}
		return []stream.Event{ev}, nil
	case "turn.failed":
		if len(l.Error) > 0 && string(l.Error) != "null" {
			d.failure = string(l.Error)
		} else if l.Message != "" {
			d.failure = l.Message
		}
		return []stream.Event{{Kind: stream.KindTurnFailed, Meta: map[string]string{"status": "failed"}}}, nil
	case "error":
		d.failure = l.Message
		// A stream-level error precedes turn.failed; it is not a turn outcome on its own.
		return nil, nil
	}
	return nil, nil
}

func (d *Decoder) item(done bool, it *item) []stream.Event {
	switch it.Type {
	case "agent_message":
		if !done || it.Text == "" {
			return nil
		}
		return []stream.Event{{Kind: stream.KindAssistantText, Text: it.Text}}
	case "command_execution", "mcp_tool_call", "file_change", "web_search":
		name, summary := toolIdentity(it)
		if !done {
			return []stream.Event{{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: name, Summary: stream.Truncate(summary, d.MaxSummary)}}}
		}
		t := &stream.Tool{Name: name, Summary: stream.Truncate(it.AggregatedOutput, d.MaxSummary)}
		t.IsError = it.Status == "failed" || it.Status == "declined" || (it.ExitCode != nil && *it.ExitCode != 0) || it.Error != nil
		if t.IsError && t.Summary == "" && it.Error != nil {
			t.Summary = stream.Truncate(it.Error.Message, d.MaxSummary)
		}
		return []stream.Event{{Kind: stream.KindToolResult, Tool: t}}
	}
	return nil
}

func toolIdentity(it *item) (name, summary string) {
	switch it.Type {
	case "command_execution":
		return "shell", it.Command
	case "mcp_tool_call":
		return it.Server + "." + it.Tool, ""
	case "web_search":
		return "web_search", it.Query
	}
	return it.Type, ""
}
