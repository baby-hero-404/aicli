package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// A line that the decoder cannot read hints at a new format, a line over the limit does not.
func TestRun_SaysWhyLinesWereSkipped(t *testing.T) {
	good := streamFixture(t, "codex", "synthetic-success.jsonl")
	garbage := "not json\n"
	long := `{"type":"` + strings.Repeat("x", stream.DefaultMaxLine) + `"}` + "\n"
	for name, tt := range map[string]struct {
		stdout                string
		undecodable, overlong int
	}{
		"none":        {good, 0, 0},
		"undecodable": {garbage + good + garbage, 2, 0},
		"both":        {garbage + long + good, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			res := runStreamed(t, codexReq(t), tt.stdout, 0)
			if res.UndecodableLines != tt.undecodable || res.OverlongLines != tt.overlong || res.SkippedLines != tt.undecodable+tt.overlong {
				t.Errorf("undecodable %d, overlong %d, skipped %d", res.UndecodableLines, res.OverlongLines, res.SkippedLines)
			}
			if res.Success != (res.SkippedLines == 0) {
				t.Errorf("success = %v with %d skipped lines", res.Success, res.SkippedLines)
			}
		})
	}
}

func TestRun_SaysThatTheLogIsIncomplete(t *testing.T) {
	const full = "/dev/full"
	if _, err := os.Stat(full); err != nil {
		t.Skip("no " + full)
	}
	failed := errors.New("daemon trouble")
	for name, tt := range map[string]struct {
		path   string
		output string
		err    error
		want   bool
	}{
		"a full disk":                       {full, "one\ntwo\n", nil, true},
		"a full disk at the last line":      {full, "no newline", nil, true},
		"a full disk and a run that failed": {full, "one\n", failed, true},
		"nothing to write":                  {full, "", nil, false},
		"a good disk":                       {filepath.Join(t.TempDir(), "run.log"), "one\n", nil, false},
		"a good disk and a run that failed": {filepath.Join(t.TempDir(), "run.log"), "one\n", failed, false},
	} {
		t.Run(name, func(t *testing.T) {
			var own strings.Builder
			req := baseReq(t)
			req.LogFilePath, req.LogWriter = tt.path, &own
			rt := &sandboxmock.Runtime{
				Results: []*sandbox.CommandResult{{Stdout: "ok"}}, Err: tt.err,
				OnRun: func(r sandbox.CommandRequest) { _, _ = r.LogWriter.Write([]byte(tt.output)) },
			}
			res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
			if !errors.Is(err, tt.err) || res == nil {
				t.Fatalf("res %+v, err %v", res, err)
			}
			if res.LogIncomplete != tt.want || res.Success != (tt.err == nil) || own.String() != tt.output {
				t.Errorf("incomplete %v, success %v, the caller's writer got %q", res.LogIncomplete, res.Success, own.String())
			}
		})
	}
}
