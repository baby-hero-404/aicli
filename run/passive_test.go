package run

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

func claudeFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "cli", "claude", "claudestream", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func claudeReq(t *testing.T) Request {
	t.Helper()
	return Request{Profile: "claude_code", Command: "claude", Args: []string{"-p", "hi"}, Prompt: "do it", Workspace: t.TempDir()}
}

func TestRun_StructuredOutputDoesNotDependOnCallback(t *testing.T) {
	const reply = `{"type":"item.completed","item":{"type":"agent_message","text":"not logged in, 429?"}}` + "\n"
	for _, tc := range []struct {
		name, stdout string
		exit         int
		want         ErrorKind
	}{
		{"incomplete", `{"type":"turn.started"}`, 0, ErrorKindIncompleteStream},
		{"malformed", "garbage\n" + `{"type":"turn.completed"}`, 0, ErrorKindIncompleteStream},
		{"normal", strings.Repeat(reply, 50) + `{"type":"turn.completed"}`, 0, ""},
		{"failed", reply + `{"type":"turn.failed","error":{"message":"context_length_exceeded"}}`, 1, ErrorKindExit},
		{"quota", reply + `{"type":"turn.failed","error":{"message":"rate limit exceeded"}}`, 1, ErrorKindQuota},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, callback := range []func(stream.Event){nil, func(stream.Event) {}} {
				req := codexReq(t)
				req.Args = []string{"exec", "--json", "-"}
				req.OnDecodedEvent = callback
				rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: tc.stdout, ExitCode: tc.exit}}}
				res, err := (&Runner{Runtime: rt}).Run(t.Context(), req)
				if err != nil || !rt.Requests()[0].StructuredStdout || res.Success != (tc.want == "") || res.ErrorKind != tc.want || res.AuthInvalid {
					t.Fatalf("structured=%t, result=%+v, err=%v", rt.Requests()[0].StructuredStdout, res, err)
				}
			}
		})
	}
}

func TestRun_ClaudeSummary(t *testing.T) {
	req := claudeReq(t)
	req.Args = append(req.Args, "--output-format", "json")
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{
		{Stdout: `{"type":"result","is_error":true,"result":"Invalid API key"}`},
		{Stdout: `{"type":"result","is_error":false,"result":"429?"}`},
	}}
	r := &Runner{Runtime: rt}
	if res, err := r.Run(t.Context(), req); err != nil || res.Success || res.ErrorKind != ErrorKindAuth {
		t.Fatalf("failure: %+v, %v", res, err)
	}
	if res, err := r.Run(t.Context(), req); err != nil || !res.Success || res.FinalMessage != "429?" || res.QuotaExceeded {
		t.Fatalf("success: %+v, %v", res, err)
	}
}

func TestRun_NoToolsRejectsToolEvenWithoutCallback(t *testing.T) {
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}, {Stdout: streamFixture(t, "codex", "synthetic-success.jsonl")}}}
	if res, err := (&Runner{Runtime: rt}).Run(t.Context(), codexNoToolsReq(t)); err != nil || res.Success || res.ErrorKind != ErrorKindError {
		t.Fatalf("result %+v, error %v", res, err)
	}
}

// The passive callback leaves both argv and the structured watchdog unchanged.
func TestRun_OnDecodedEventIsPassive(t *testing.T) {
	stdout := claudeFixture(t, "synthetic-success.jsonl")
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout, Image: "sha256:abc", NetworkMode: "bridge"}}}
	req := claudeReq(t)
	req.Args = append(req.Args, "--output-format", "stream-json")
	var got []stream.Event
	req.OnDecodedEvent = func(e stream.Event) { got = append(got, e) }

	plain := claudeReq(t)
	plain.Args = slices.Clone(req.Args)
	rtPlain := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
	if _, err := (&Runner{Runtime: rtPlain}).Run(context.Background(), plain); err != nil {
		t.Fatal(err)
	}

	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := rt.Requests()[0].Command, rtPlain.Requests()[0].Command; !slices.Equal(a, b) {
		t.Errorf("argv changed by OnDecodedEvent:\n%q\n%q", a, b)
	}
	if !rt.Requests()[0].StructuredStdout || !rtPlain.Requests()[0].StructuredStdout {
		t.Error("both runs must disable the stdout loop detector")
	}
	if len(got) == 0 || !res.TurnCompleted || res.SessionID != "sess-1" || res.Image != "sha256:abc" || res.NetworkMode != "bridge" {
		t.Errorf("events = %d, result = %+v", len(got), res)
	}
	for _, e := range got {
		if e.SessionID != "" {
			t.Errorf("event carries a session ID: %+v", e)
		}
	}
}

func TestRun_OnDecodedEventDoesNotChangeClassification(t *testing.T) {
	// Plain text is never fed to a JSON decoder, even when it resembles JSON.
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"s\"}\nnot json\n"}}}
	req := claudeReq(t)
	req.OnDecodedEvent = func(stream.Event) {}
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil || !res.Success || res.TurnCompleted || res.SkippedLines != 0 {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestRun_OnEventAndOnDecodedEventExcludeEachOther(t *testing.T) {
	req := claudeReq(t)
	req.OnEvent, req.OnDecodedEvent = func(stream.Event) {}, func(stream.Event) {}
	if _, err := (&Runner{Runtime: &sandboxmock.Runtime{}}).Run(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("err = %v, want ErrInvalidRequest", err)
	}
}

func TestRun_StreamLogsReachTheRuntime(t *testing.T) {
	rt := &sandboxmock.Runtime{}
	req := claudeReq(t)
	var o, e bytes.Buffer
	req.StdoutLog, req.StderrLog = &o, &e
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := rt.Requests()[0]
	if got.StdoutLog != &o || got.StderrLog != &e {
		t.Errorf("writers not forwarded: %+v", got)
	}
}

// A resumed run must prove it continued the session it was asked to: a completed turn that does
// not name any session is a failure, not a success.
func TestRun_ResumeNeedsAPositiveSessionID(t *testing.T) {
	full := claudeFixture(t, "synthetic-success.jsonl")
	anonymous := strings.ReplaceAll(full, `"session_id":"sess-1",`, "")
	anonymous = strings.ReplaceAll(anonymous, `,"session_id":"sess-1"`, "")
	tests := []struct {
		name      string
		stdout    string
		wantOK    bool
		wantKind  ErrorKind
		resumeID  string
		wantMatch bool
	}{
		{"same session", full, true, "", "sess-1", false},
		{"no session reported", anonymous, false, ErrorKindSessionMismatch, "sess-1", true},
		{"fresh run needs none", anonymous, true, "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: tt.stdout}}}
			req := claudeReq(t)
			req.Args = append(req.Args, "--output-format", "stream-json")
			req.ResumeSessionID = tt.resumeID
			req.OnDecodedEvent = func(stream.Event) {}
			res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if res.Success != tt.wantOK || res.ErrorKind != tt.wantKind || res.SessionMismatch != tt.wantMatch || res.Error != res.SafeError {
				t.Errorf("res = %+v", res)
			}
		})
	}
}

func TestRun_SessionMismatchHasAKind(t *testing.T) {
	stdout := initLine("brand-new") + "\n" + textLine("brand-new", "x") + "\n"
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
	req := agyReq(t)
	req.ResumeSessionID = "old"
	collect(&req)
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil || res.ErrorKind != ErrorKindSessionMismatch || res.Error == "" || res.Error != res.SafeError {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}
