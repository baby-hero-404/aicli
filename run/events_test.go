package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

const promptInstruction = "Read and follow the complete task instructions in the file {prompt_file}, then carry them out."

func agyReq(t *testing.T) Request {
	t.Helper()
	return Request{
		Profile: "antigravity", Command: "agy",
		Args:   []string{"--dangerously-skip-permissions", "-p", promptInstruction, "--output-format", "json"},
		Prompt: "do it", Workspace: t.TempDir(),
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "cli", "agy", "agystream", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func textLine(id, delta string) string {
	return fmt.Sprintf(`{"event":"step_update","step_update":{"conversation_id":%q,"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":%q}}`, id, delta)
}

func collect(req *Request) *[]stream.Event {
	var got []stream.Event
	req.OnEvent = func(e stream.Event) { got = append(got, e) }
	return &got
}

func joined(evs []stream.Event) string {
	var b strings.Builder
	for _, e := range evs {
		if e.Kind == stream.KindAssistantText {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

func TestRun_StreamsEventsFromFixture(t *testing.T) {
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: fixture(t, "agy-1.6.3-tools.jsonl")}}}
	req := agyReq(t)
	got := collect(&req)

	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var kinds []stream.Kind
	for _, e := range *got {
		kinds = append(kinds, e.Kind)
		if e.SessionID != "" {
			t.Errorf("event %q leaks the session ID %q", e.Kind, e.SessionID)
		}
	}
	want := []stream.Kind{stream.KindTurnStarted, stream.KindToolUse, stream.KindToolResult, stream.KindAssistantText, stream.KindTurnCompleted}
	if !slices.Equal(kinds, want) {
		t.Errorf("kinds = %v, want %v", kinds, want)
	}
	if res.SessionID != "22222222-2222-4222-8222-222222222222" {
		t.Errorf("Result.SessionID = %q", res.SessionID)
	}
	if !strings.Contains(joined(*got), "secret-marker") {
		t.Errorf("assistant text = %q", joined(*got))
	}
	if res.SkippedLines != 0 {
		t.Errorf("SkippedLines = %d", res.SkippedLines)
	}
}

func TestRun_StreamingSwitchesOutputFormatAndKeepsPromptAfterDashP(t *testing.T) {
	rt := &sandboxmock.Runtime{}
	req := agyReq(t)
	req.ResumeSessionID = "conv-1"
	collect(&req)
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	reqs := rt.Requests()
	if len(reqs) != 1 || reqs[0].Output == nil {
		t.Fatalf("expected one sandbox request with Output set, got %+v", reqs)
	}
	script := reqs[0].Command[2]
	for _, frag := range []string{"'--output-format' 'stream-json'", "'--conversation' 'conv-1'"} {
		if !strings.Contains(script, frag) {
			t.Errorf("script lacks %s:\n%s", frag, script)
		}
	}
	if strings.Contains(script, "'json'") {
		t.Errorf("script still asks for json output:\n%s", script)
	}
	if !strings.Contains(script, "'-p' 'Read and follow") {
		t.Errorf("-p must be directly followed by the instruction:\n%s", script)
	}
	if strings.Index(script, "'--conversation'") < strings.Index(script, "'--output-format'") {
		t.Errorf("resume args must come after the output format:\n%s", script)
	}
}

func TestRun_NoOnEventKeepsBehavior(t *testing.T) {
	rt := &sandboxmock.Runtime{}
	req := agyReq(t)
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := rt.Requests()[0]
	if r.Output != nil {
		t.Error("Output must stay nil without OnEvent")
	}
	if script := r.Command[2]; !strings.Contains(script, "'--output-format' 'json'") || strings.Contains(script, "stream-json") {
		t.Errorf("non-streaming args changed:\n%s", script)
	}
}

func TestRun_OnEventRejectedForProfilesThatCannotStream(t *testing.T) {
	for _, profileRef := range []string{"no_such_profile", ""} {
		t.Run(profileRef, func(t *testing.T) {
			rt := &sandboxmock.Runtime{}
			req := baseReq(t)
			req.Profile = profileRef
			collect(&req)
			_, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
			if n := len(rt.Requests()); n != 0 {
				t.Errorf("runtime was called %d times", n)
			}
		})
	}
}

func TestRun_RedactsSecretsSplitAcrossDeltas(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a1B2", 9) // 36 chars after the prefix
	cut := len(secret) / 2
	stdout := strings.Join([]string{
		textLine("c", "my token is "+secret[:cut]),
		textLine("c", secret[cut:]+" end\nnext line\n"),
	}, "\n") + "\n"

	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
	req := agyReq(t)
	got := collect(&req)
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	text := joined(*got)
	if strings.Contains(text, secret) || strings.Contains(text, secret[:cut]) || strings.Contains(text, secret[cut:]) {
		t.Errorf("secret leaked: %q", text)
	}
	if text != "my token is [REDACTED] end\nnext line\n" {
		t.Errorf("text = %q", text)
	}
}

func TestRun_RedactsToolSummaries(t *testing.T) {
	secret := "ghp_" + strings.Repeat("z9Y8", 9)
	line := fmt.Sprintf(`{"event":"step_update","step_update":{"conversation_id":"c","step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"cmd":"echo %s"}}}}`, secret)
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: line + "\n"}}}
	req := agyReq(t)
	got := collect(&req)
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(*got) != 1 || strings.Contains((*got)[0].Tool.Summary, secret) || !strings.Contains((*got)[0].Tool.Summary, "[REDACTED]") {
		t.Errorf("events = %+v", *got)
	}
}

