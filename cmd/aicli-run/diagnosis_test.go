package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

const (
	codexStarted = `{"type":"thread.started","thread_id":"t1"}` + "\n"
	codexDone    = `{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":2}}` + "\n"
)

// A log that the disk has no room for costs the log: the run and its result stand.
func TestRun_ALogThatIsIncompleteIsReported(t *testing.T) {
	const full = "/dev/full"
	if _, err := os.Stat(full); err != nil {
		t.Skip("no " + full)
	}
	for _, name := range []string{"", traceName, stdoutName, stderrName, eventsName} {
		t.Run("full: "+name, func(t *testing.T) {
			e := newEnv(t)
			if err := os.MkdirAll(e.out, 0o700); err != nil {
				t.Fatal(err)
			}
			if name != "" {
				if err := os.Symlink(full, filepath.Join(e.out, name)); err != nil {
					t.Fatal(err)
				}
			}
			e.rt.OnRun = func(req sandbox.CommandRequest) {
				_, _ = req.StdoutLog.Write([]byte(codexStarted + codexDone))
				_, _ = req.StderrLog.Write([]byte("a warning\n"))
				_, _ = req.LogWriter.Write([]byte("combined\n"))
			}
			e.rt.Results = []*sandbox.CommandResult{{Stdout: codexStarted + codexDone}}
			code := e.run(context.Background(), "--", "exec", "--json", "-")
			r := e.result(t)
			if code != exitOK || !r.Success || r.LogIncomplete != (name != "") {
				t.Errorf("exit %d, success %v, log_incomplete %v", code, r.Success, r.LogIncomplete)
			}
			if told := strings.Contains(e.stderr.String(), "logs are incomplete"); told != (name != "") {
				t.Errorf("stderr: %s", e.stderr.String())
			}
			if !strings.Contains(e.read(t, resultName), `"log_incomplete"`) {
				t.Error("run.json lacks log_incomplete")
			}
		})
	}
}

func TestResultSaysWhyLinesWereSkipped(t *testing.T) {
	var out resultFile
	fillFromResult(&out, &run.Result{SkippedLines: 3, UndecodableLines: 2, OverlongLines: 1}, newScrubber(nil))
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"skipped_lines":3,"undecodable_lines":2,"overlong_lines":1`) {
		t.Errorf("run.json = %s", raw)
	}
}

// run_id names the run in run.json, on its container and in what the account pool reports.
func TestRun_OneIDForTheRun(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		e := newEnv(t)
		if code := e.run(context.Background(), "--", "exec", "-"); code != exitOK {
			t.Fatal(e.stderr.String())
		}
		id := e.result(t).RunID
		if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) || seen[id] {
			t.Errorf("run_id %q", id)
		}
		seen[id] = true
		if got := e.rt.Requests()[0].TaskID; got != "aicli-run-"+id {
			t.Errorf("task ID %q, run_id %q", got, id)
		}
	}
}
