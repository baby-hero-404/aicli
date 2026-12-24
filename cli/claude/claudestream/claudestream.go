// Package claudestream decodes the NDJSON that `claude -p --output-format stream-json --verbose`
// prints into stream events.
//
// The fixtures in testdata include recorded runs from the real binary alongside a few synthetic
// ones written from the public message shapes; record again before relying on a new release. Each
// line is one of:
//
//	{"type":"system","subtype":"init","session_id":…,"model":…}
//	{"type":"assistant","message":{"content":[{"type":"text",…}|{"type":"tool_use",…}]}}
//	{"type":"user","message":{"content":[{"type":"tool_result",…}]}}
//	{"type":"result","subtype":…,"is_error":…,"session_id":…,"usage":{…},"permission_denials":[…]}
//
// A result with is_error true, or a subtype other than "success", is a failed turn. Tool calls
// the CLI refused are listed in the result's permission_denials and surface as tool.result
// events with Tool.Denied set, ahead of the turn event.
package claudestream

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Decoder implements stream.Decoder for claude. The zero value is ready to use.
type Decoder struct {
	// Summary extracts text from a single JSON result. In stream mode the
	// assistant events have already delivered it.
	Summary bool
	failure string
	// MaxSummary caps Tool.Summary in bytes; zero means stream.DefaultMaxSummary.
	MaxSummary int
	// names maps a tool_use ID to its tool name so a tool_result can be labelled.
	names map[string]string
	// answer holds the IDs of StructuredOutput calls, which are skipped (see structuredOutputTool).
	answer map[string]bool
	// text is set once an assistant text event was delivered.
	text bool
}

// structuredOutputTool is the name of the pseudo-tool claude calls to return a --json-schema
// answer (recorded live on claude 2.1.353). It is the answer channel, not something the agent
// runs, so it produces no tool event: a no-tools run must not count it as a tool call.
const structuredOutputTool = "StructuredOutput"

var _ stream.Decoder = (*Decoder)(nil)

type line struct {
	StructuredOutput  json.RawMessage `json:"structured_output"`
	Type              string          `json:"type"`
	Subtype           string          `json:"subtype"`
	SessionID         string          `json:"session_id"`
	Model             string          `json:"model"`
	Message           json.RawMessage `json:"message"`
	IsError           bool            `json:"is_error"`
	Result            string          `json:"result"`
	Usage             *usage          `json:"usage"`
	PermissionDenials []denial        `json:"permission_denials"`
	StartupFailure    string          `json:"startup_failure_reason"`
	RateLimitInfo     json.RawMessage `json:"rate_limit_info"`
}

type rateLimitInfo struct {
	Status         string                     `json:"status"`
	RateLimitType  string                     `json:"rateLimitType"`
	Utilization    *float64                   `json:"utilization"`
	ResetsAt       int64                      `json:"resetsAt"`
	UnifiedWindows map[string]rateLimitWindow `json:"unifiedWindows"`
}

