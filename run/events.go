package run

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/run/stream"
)

const (
	// textHoldMax bounds how much assistant text is held back waiting for a line break.
	textHoldMax = 16 << 10
	// textHoldTail is what stays unsent when the hold limit forces a flush mid-line, so a
	// secret straddling the cut is still seen whole by the next redaction.
	textHoldTail = 1 << 10
)

func errNoStreaming(ref string) error {
	return fmt.Errorf("%w: profile %q cannot stream events", ErrInvalidRequest, ref)
}

// eventSink turns the CLI's stdout lines into redacted stream events for Request.OnEvent.
//
// Assistant text arrives in small deltas that can cut a secret in two, so text is held until a
// line break and every complete line is redacted as a whole before it is sent. Everything
// else is redacted per event. The CLI's own session ID is kept for Result and removed from the
// forwarded events.
type eventSink struct {
	decoder   stream.Decoder
	redactor  *valueRedactor
	onEvent   func(stream.Event)
	text      strings.Builder
	skipped   int
	sessionID string
	onSession func(string)
	model     string // as the CLI named it
	// completed is true once the CLI itself reported a successful turn. The transcript then
	// holds the assistant's own words, which must not be mistaken for a failure message.
	completed bool
	// failed is true once the CLI itself reported a failed turn.
	failed bool
	// final is the assistant text since the last tool event: the closing message of the turn.
	final strings.Builder
	// denied counts tool calls the CLI refused.
	denied int
	// otherTool is true once the CLI used a tool that is not in onlyTools.
	otherTool bool
	onlyTools []string
	failure   string
	rateLimit *stream.RateLimit

	// expected is the session the run was asked to resume ("" for a new one). If the CLI
	// reports a different one, mismatch is set, onMismatch is called once, and every later
	// line is dropped: agy silently starts a fresh conversation for an unknown ID, and its
	// output must not be shown as the continuation of the old one.
	expected   string
	mismatch   bool
	onMismatch func()
}

// Only vendor error events can supplement stderr. Never scan assistant or tool
// output for auth failures that could quarantine an account.
func (s *eventSink) failureDetail() string {
	if d, ok := s.decoder.(interface{ FailureDetail() string }); ok {
		return d.FailureDetail()
	}
	return s.failure
}

// line decodes one complete stdout line.
func (s *eventSink) line(b []byte) {
	if s.mismatch {
		return
	}
	evs, err := s.decoder.Decode(b)
	if err != nil {
		s.skipped++
		return
	}
	for _, ev := range evs {
		s.push(ev)
	}
}

func (s *eventSink) push(ev stream.Event) {
	if s.mismatch {
		return
	}
	if ev.SessionID != "" && s.expected != "" && ev.SessionID != s.expected {
		s.mismatch = true
		s.sessionID = ev.SessionID
		s.text.Reset()
		if s.onMismatch != nil {
			s.onMismatch()
		}
		return
	}
	if ev.SessionID != "" && (s.sessionID == "" || ev.Kind == stream.KindTurnCompleted || ev.Kind == stream.KindTurnFailed) {
		changed := s.sessionID != ev.SessionID
		s.sessionID = ev.SessionID
		if changed && s.onSession != nil {
			s.onSession(ev.SessionID)
		}
	}
	if ev.Model != "" {
		s.model = ev.Model
	}
	ev.SessionID, ev.Model = "", ""
	switch ev.Kind {
	case stream.KindRateLimit:
		s.keepRateLimit(ev.RateLimit)
		return
	case stream.KindTurnCompleted:
		s.completed = true
	case stream.KindTurnFailed:
		s.failed = true
		s.failure = ev.Meta["status"]
	case stream.KindToolUse, stream.KindToolResult:
		if ev.Tool == nil || !slices.Contains(s.onlyTools, ev.Tool.Name) {
			s.otherTool = true
		}
		if !ev.Recap {
			s.final.Reset()
		}
		if ev.Tool != nil && ev.Tool.Denied {
			s.denied++
		}
	}
	if ev.Kind == stream.KindAssistantText {
		if ev.Final {
			s.final.Reset()
		}
		s.final.WriteString(ev.Text)
		if s.onEvent == nil {
			return
		}
		s.text.WriteString(ev.Text)
		s.sendCompleteLines()
		return
	}
	if s.onEvent == nil {
		return
	}
	s.flushText()
	if ev.Tool != nil {
		t := *ev.Tool
		t.Name = s.redactor.redact(t.Name)
		t.Summary = s.redactor.redact(t.Summary)
		ev.Tool = &t
	}
	for k, v := range ev.Meta {
		ev.Meta[k] = s.redactor.redact(v)
	}
	s.onEvent(ev)
}

// keepRateLimit makes rl the state to report. An event may name only some windows, or none: the ones
// reported before it in the turn still stand.
func (s *eventSink) keepRateLimit(rl *stream.RateLimit) {
	if rl == nil {
		return
	}
	next := *rl
	if s.rateLimit != nil && len(s.rateLimit.Windows) > 0 {
		next.Windows = maps.Clone(s.rateLimit.Windows)
		maps.Copy(next.Windows, rl.Windows)
	}
	s.rateLimit = &next
}

// sendCompleteLines sends every complete line held so far and keeps the unfinished tail.
func (s *eventSink) sendCompleteLines() {
	held := s.text.String()
	if i := strings.LastIndexByte(held, '\n'); i >= 0 {
		s.sendText(held[:i+1])
		s.reset(held[i+1:])
		held = s.text.String()
	}
	tail := textHoldTail
	if s.redactor != nil && len(s.redactor.secrets) > 0 {
		tail = max(tail, len(s.redactor.secrets[0]))
	}
	if len(held) > max(textHoldMax, 2*tail) {
		// Redact a credential spanning the cut before forwarding either part.
		held = s.redactor.redact(held)
		cut := max(0, len(held)-tail)
		for cut > 0 && held[cut]&0xC0 == 0x80 {
			cut--
		}
		s.sendText(held[:cut])
		s.reset(held[cut:])
	}
}

// flushText sends whatever text is still held, including an unfinished last line.
func (s *eventSink) flushText() {
	if s.text.Len() == 0 {
		return
	}
	s.sendText(s.text.String())
	s.text.Reset()
}

func (s *eventSink) sendText(chunk string) {
	if chunk == "" {
		return
	}
	// Redact line by line: the patterns are meant for single lines.
	lines := strings.SplitAfter(chunk, "\n")
	for i, l := range lines {
		lines[i] = s.redactor.redact(l)
	}
	s.onEvent(stream.Event{Kind: stream.KindAssistantText, Text: strings.Join(lines, "")})
}

func (s *eventSink) reset(rest string) {
	s.text.Reset()
	s.text.WriteString(rest)
}
