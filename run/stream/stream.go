// Package stream defines the CLI-neutral event contract for live CLI output and the plumbing
// decoders share. A Decoder turns one line of a CLI's machine-readable output into zero or more
// Events; decoders for specific CLIs live beside their adapter (cli/agy/agystream). The package imports
// nothing from aicli so that both run and the decoders can depend on it.
package stream

// Kind is the type of an Event.
type Kind string

// Event kinds.
const (
	// KindUserMessage is a message the user sent (produced by the conversation layer, not by
	// decoders).
	KindUserMessage Kind = "user.message"
	// KindTurnStarted: the CLI started working on a turn.
	KindTurnStarted Kind = "turn.started"
	// KindAssistantText: a chunk of the assistant's reply; concatenating the chunks of a turn
	// gives the full reply.
	KindAssistantText Kind = "assistant.text"
	// KindToolUse: the CLI started a tool call.
	KindToolUse Kind = "tool.use"
	// KindToolResult: a tool call finished.
	KindToolResult Kind = "tool.result"
	// KindTurnCompleted: the CLI finished the turn successfully.
	KindTurnCompleted Kind = "turn.completed"
	// KindTurnFailed: the CLI reported a failed turn, or the turn failed for another reason.
	KindTurnFailed Kind = "turn.failed"
	// KindTurnCancelled: the turn was cancelled before it finished.
	KindTurnCancelled Kind = "turn.cancelled"
	// KindRateLimit: the CLI reported account rate-limit / quota status during the turn. It is
	// kept for the account layer and not forwarded to clients.
	KindRateLimit Kind = "rate_limit"
)

// DefaultMaxSummary is the default cap, in bytes, on Tool.Summary.
const DefaultMaxSummary = 4096

// MetaUsageScope is the Meta key that says what the token counts of a turn.completed cover. Without it
// they are those of the turn. With UsageCumulative they are the running total of the CLI's session, so
// those of a resumed turn include every turn before it.
const (
	MetaUsageScope  = "usage_scope"
	UsageCumulative = "cumulative"
)

// Tool describes a tool call in a tool.use or tool.result Event.
type Tool struct {
	Name string `json:"name"`
	// Summary is a short, truncated description: the call's parameters for tool.use, its
	// output for tool.result. It may contain anything the tool touched, so callers must redact
	// it before it leaves the server.
	Summary string `json:"summary,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
	// Denied is true on a tool.result when the CLI refused to run the call (a permission or
	// policy refusal) as opposed to the tool running and failing. Only decoders for CLIs that
	// report the difference set it; the rest leave it false, which does not mean "allowed".
	Denied bool `json:"denied,omitempty"`
}

// Event is one normalized unit of CLI output.
type Event struct {
	Kind Kind `json:"kind"`
	// Text is set for assistant.text and user.message.
	Text string `json:"text,omitempty"`
	// Tool is set for tool.use and tool.result.
	Tool *Tool `json:"tool,omitempty"`
	// Meta holds scalar metadata (for example token counts on turn.completed, or the failure
	// status on turn.failed). Values are plain strings.
	Meta map[string]string `json:"meta,omitempty"`
	// SessionID is the CLI's own conversation/session ID when the line carried one. It never
	// leaves the server.
	SessionID string `json:"-"`
	// Model is the model the CLI said it runs, when the line said so. Never serialized.
	Model string `json:"-"`
	// Final marks an assistant.text whose Text is the whole final answer: it replaces any reply
	// text before it (a structured answer that follows preamble text). Never serialized.
	Final bool `json:"-"`
	// Recap marks a tool.result that repeats, at the end of the turn, a call made earlier: the reply
	// text before it still is the closing message. Never serialized.
	Recap bool `json:"-"`
	// RateLimit holds account quota status reported on a KindRateLimit event. Never serialized.
	RateLimit *RateLimit `json:"-"`
}

// RateLimit is a provider's reported rate-limit state during a turn.
type RateLimit struct {
	// Status is the provider's status string (for example "allowed" or "allowed_warning").
	Status string `json:"status,omitempty"`
	// Type is the rate-limit category when reported.
	Type string `json:"type,omitempty"`
	// Utilization is the used fraction (0..1) when reported directly.
	Utilization *float64 `json:"utilization,omitempty"`
	// ResetsAt is the Unix timestamp (seconds) when the reported limit resets, or 0 if unknown.
	ResetsAt int64 `json:"resets_at,omitempty"`
	// Windows maps window names (for example "five_hour", "seven_day") to their state.
	Windows map[string]RateLimitWindow `json:"windows,omitempty"`
}

// RateLimitWindow is one rolling quota window reported inside RateLimit.
type RateLimitWindow struct {
	Status      string   `json:"status,omitempty"`
	Utilization *float64 `json:"utilization,omitempty"`
	ResetsAt    int64    `json:"resets_at,omitempty"`
}

// Decoder turns one complete line of CLI output into events.
//
// Lines the decoder does not understand (unknown event types, empty lines) yield no events and
// no error. A line that is not valid for the CLI's format at all returns an error, which the
// caller should count and skip rather than forward.
type Decoder interface {
	Decode(line []byte) ([]Event, error)
}

// Truncate returns s cut to at most max bytes without splitting a UTF-8 sequence, with "…"
// appended when it was cut. A max below 1 means DefaultMaxSummary.
func Truncate(s string, max int) string {
	if max < 1 {
		max = DefaultMaxSummary
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
