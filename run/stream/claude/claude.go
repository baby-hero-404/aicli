// Package claude decodes the NDJSON that `claude -p --output-format stream-json --verbose`
// prints into stream events.
//
// The fixtures in testdata are synthetic, written from the public message shapes, and must be
// replaced by recordings from the pinned binary (Phase 0 of the v0.4.0 spec) before a new
// release is trusted. Each line is one of:
//
//	{"type":"system","subtype":"init","session_id":…}
//	{"type":"assistant","message":{"content":[{"type":"text",…}|{"type":"tool_use",…}]}}
//	{"type":"user","message":{"content":[{"type":"tool_result",…}]}}
//	{"type":"result","subtype":…,"is_error":…,"session_id":…,"usage":{…},"permission_denials":[…]}
//
// A result with is_error true, or a subtype other than "success", is a failed turn. Tool calls
// the CLI refused are listed in the result's permission_denials and surface as tool.result
// events with Tool.Denied set, ahead of the turn event.
package claude

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Decoder implements stream.Decoder for claude. The zero value is ready to use.
type Decoder struct {
	// MaxSummary caps Tool.Summary in bytes; zero means stream.DefaultMaxSummary.
	MaxSummary int
	// names maps a tool_use ID to its tool name so a tool_result can be labelled.
	names map[string]string
}

var _ stream.Decoder = (*Decoder)(nil)

type line struct {
	Type              string   `json:"type"`
	Subtype           string   `json:"subtype"`
	SessionID         string   `json:"session_id"`
	Message           *message `json:"message"`
	IsError           bool     `json:"is_error"`
	Result            string   `json:"result"`
	Usage             *usage   `json:"usage"`
	PermissionDenials []denial `json:"permission_denials"`
}

type message struct {
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type denial struct {
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

type usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

// Decode implements stream.Decoder.
func (d *Decoder) Decode(raw []byte) ([]stream.Event, error) {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("claude: decode line: %w", err)
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" {
			return []stream.Event{{Kind: stream.KindTurnStarted, SessionID: l.SessionID}}, nil
		}
	case "assistant", "user":
		return d.blocks(l), nil
	case "result":
		return d.result(l), nil
	}
	return nil, nil
}

func (d *Decoder) blocks(l line) []stream.Event {
	if l.Message == nil {
		return nil
	}
	var blocks []block
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return nil // a plain string content is the user's own message
	}
	var out []stream.Event
	for _, b := range blocks {
		switch {
		case b.Type == "text" && l.Type == "assistant" && b.Text != "":
			out = append(out, stream.Event{Kind: stream.KindAssistantText, Text: b.Text})
		case b.Type == "tool_use":
			if d.names == nil {
				d.names = map[string]string{}
			}
			d.names[b.ID] = b.Name
			out = append(out, stream.Event{Kind: stream.KindToolUse, Tool: &stream.Tool{
				Name: b.Name, Summary: stream.Truncate(string(compactJSON(b.Input)), d.MaxSummary),
			}})
		case b.Type == "tool_result":
			out = append(out, stream.Event{Kind: stream.KindToolResult, Tool: &stream.Tool{
				Name: d.names[b.ToolUseID], Summary: stream.Truncate(contentText(b.Content), d.MaxSummary), IsError: b.IsError,
			}})
		}
	}
	return out
}

func (d *Decoder) result(l line) []stream.Event {
	var out []stream.Event
	for _, p := range l.PermissionDenials {
		out = append(out, stream.Event{Kind: stream.KindToolResult, Tool: &stream.Tool{
			Name: p.ToolName, Summary: stream.Truncate(string(compactJSON(p.ToolInput)), d.MaxSummary), IsError: true, Denied: true,
		}})
	}
	ev := stream.Event{Kind: stream.KindTurnCompleted, SessionID: l.SessionID, Meta: map[string]string{}}
	if l.IsError || (l.Subtype != "" && l.Subtype != "success") {
		ev.Kind = stream.KindTurnFailed
		ev.Meta["status"] = l.Subtype
		if ev.Meta["status"] == "" {
			ev.Meta["status"] = "error"
		}
	}
	if l.Usage != nil {
		ev.Meta["input_tokens"] = strconv.FormatInt(l.Usage.InputTokens, 10)
		ev.Meta["output_tokens"] = strconv.FormatInt(l.Usage.OutputTokens, 10)
		ev.Meta["total_tokens"] = strconv.FormatInt(l.Usage.InputTokens+l.Usage.OutputTokens, 10)
	}
	return append(out, ev)
}

// contentText returns a tool_result's text: a string, or the text blocks of a list.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []block
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out string
	for _, p := range parts {
		if p.Type == "text" {
			out += p.Text
		}
	}
	return out
}

func compactJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	return b
}
