package agystream

import (
	"testing"

	"github.com/baby-hero-404/aicli/run/stream"
)

// agy reports cached prompt tokens apart from input_tokens and total_tokens (recorded on 1.6.1).
func TestDecode_TokensIncludeTheCache(t *testing.T) {
	var d Decoder
	evs, err := d.Decode([]byte(`{"event":"result","result":{"conversation_id":"c","status":"SUCCESS","response":"ok","num_turns":1,"usage":{"input_tokens":13647,"output_tokens":115,"thinking_tokens":61,"cache_read_tokens":9092,"total_tokens":13762}}}`))
	if err != nil || len(evs) == 0 {
		t.Fatalf("events = %v, %v", evs, err)
	}
	meta := evs[len(evs)-1].Meta
	if meta["input_tokens"] != "22739" || meta["output_tokens"] != "115" || meta["total_tokens"] != "22854" {
		t.Errorf("meta = %v, want 22739 in, 115 out, 22854 total", meta)
	}
}

// The usage of a resumed turn includes the turns before it (recorded on 1.6.1 and 1.6.3): here the first
// one took 11,421 tokens.
func TestDecode_UsageIsTheSessionsTotal(t *testing.T) {
	evs := decodeFixture(t, "agy-1.6.3-resume.jsonl")
	meta := evs[len(evs)-1].Meta
	if meta["total_tokens"] != "23060" || meta[stream.MetaUsageScope] != stream.UsageCumulative {
		t.Errorf("meta = %v, want 23060 tokens for the whole session", meta)
	}
}
