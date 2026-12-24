package codexstream

import (
	"bufio"
	"os"
	"testing"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Every line of a recorded run decodes, and only a turn that finished ends in a turn event.
func TestRecordedRuns(t *testing.T) {
	tests := []struct {
		file     string
		wantLast stream.Kind // empty: the stream was cut, so no turn event
	}{
		{"codex-0.177.3-success.jsonl", stream.KindTurnCompleted},
		{"codex-0.177.3-refused.jsonl", stream.KindTurnCompleted},
		{"codex-0.177.3-schema.jsonl", stream.KindTurnCompleted},
		{"codex-0.177.3-auth.jsonl", stream.KindTurnFailed},
		{"codex-0.177.3-cut.jsonl", ""},
		{"codex-0.180.0-schema.jsonl", stream.KindTurnCompleted},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			f, err := os.Open("testdata/" + tt.file)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var d Decoder
			var last stream.Kind
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
			for sc.Scan() {
				evs, err := d.Decode(sc.Bytes())
				if err != nil {
					t.Fatalf("Decode %.80s: %v", sc.Text(), err)
				}
				for _, e := range evs {
					if e.Kind == stream.KindTurnCompleted || e.Kind == stream.KindTurnFailed {
						last = e.Kind
					}
				}
			}
			if err := sc.Err(); err != nil {
				t.Fatal(err)
			}
			if last != tt.wantLast {
				t.Errorf("turn event = %q, want %q", last, tt.wantLast)
			}
		})
	}
}