func TestRun_FlushesUnfinishedTextAndCountsSkippedLines(t *testing.T) {
	stdout := "not json at all\n" + textLine("c", "no newline at the end")
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
	req := agyReq(t)
	got := collect(&req)
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if joined(*got) != "no newline at the end" {
		t.Errorf("text = %q", joined(*got))
	}
	if res.SkippedLines != 1 {
		t.Errorf("SkippedLines = %d, want 1", res.SkippedLines)
	}
}

func TestRun_RedactsCredentialAcrossForcedCut(t *testing.T) {
	const secret = "opaque-credential-901234"
	input := strings.Repeat("x", textHoldMax) + secret + strings.Repeat("y", textHoldTail-len(secret)/2)
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: textLine("c", input) + "\n" + resultLine("c", "SUCCESS")}}}
	req := agyReq(t)
	req.CredentialFiles = map[string]string{"login": secret}
	got := collect(&req)
	res, err := (&Runner{Runtime: rt}).Run(t.Context(), req)
	if err != nil || !res.Success || joined(*got) != strings.ReplaceAll(input, secret, "[REDACTED]") {
		t.Fatalf("credential crossing the event buffer cut, error %v", err)
	}
}

func TestRun_LongLineWithoutBreakIsFlushedInPieces(t *testing.T) {
	long := strings.Repeat("é", textHoldMax) // 2 bytes each, so it crosses the hold limit
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: textLine("c", long) + "\n"}}}
	req := agyReq(t)
	got := collect(&req)
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if joined(*got) != long {
		t.Errorf("text was altered (len %d, want %d)", len(joined(*got)), len(long))
	}
	for _, e := range *got {
		if e.Kind == stream.KindAssistantText && !strings.HasSuffix(e.Text, "é") && !strings.HasSuffix(e.Text, "\n") {
			t.Error("a chunk ends in the middle of a UTF-8 sequence")
		}
	}
	if len(*got) < 2 {
		t.Errorf("expected the text in several chunks, got %d", len(*got))
	}
}

