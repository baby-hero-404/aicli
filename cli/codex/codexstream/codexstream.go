// Package codexstream decodes the JSONL that `codex exec --json` prints into stream events.
//
// The format is not versioned by Codex, so testdata holds recordings of the versions aicli was run
// with, beside a few synthetic ones; record a new Codex release before relying on it. Each line is one of:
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
	"slices"
	"strconv"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Decoder implements stream.Decoder for codex. The zero value is ready to use.
type Decoder struct {
	// MaxSummary caps Tool.Summary in bytes; zero means stream.DefaultMaxSummary.
	MaxSummary int
	failure    string
	// open has the "tool_call" items that started and were neither reported nor found to enclose
	// another item; enclosing has the IDs of those that were.
	open      []item
	enclosing map[string]bool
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
		return d.endTurn(ev), nil
	case "turn.failed":
		if len(l.Error) > 0 && string(l.Error) != "null" {
			d.failure = string(l.Error)
		} else if l.Message != "" {
			d.failure = l.Message
		}
		return d.endTurn(stream.Event{Kind: stream.KindTurnFailed, Meta: map[string]string{"status": "failed"}}), nil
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
			d.encloses()
			return []stream.Event{{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: name, Summary: stream.Truncate(summary, d.MaxSummary)}}}
		}
		t := &stream.Tool{Name: name, Summary: stream.Truncate(it.AggregatedOutput, d.MaxSummary)}
		t.IsError = it.Status == "failed" || it.Status == "declined" || (it.ExitCode != nil && *it.ExitCode != 0) || it.Error != nil
		if t.IsError && t.Summary == "" && it.Error != nil {
			t.Summary = stream.Truncate(it.Error.Message, d.MaxSummary)
		}
		return []stream.Event{{Kind: stream.KindToolResult, Tool: t}}
	case "tool_call":
		return d.toolCall(done, it)
	}
	return nil
}

// toolCall reads an item that says nothing but the tool's name: neither what was asked, nor whether the
// call was refused. Many are only reported once over. A call that runs a command encloses the command's
// own item, which says more, so a call is reported when it ends, or with the turn, unless it enclosed one.
func (d *Decoder) toolCall(done bool, it *item) []stream.Event {
	if !done {
		d.open = append(d.open, *it)
		return nil
	}
	if d.enclosing[it.ID] {
		delete(d.enclosing, it.ID)
		return nil
	}
	d.open = slices.DeleteFunc(d.open, func(o item) bool { return o.ID == it.ID })
	result := stream.Event{Kind: stream.KindToolResult, Tool: &stream.Tool{Name: callName(it)}}
	return []stream.Event{callUse(it), result}
}

// encloses notes that an item with a type of its own started: the oldest open call stands for it.
func (d *Decoder) encloses() {
	if len(d.open) == 0 {
		return
	}
	if d.enclosing == nil {
		d.enclosing = map[string]bool{}
	}
	d.enclosing[d.open[0].ID] = true
	d.open = d.open[1:]
}

// endTurn puts the calls that never ended before the turn's last event.
func (d *Decoder) endTurn(last stream.Event) []stream.Event {
	var evs []stream.Event
	for i := range d.open {
		evs = append(evs, callUse(&d.open[i]))
	}
	d.open, d.enclosing = nil, nil
	return append(evs, last)
}

func callUse(it *item) stream.Event {
	return stream.Event{Kind: stream.KindToolUse, Tool: &stream.Tool{Name: callName(it)}}
}

func callName(it *item) string {
	if it.Tool == "" {
		return it.Type
	}
	return it.Tool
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
