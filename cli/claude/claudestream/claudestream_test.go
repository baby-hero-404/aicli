package claudestream

import (
	"bufio"
	"os"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/run/stream"
)

func decodeFile(t *testing.T, name string) []stream.Event {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []stream.Event
	d := &Decoder{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		evs, err := d.Decode(sc.Bytes())
		if err != nil {
			t.Fatalf("%s: %v", sc.Text(), err)
		}
		out = append(out, evs...)
	}
	return out
}

func kinds(evs []stream.Event) string {
	var k []string
	for _, e := range evs {
		k = append(k, string(e.Kind))
	}
	return strings.Join(k, ",")
}

func TestDecode_Success(t *testing.T) {
	evs := decodeFile(t, "synthetic-success.jsonl")
	if got, want := kinds(evs), "turn.started,assistant.text,tool.use,tool.result,assistant.text,turn.completed"; got != want {
		t.Fatalf("kinds = %s, want %s", got, want)
	}
	if evs[0].SessionID != "sess-1" || evs[5].SessionID != "sess-1" {
		t.Errorf("session ids = %q %q", evs[0].SessionID, evs[5].SessionID)
	}
	if evs[2].Tool.Name != "Read" || evs[3].Tool.Name != "Read" || evs[3].Tool.Summary != "hello" || evs[3].Tool.IsError {
		t.Errorf("tool events = %+v %+v", evs[2].Tool, evs[3].Tool)
	}
	if evs[5].Meta["total_tokens"] != "15" {
		t.Errorf("meta = %v", evs[5].Meta)
	}
}

func TestDecode_DeniedToolCallIsNotAFailedRun(t *testing.T) {
	evs := decodeFile(t, "synthetic-denied.jsonl")
	if got, want := kinds(evs), "turn.started,tool.use,tool.result,tool.result,turn.completed"; got != want {
		t.Fatalf("kinds = %s, want %s", got, want)
	}
	if evs[2].Tool.Denied || !evs[2].Tool.IsError || evs[2].Tool.Summary != "Permission denied" {
		t.Errorf("the failed call itself = %+v", evs[2].Tool)
	}
	if !evs[3].Tool.Denied || evs[3].Tool.Name != "Bash" {
		t.Errorf("the refusal = %+v", evs[3].Tool)
	}
}

func TestDecode_ErrorResultIsAFailedTurn(t *testing.T) {
	evs := decodeFile(t, "synthetic-error.jsonl")
	last := evs[len(evs)-1]
	if last.Kind != stream.KindTurnFailed || last.Meta["status"] != "error_during_execution" || last.SessionID != "sess-3" {
		t.Errorf("last = %+v", last)
	}
	// is_error alone, with a success subtype, is still a failure.
	d := &Decoder{}
	got, _ := d.Decode([]byte(`{"type":"result","subtype":"success","is_error":true}`))
	if len(got) != 1 || got[0].Kind != stream.KindTurnFailed {
		t.Errorf("is_error result = %+v", got)
	}
}