func TestRun_RuntimeErrorStillFlushesAndFails(t *testing.T) {
	rt := &sandboxmock.Runtime{Err: errors.New("boom")}
	req := agyReq(t)
	collect(&req)
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func initLine(id string) string {
	return fmt.Sprintf(`{"event":"init","conversation_id":%q,"init":{}}`, id)
}

func TestRun_SessionMismatchStopsAndSuppressesEvents(t *testing.T) {
	stdout := strings.Join([]string{
		initLine("brand-new"),
		textLine("brand-new", "Hello from a conversation you did not ask for"),
	}, "\n") + "\n"
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
	req := agyReq(t)
	req.ResumeSessionID = "old-conversation"
	got := collect(&req)

	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.SessionMismatch || res.Success || res.SessionID != "brand-new" {
		t.Errorf("result = %+v", res)
	}
	if len(*got) != 0 {
		t.Errorf("events leaked from the wrong session: %+v", *got)
	}
}

func TestRun_SessionMatchIsNotAMismatch(t *testing.T) {
	stdout := initLine("same") + "\n" + textLine("same", "ok\n") + "\n"
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
	req := agyReq(t)
	req.ResumeSessionID = "same"
	got := collect(&req)
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil || res.SessionMismatch || res.SessionID != "same" || joined(*got) != "ok\n" {
		t.Errorf("res = %+v, err = %v, text = %q", res, err, joined(*got))
	}
}

// What each pinned CLI printed when it was asked for a session it does not have. A run that ended for a
// reason of its own before a session was named says nothing about the session.
func TestRun_ASessionThatIsGone(t *testing.T) {
	const asked = "11111111-1111-4111-8111-111111111111"
	for _, tt := range []struct {
		name string
		req  Request
		out  sandbox.CommandResult
		gone bool
		kind ErrorKind
	}{
		{"agy", agyReq(t), sandbox.CommandResult{Stdout: fixture(t, "agy-1.6.3-notfound.jsonl"), Stderr: fixture(t, "agy-1.6.3-notfound.stderr")}, true, ErrorKindExit},
		{"claude", claudeReq(t), sandbox.CommandResult{Stdout: streamFixture(t, "claude", "claude-2.1.357-nosession.jsonl")}, true, ErrorKindExit},
		{"codex", codexReq(t), sandbox.CommandResult{Stderr: "no rollout found for thread id " + asked + "\n"}, true, ErrorKindExit},
		{"a dead login", agyReq(t), sandbox.CommandResult{Stdout: fixture(t, "agy-1.6.1-auth.jsonl")}, false, ErrorKindAuth},
		{"no output for too long", codexReq(t), sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonIdleTimeout}, false, ErrorKindIdleTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.out.ExitCode = 1
			req := tt.req
			req.ResumeSessionID = asked
			collect(&req)
			res, err := (&Runner{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{&tt.out}}}).Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if res.Success || res.SessionMismatch != tt.gone || res.SessionID != "" || res.ErrorKind != tt.kind {
				t.Errorf("mismatch %v, session %q, kind %q", res.SessionMismatch, res.SessionID, res.ErrorKind)
			}
		})
	}
}

