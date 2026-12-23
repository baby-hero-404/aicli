package claudestream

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
		{"claude-2.1.348-success.jsonl", stream.KindTurnCompleted},
		{"claude-2.1.348-denied.jsonl", stream.KindTurnCompleted},
		{"claude-2.1.348-schema.jsonl", stream.KindTurnCompleted},
		{"claude-2.1.348-auth.jsonl", stream.KindTurnFailed},
		{"claude-2.1.348-cut.jsonl", ""},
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