type rateLimitWindow struct {
	Status      string   `json:"status"`
	Utilization *float64 `json:"utilization"`
	ResetsAt    int64    `json:"resetsAt"`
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
	// Claude leaves the cached part of the prompt out of input_tokens.
	CacheCreation int64 `json:"cache_creation_input_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
}

// Decode implements stream.Decoder.
func (d *Decoder) Decode(raw []byte) ([]stream.Event, error) {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("claude: decode line: %w", err)
	}
	switch l.Type {
	// A system line may carry its message as a plain string (permission_denied, claude 2.1.348).
	// Nothing is read from it: the refusal is reported again in the result's permission_denials.
	case "system":
		if l.Subtype == "init" {
			return []stream.Event{{Kind: stream.KindTurnStarted, SessionID: l.SessionID, Model: l.Model}}, nil
		}
	case "assistant", "user":
		return d.blocks(l)
	case "result":
		return d.result(l), nil
	case "rate_limit_event":
		// The state is advisory, so an unknown form of it is left out: an error here would fail the run.
		var info *rateLimitInfo
		if err := json.Unmarshal(l.RateLimitInfo, &info); err != nil || info == nil {
			return nil, nil
		}
		return []stream.Event{{Kind: stream.KindRateLimit, SessionID: l.SessionID, RateLimit: convertRateLimit(info)}}, nil
	}
	return nil, nil
}

func convertRateLimit(in *rateLimitInfo) *stream.RateLimit {
	out := &stream.RateLimit{
		Status:      in.Status,
		Type:        in.RateLimitType,
		Utilization: in.Utilization,
		ResetsAt:    in.ResetsAt,
	}
	if len(in.UnifiedWindows) > 0 {
		out.Windows = make(map[string]stream.RateLimitWindow, len(in.UnifiedWindows))
		for k, w := range in.UnifiedWindows {
			out.Windows[k] = stream.RateLimitWindow{
				Status:      w.Status,
				Utilization: w.Utilization,
				ResetsAt:    w.ResetsAt,
			}
		}
	}
	return out
}

func (d *Decoder) blocks(l line) ([]stream.Event, error) {
	if len(l.Message) == 0 {
		return nil, nil
	}
	var m message
	if err := json.Unmarshal(l.Message, &m); err != nil {
		return nil, fmt.Errorf("claude: decode %s message: %w", l.Type, err)
	}
	var blocks []block
	if json.Unmarshal(m.Content, &blocks) != nil {
		return nil, nil // a plain string content is the user's own message
	}
	var out []stream.Event
	for _, b := range blocks {
		switch {
		case b.Type == "text" && l.Type == "assistant" && b.Text != "":
			d.text = true
			out = append(out, stream.Event{Kind: stream.KindAssistantText, Text: b.Text})
		case b.Type == "tool_use" && b.Name == structuredOutputTool:
			if d.answer == nil {
				d.answer = map[string]bool{}
			}
			d.answer[b.ID] = true
		case b.Type == "tool_result" && d.answer[b.ToolUseID]:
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
	return out, nil
}

// FailureDetail returns the vendor diagnostic for classification only.
func (d *Decoder) FailureDetail() string { return d.failure }

func (d *Decoder) result(l line) []stream.Event {
	var out []stream.Event
	for _, p := range l.PermissionDenials {
		out = append(out, stream.Event{Kind: stream.KindToolResult, Recap: true, Tool: &stream.Tool{
			Name: p.ToolName, Summary: stream.Truncate(string(compactJSON(p.ToolInput)), d.MaxSummary), IsError: true, Denied: true,
		}})
	}
	ev := stream.Event{Kind: stream.KindTurnCompleted, SessionID: l.SessionID, Meta: map[string]string{}}
	if l.IsError || (l.Subtype != "" && l.Subtype != "success") {
		d.failure = l.Subtype + "\n" + l.Result
		ev.Kind = stream.KindTurnFailed
		ev.Meta["status"] = l.Subtype
		if ev.Meta["status"] == "" {
			ev.Meta["status"] = "error"
		}
		if l.StartupFailure == "resume_target_not_found" {
			ev.SessionID = "" // claude repeats the ID it was asked for; there is no such session
		}
	} else if structured := len(l.StructuredOutput) > 0 && string(l.StructuredOutput) != "null"; d.Summary || (structured && (len(d.answer) > 0 || !d.text)) {
		// Summary mode has only this line. In stream mode the assistant events already carried
		// the text, except for a --json-schema answer, which arrives only in structured_output
		// (after a StructuredOutput call, possibly after preamble text).
		text := l.Result
		if structured {
			text = string(compactJSON(l.StructuredOutput))
		}
		if text != "" {
			out = append(out, stream.Event{Kind: stream.KindAssistantText, Text: text, Final: structured})
		}
	}
	if l.Usage != nil {
		input := l.Usage.InputTokens + l.Usage.CacheCreation + l.Usage.CacheRead
		ev.Meta["input_tokens"] = strconv.FormatInt(input, 10)
		ev.Meta["output_tokens"] = strconv.FormatInt(l.Usage.OutputTokens, 10)
		ev.Meta["total_tokens"] = strconv.FormatInt(input+l.Usage.OutputTokens, 10)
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