func TestRun_FreshRunNeverMismatches(t *testing.T) {
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: initLine("whatever") + "\n"}}}
	req := agyReq(t)
	collect(&req)
	if res, err := (&Runner{Runtime: rt}).Run(context.Background(), req); err != nil || res.SessionMismatch {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestRun_MismatchCancelsTheRuntimeContext(t *testing.T) {
	rt := &ctxProbe{stdout: initLine("other") + "\n"}
	req := agyReq(t)
	req.ResumeSessionID = "old"
	collect(&req)
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil || !res.SessionMismatch {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if !rt.cancelled {
		t.Error("the sandbox context was not cancelled after a mismatch")
	}
}

// ctxProbe writes stdout, then reports whether its context had been cancelled by then.
type ctxProbe struct {
	sandbox.StubRuntime
	stdout    string
	cancelled bool
}

func (c *ctxProbe) Run(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	_, _ = io.WriteString(req.Output, c.stdout)
	c.cancelled = ctx.Err() != nil
	return nil, ctx.Err()
}

func resultLine(id, status string) string {
	return fmt.Sprintf(`{"event":"result","result":{"conversation_id":%q,"status":%q}}`, id, status)
}

// A reply that talks about rate limits or 401s is not a quota or auth failure when the CLI says
// the turn succeeded and exited cleanly.
func TestRun_ReplyMentioningFailureWordsIsStillASuccess(t *testing.T) {
	for _, reply := range []string{
		"Back off and retry when you get HTTP 429 or a rate limit error.",
		"Return 401 Unauthorized when the token is missing; the user is not authenticated.",
		"The quota exceeded path should log and continue.",
	} {
		stdout := strings.Join([]string{initLine("s1"), textLine("s1", reply), resultLine("s1", "SUCCESS")}, "\n") + "\n"
		rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}
		req := agyReq(t)
		collect(&req)

		res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !res.Success || res.QuotaExceeded || res.AuthInvalid || res.Error != "" {
			t.Errorf("reply %q misclassified: %+v", reply, res)
		}
	}
}

// The same words still count when the run did not succeed.
func TestRun_FailureSignaturesStillDetectedWhenTheRunFailed(t *testing.T) {
	tests := []struct {
		name   string
		result sandbox.CommandResult
		check  func(*Result) bool
	}{
		{"malformed stdout cannot quarantine", sandbox.CommandResult{Stdout: "Authentication failed"}, func(r *Result) bool { return !r.AuthInvalid && r.SkippedLines == 1 && !r.Success }},
		{"quota, non-zero exit", sandbox.CommandResult{ExitCode: 1, Stderr: "quota exceeded"}, func(r *Result) bool { return r.QuotaExceeded && !r.Success }},
		{"auth, non-zero exit", sandbox.CommandResult{ExitCode: 1, Stderr: "Not logged in"}, func(r *Result) bool { return r.AuthInvalidConfirmed && !r.Success }},
		{"auth, exit 0 but no completed turn", sandbox.CommandResult{Stderr: "Authentication failed"}, func(r *Result) bool { return r.AuthInvalid && !r.Success }},
		{
			"quota, CLI reported a failed turn",
			sandbox.CommandResult{Stdout: strings.Join([]string{initLine("s1"), resultLine("s1", "RESOURCE_EXHAUSTED")}, "\n")},
			func(r *Result) bool { return r.QuotaExceeded },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{&tt.result}}
			req := agyReq(t)
			collect(&req)
			res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !tt.check(res) {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

func streamFixture(t *testing.T, cli, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "cli", cli, cli+"stream", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Codex and Claude stream through their own decoders: a successful turn needs no failure scan,
// and the session ID is kept off the events.
func TestRun_StreamsCodexAndClaude(t *testing.T) {
	for _, tc := range []struct {
		name, cli, fixture, session string
		req                         Request
		wantArgs                    []string
	}{
		{"codex", "codex", "synthetic-success.jsonl", "0199-aaaa-bbbb",
			Request{Profile: "openai_codex", Command: "codex", Args: []string{"exec", "--full-auto", promptInstruction}},
			[]string{"'exec' '--json' '--full-auto'"}},
		{"claude", "claude", "synthetic-success.jsonl", "sess-1",
			Request{Profile: "claude_code", Command: "claude", Args: []string{"-p", promptInstruction, "--output-format", "json"}},
			[]string{"'--output-format' 'stream-json' '--verbose'"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: streamFixture(t, tc.cli, tc.fixture)}}}
			req := tc.req
			req.Prompt, req.Workspace = "go", t.TempDir()
			got := collect(&req)
			res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
			if err != nil || !res.Success || res.SessionID != tc.session || res.SkippedLines != 0 {
				t.Fatalf("Run = %+v, %v", res, err)
			}
			if res.QuotaExceeded || res.AuthInvalid {
				t.Errorf("a completed turn quoting 429/401 was classified as a failure: %+v", res)
			}
			for _, e := range *got {
				if e.SessionID != "" {
					t.Errorf("event %q leaks the session ID", e.Kind)
				}
			}
			script := strings.Join(rt.Requests()[0].Command, " ")
			for _, w := range tc.wantArgs {
				if !strings.Contains(script, w) {
					t.Errorf("command lacks %s: %s", w, script)
				}
			}
		})
	}
}

func codexReq(t *testing.T) Request {
	t.Helper()
	return Request{Profile: "openai_codex", Command: "codex", Args: []string{"exec", "--full-auto", promptInstruction}, Prompt: "go", Workspace: t.TempDir()}
}

func runStreamed(t *testing.T, req Request, stdout string, exit int) *Result {
	t.Helper()
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout, ExitCode: exit}}}
	collect(&req)
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return res
}

