package codexstream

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
	if got, want := kinds(evs), "turn.started,tool.use,tool.result,assistant.text,turn.completed"; got != want {
		t.Fatalf("kinds = %s, want %s", got, want)
	}
	if evs[0].SessionID != "0199-aaaa-bbbb" {
		t.Errorf("session = %q", evs[0].SessionID)
	}
	if evs[1].Tool.Name != "shell" || evs[1].Tool.Summary != "ls" || evs[2].Tool.IsError || evs[2].Tool.Denied {
		t.Errorf("tool events = %+v %+v", evs[1].Tool, evs[2].Tool)
	}
	if !strings.Contains(evs[3].Text, "429 rows") {
		t.Errorf("text = %q", evs[3].Text)
	}
	if m := evs[4].Meta; m["input_tokens"] != "120" || m["output_tokens"] != "30" || m["total_tokens"] != "150" {
		t.Errorf("meta = %v", m)
	}
	// Recorded on codex 0.177.3: the numbers of a resumed turn include the turns before it.
	if m := evs[4].Meta; m[stream.MetaUsageScope] != stream.UsageCumulative {
		t.Errorf("the count is not marked as that of the session: %v", m)
	}
}

func TestDecode_Failures(t *testing.T) {
	evs := decodeFile(t, "synthetic-failed.jsonl")
	if got := kinds(evs); got != "turn.started,turn.failed" {
		t.Errorf("kinds = %s", got)
	}
	evs = decodeFile(t, "synthetic-toolfail.jsonl")
	if got, want := kinds(evs), "turn.started,tool.use,tool.result,tool.use,tool.result,turn.completed"; got != want {
		t.Fatalf("kinds = %s, want %s", got, want)
	}
	if !evs[2].Tool.IsError || evs[2].Tool.Denied || evs[2].Tool.Summary == "" {
		t.Errorf("failed command = %+v", evs[2].Tool)
	}
	if evs[3].Tool.Name != "docs.search" || evs[4].Tool.IsError {
		t.Errorf("mcp call = %+v %+v", evs[3].Tool, evs[4].Tool)
	}
}

func TestDecode_InvalidAndEmpty(t *testing.T) {
	d := &Decoder{}
	for _, in := range []string{`{"type":"turn.compl`, `not json`, `[1]`} {
		if _, err := d.Decode([]byte(in)); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
	for _, in := range []string{`{}`, `{"type":"item.completed"}`, `{"type":"item.completed","item":{"type":"reasoning"}}`} {
		if evs, err := d.Decode([]byte(in)); err != nil || len(evs) != 0 {
			t.Errorf("%q: %v, %v", in, evs, err)
		}
	}
}

func TestDecode_SummaryIsCapped(t *testing.T) {
	d := &Decoder{MaxSummary: 8}
	evs, _ := d.Decode([]byte(`{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"0123456789abcdef","exit_code":0}}`))
	if len(evs) != 1 || len(evs[0].Tool.Summary) > 8+len("…") {
		t.Errorf("events = %+v", evs)
	}
}