func TestDecode_InvalidAndUnknown(t *testing.T) {
	d := &Decoder{}
	for _, in := range []string{`{"type":"result","subt`, `nope`} {
		if _, err := d.Decode([]byte(in)); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
	for _, in := range []string{`{}`, `{"type":"stream_event"}`, `{"type":"user","message":{"content":"plain text"}}`, `{"type":"assistant"}`} {
		if evs, err := d.Decode([]byte(in)); err != nil || len(evs) != 0 {
			t.Errorf("%q: %v, %v", in, evs, err)
		}
	}
}

// The --json-schema answer arrives as a StructuredOutput tool call (recorded on claude 2.1.353).
// It is the answer channel, so it must not look like a tool run, and the answer is the final text.
func TestDecode_StructuredOutputIsNotAToolCall(t *testing.T) {
	evs := decodeFile(t, "synthetic-structured.jsonl")
	for _, e := range evs {
		if e.Kind == stream.KindToolUse || e.Kind == stream.KindToolResult {
			t.Fatalf("event %+v: StructuredOutput must not produce a tool event (%s)", e, kinds(evs))
		}
	}
	if got := kinds(evs); !strings.Contains(got, string(stream.KindTurnCompleted)) {
		t.Errorf("kinds = %s, want a completed turn", got)
	}
	var text string
	for _, e := range evs {
		text += e.Text
	}
	if !strings.Contains(text, `"answer":"pong"`) {
		t.Errorf("answer text = %q, want the structured answer", text)
	}
}

// Preamble text before the StructuredOutput call must not hide the structured answer, and the
// answer replaces the preamble as the final text.
func TestDecode_StructuredOutputAfterPreambleText(t *testing.T) {
	evs := decodeFile(t, "synthetic-structured-preamble.jsonl")
	var final *stream.Event
	for i, e := range evs {
		if e.Kind == stream.KindToolUse || e.Kind == stream.KindToolResult {
			t.Fatalf("unexpected tool event %+v", e)
		}
		if e.Kind == stream.KindAssistantText && e.Final {
			final = &evs[i]
		}
	}
	if final == nil || final.Text != `{"answer":"pong"}` {
		t.Fatalf("no final structured answer in %s: %+v", kinds(evs), final)
	}
}

// Recorded on claude 2.1.348: a refusal is announced by a system line whose message is a string,
// which must not break decoding, and is counted from the result's permission_denials alone.
func TestDecode_RecordedDenial(t *testing.T) {
	var denied []string
	for _, e := range decodeFile(t, "claude-2.1.348-denied.jsonl") {
		if e.Kind == stream.KindToolResult && e.Tool.Denied {
			denied = append(denied, e.Tool.Name)
		}
	}
	if len(denied) != 1 || denied[0] != "Bash" {
		t.Errorf("denied tool results = %v, want one Bash", denied)
	}
}

// Only a system line may carry its message as a string. On a line that is read, it is a shape
// the decoder does not know and must count as skipped, not drop in silence.
func TestDecode_StringMessageOnAReadLine(t *testing.T) {
	for _, typ := range []string{"assistant", "user"} {
		var d Decoder
		if evs, err := d.Decode([]byte(`{"type":"` + typ + `","message":"text"}`)); err == nil {
			t.Errorf("%s: events = %v, nil; want an error", typ, evs)
		}
	}
}

// Recorded on claude 2.1.357, signed out: asked for a session it does not have, claude repeats the ID
// beside the error. That is no session, so the event must not name one.
func TestASessionThatIsGoneIsNotNamed(t *testing.T) {
	evs := decodeFile(t, "claude-2.1.357-nosession.jsonl")
	if len(evs) != 1 || evs[0].Kind != stream.KindTurnFailed || evs[0].SessionID != "" {
		t.Errorf("events = %+v", evs)
	}
}

func TestDecode_RateLimitEvent(t *testing.T) {
	var d Decoder
	evs, err := d.Decode([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"five_hour","resetsAt":1766570000,"utilization":0.82,"unifiedWindows":{"five_hour":{"status":"allowed_warning","utilization":0.82,"resetsAt":1766570000},"seven_day":{"status":"allowed","utilization":0.35,"resetsAt":1767000000}}},"session_id":"s1"}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(evs) != 1 || evs[0].Kind != stream.KindRateLimit || evs[0].SessionID != "s1" || evs[0].RateLimit == nil {
		t.Fatalf("events = %+v", evs)
	}
	rl := evs[0].RateLimit
	if rl.Status != "allowed_warning" || rl.Type != "five_hour" || rl.ResetsAt != 1766570000 || rl.Utilization == nil || *rl.Utilization != 0.82 {
		t.Fatalf("rateLimit = %+v", rl)
	}
	if w := rl.Windows["five_hour"]; w.Status != "allowed_warning" || w.Utilization == nil || *w.Utilization != 0.82 || w.ResetsAt != 1766570000 {
		t.Errorf("five_hour = %+v", w)
	}
	if w := rl.Windows["seven_day"]; w.Status != "allowed" || w.Utilization == nil || *w.Utilization != 0.35 || w.ResetsAt != 1767000000 {
		t.Errorf("seven_day = %+v", w)
	}
	// Minimal shape seen on claude 2.1.348.
	evs, err = d.Decode([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"},"session_id":"s1"}`))
	if err != nil || len(evs) != 1 || evs[0].RateLimit == nil || evs[0].RateLimit.Status != "allowed" {
		t.Fatalf("minimal rate_limit_event = %+v, err = %v", evs, err)
	}
}

// The state is advisory: one that does not have the known form must not make the line undecodable,
// because an undecodable line fails the run.
func TestDecode_UnknownRateLimitFormIsIgnored(t *testing.T) {
	for name, info := range map[string]string{
		"missing":             ``,
		"null":                `,"rate_limit_info":null`,
		"not an object":       `,"rate_limit_info":"allowed"`,
		"reset as a string":   `,"rate_limit_info":{"status":"allowed","resetsAt":"2026-12-24T10:00:00Z"}`,
		"reset as a fraction": `,"rate_limit_info":{"status":"allowed","resetsAt":1766570000.5}`,
		"windows as a list":   `,"rate_limit_info":{"status":"allowed","unifiedWindows":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var d Decoder
			evs, err := d.Decode([]byte(`{"type":"rate_limit_event","session_id":"s1"` + info + `}`))
			if err != nil || len(evs) != 0 {
				t.Errorf("events = %+v, err = %v, want neither", evs, err)
			}
		})
	}
}