func TestRun_StrictStructuredClassification(t *testing.T) {
	good := streamFixture(t, "codex", "synthetic-success.jsonl")

	res := runStreamed(t, codexReq(t), good, 0)
	if !res.Success || !res.TurnCompleted || res.ErrorKind != "" || res.Error != "" || res.SafeError != "" {
		t.Errorf("completed turn: %+v", res)
	}
	if res.FinalMessage != `Done: 429 rows, "401 Unauthorized" is a literal.` {
		t.Errorf("FinalMessage = %q", res.FinalMessage)
	}

	// A stream cut off before turn.completed is a failure, even with a clean exit.
	cut := good[:strings.Index(good, `{"type":"item.completed","item":{"id":"item_2"`)]
	if res := runStreamed(t, codexReq(t), cut, 0); res.Success || res.TurnCompleted || res.ErrorKind != ErrorKindIncompleteStream {
		t.Errorf("stream without a completed turn: %+v", res)
	}
	// A line cut in half is skipped, and one skipped line fails the run.
	torn := good + `{"type":"item.comple` + "\n"
	if res := runStreamed(t, codexReq(t), torn, 0); res.Success || res.SkippedLines != 1 || res.ErrorKind != ErrorKindIncompleteStream {
		t.Errorf("stream with a skipped line: %+v", res)
	}
	// A reported failed turn.
	failed := streamFixture(t, "codex", "synthetic-failed.jsonl")
	if res := runStreamed(t, codexReq(t), failed, 0); res.Success || res.ErrorKind != ErrorKindTurnFailed {
		t.Errorf("failed turn with exit 0: %+v", res)
	}
	// Nothing at all on a streamed run is a failure too.
	if res := runStreamed(t, codexReq(t), "", 0); res.Success {
		t.Errorf("empty stream succeeded: %+v", res)
	}
}

func TestRun_ErrorNeverCarriesCLIOutput(t *testing.T) {
	const secret = "sk-ant-api03-SECRETSECRETSECRETSECRET"
	for name, tc := range map[string]struct {
		stdout string
		exit   int
		kind   ErrorKind
	}{
		"auth":     {"Invalid API key " + secret, 1, ErrorKindAuth},
		"quota":    {"rate limit exceeded for " + secret, 1, ErrorKindQuota},
		"exit":     {"boom " + secret, 2, ErrorKindExit},
		"awaiting": {"token " + secret + "\nDo you want to continue? (y/n)", 0, ErrorKindAwaitingInput},
	} {
		t.Run(name, func(t *testing.T) {
			runner, rt := newRunner(&sandbox.CommandResult{Stdout: tc.stdout, ExitCode: tc.exit})
			_ = rt
			res, err := runner.Run(context.Background(), baseReq(t))
			if err != nil {
				t.Fatal(err)
			}
			if res.Success {
				t.Fatalf("succeeded: %+v", res)
			}
			if res.ErrorKind != tc.kind || res.Error == "" || res.SafeError != res.Error {
				t.Errorf("kind = %q error = %q safe = %q", res.ErrorKind, res.Error, res.SafeError)
			}
			if strings.Contains(res.Error, "SECRET") || strings.Contains(res.Error, tc.stdout) {
				t.Errorf("the error carries CLI output: %q", res.Error)
			}
		})
	}
}

func TestRun_CountsDeniedToolCalls(t *testing.T) {
	req := Request{Profile: "claude_code", Command: "claude", Args: []string{"-p", promptInstruction, "--output-format", "json"}, Prompt: "go", Workspace: t.TempDir()}
	res := runStreamed(t, req, streamFixture(t, "claude", "synthetic-denied.jsonl"), 0)
	if !res.Success || res.ToolsDenied != 1 || res.FinalMessage != "I could not." && res.FinalMessage != "" {
		t.Errorf("denied run: success=%v denied=%d final=%q", res.Success, res.ToolsDenied, res.FinalMessage)
	}
}

// A refused call recorded on the real CLI leaves the turn successful and counted.
func TestRun_RecordedClaudeDenial(t *testing.T) {
	req := Request{Profile: "claude_code", Command: "claude", Args: []string{"-p", promptInstruction, "--output-format", "json"}, Prompt: "go", Workspace: t.TempDir()}
	res := runStreamed(t, req, streamFixture(t, "claude", "claude-2.1.348-denied.jsonl"), 0)
	if !res.Success || res.ToolsDenied != 1 || res.ErrorKind != "" {
		t.Errorf("denied run: success=%v denied=%d kind=%q", res.Success, res.ToolsDenied, res.ErrorKind)
	}
	// The denial summary arrives with the result, after the answer: it must not erase it.
	if !strings.Contains(res.FinalMessage, "refused.txt") {
		t.Errorf("FinalMessage = %q, want the assistant's answer", res.FinalMessage)
	}
}

// Recorded on agy 1.6.1 with a login the server refuses, in both output formats.
func TestRun_RecordedAgyDeadLogin(t *testing.T) {
	const stderr = `error: Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": oauth2: "invalid_grant" "Bad Request"`
	for _, tt := range []struct {
		name, fixture, stderr string
		streamed              bool
	}{
		{"stream, stderr beside it", "agy-1.6.1-auth.jsonl", stderr, true},
		{"stream, the error on stdout only", "agy-1.6.1-auth.jsonl", "", true},
		{"single summary object on stdout", "agy-1.6.1-auth-summary.json", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: streamFixture(t, "agy", tt.fixture), Stderr: tt.stderr, ExitCode: 1}}}
			req := Request{Profile: "antigravity", Command: "agy", Args: []string{"-p", promptInstruction, "--output-format", "json"}, Prompt: "go", Workspace: t.TempDir()}
			if tt.streamed {
				collect(&req)
			}
			res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Success || !res.AuthInvalidConfirmed || res.ErrorKind != ErrorKindAuth {
				t.Errorf("success=%v confirmed=%v kind=%q, want a confirmed auth failure", res.Success, res.AuthInvalidConfirmed, res.ErrorKind)
			}
		})
	}
}

// A recorded codex login whose refresh token the server refused: confirmed, so that a pool moves
// to another login.
func TestRun_RecordedCodexDeadLogin(t *testing.T) {
	res := runStreamed(t, codexReq(t), streamFixture(t, "codex", "codex-0.177.3-auth.jsonl"), 1)
	if res.Success || !res.AuthInvalidConfirmed || res.ErrorKind != ErrorKindAuth {
		t.Errorf("success=%v confirmed=%v kind=%q, want a confirmed auth failure", res.Success, res.AuthInvalidConfirmed, res.ErrorKind)
	}
}

// A plain-text run scans the reply too: quoting agy's error must not condemn a working login.
func TestRun_AgyReplyQuotingTheError(t *testing.T) {
	summary := `{"status":"SUCCESS","response":"It failed with: Eligibility check failed: Post x: oauth2: \"invalid_grant\""}`
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: summary}}}
	req := Request{Profile: "antigravity", Command: "agy", Args: []string{"-p", promptInstruction, "--output-format", "json"}, Prompt: "go", Workspace: t.TempDir()}
	res, err := (&Runner{Runtime: rt}).Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Success || res.AuthInvalid {
		t.Errorf("success=%v authInvalid=%v, want an ordinary success", res.Success, res.AuthInvalid)
	}
}

// withRateLimits puts one rate_limit_event per info before the result line of a claude stream.
func withRateLimits(t *testing.T, stdout string, infos ...string) string {
	t.Helper()
	lines := strings.SplitAfter(strings.TrimSpace(stdout), "\n")
	var b strings.Builder
	for _, info := range infos {
		b.WriteString(`{"type":"rate_limit_event","rate_limit_info":` + info + "}\n")
	}
	return strings.Join(lines[:len(lines)-1], "") + b.String() + lines[len(lines)-1] + "\n"
}

func TestRun_RateLimit(t *testing.T) {
	const full = `{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.82,"resetsAt":1766570000,"unifiedWindows":{"five_hour":{"status":"allowed_warning","utilization":0.82,"resetsAt":1766570000},"seven_day":{"status":"allowed","utilization":0.35,"resetsAt":1767000000}}}`
	for _, tt := range []struct {
		name   string
		infos  []string
		status string             // "": no state
		used   map[string]float64 // by window
	}{
		{"none", nil, "", nil},
		{"windows", []string{full}, "allowed_warning", map[string]float64{"five_hour": 0.82, "seven_day": 0.35}},
		{"a later event without windows keeps them", []string{full, `{"status":"allowed"}`}, "allowed", map[string]float64{"five_hour": 0.82, "seven_day": 0.35}},
		{"a later event replaces the window it names", []string{full, `{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.9}}}`}, "allowed", map[string]float64{"five_hour": 0.9, "seven_day": 0.35}},
		{"windows after an event without them", []string{`{"status":"allowed"}`, full}, "allowed_warning", map[string]float64{"five_hour": 0.82, "seven_day": 0.35}},
		{"an unknown form does not fail the run", []string{`{"status":"allowed","resetsAt":"soon"}`}, "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout := withRateLimits(t, claudeOK(t), tt.infos...)
			check := func(kind string, success bool, rl *stream.RateLimit) {
				t.Helper()
				if !success {
					t.Errorf("%s failed", kind)
				}
				if (rl == nil) != (tt.status == "") {
					t.Fatalf("%s: RateLimit = %+v", kind, rl)
				}
				if rl == nil {
					return
				}
				used := map[string]float64{}
				for name, w := range rl.Windows {
					used[name] = *w.Utilization
				}
				if rl.Status != tt.status || !maps.Equal(used, tt.used) {
					t.Errorf("%s: status %q, used %v, want %q, %v", kind, rl.Status, used, tt.status, tt.used)
				}
			}

			req := claudeReq(t)
			evs := collect(&req)
			res, err := (&Runner{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: stdout}}}}).Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			check("Run", res.Success && res.SkippedLines == 0, res.RateLimit)
			if slices.ContainsFunc(*evs, func(e stream.Event) bool { return e.Kind == stream.KindRateLimit || e.RateLimit != nil }) {
				t.Errorf("the account's state was forwarded: %+v", *evs)
			}

			one, err, _ := oneShot(t, []*sandbox.CommandResult{claudeProbe(), {Stdout: stdout}}, OneShotRequest{Profile: "claude_code_notools", Prompt: "x"})
			if err != nil {
				t.Fatal(err)
			}
			check("OneShot", one.Success, one.RateLimit)
		})
	}
}
