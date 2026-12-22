package run

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// pickyCLI tells what a limit covers.
type pickyCLI struct{ plainCLI }

func (pickyCLI) QuotaScope(out string) cli.QuotaScope {
	if strings.Contains(out, "account") {
		return cli.QuotaScopeLogin
	}
	return cli.QuotaScopeUnknown
}

func TestRunOnlyOnTheExpectedVersion(t *testing.T) {
	p, _ := profileset.Lookup("claude_code")
	for _, tt := range []struct {
		version, effort string
		listed          bool
		want            error
	}{
		{"2.1.348", "", false, nil},
		{"2.1.349", "", false, ErrVersionMismatch},
		{"", "low", false, nil},
		{"", "unheard", false, ErrInvalidRequest},
		{"", "unheard", true, nil},
		{"", "--x", true, ErrInvalidRequest},
	} {
		started := false
		rt := &scriptRuntime{version: "2.1.348", script: func(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
			started = true
			if cmd := strings.Join(req.Command, " "); !strings.Contains(cmd, tt.effort) {
				t.Errorf("command = %s", cmd)
			}
			return &sandbox.CommandResult{ExitCode: 1}, nil
		}}
		_, err := (&Runner{Runtime: rt}).Run(t.Context(), Request{
			Profile: "claude_code", Command: p.Command, Args: p.Args, Prompt: "p", Workspace: t.TempDir(),
			CLIVersion: tt.version, Effort: tt.effort, EffortListed: tt.listed,
		})
		if !errors.Is(err, tt.want) || started != (tt.want == nil) {
			t.Errorf("%+v: err = %v, started = %v", tt, err, started)
		}
	}
	_, err := (&Runner{Runtime: &scriptRuntime{version: "1.0.0"}}).Run(t.Context(), Request{Command: "sh", Args: []string{"x"}, Workspace: t.TempDir(), CLIVersion: "1.0.0"})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a version without a profile: %v", err)
	}
}

func TestQuotaScopeReachesTheResult(t *testing.T) {
	for stderr, want := range map[string]cli.QuotaScope{"429 rate limit exceeded for this account": cli.QuotaScopeLogin, "429 rate limit exceeded": cli.QuotaScopeUnknown} {
		rt := &scriptRuntime{version: "1.0.0", script: func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error) {
			return &sandbox.CommandResult{ExitCode: 1, Stderr: stderr}, nil
		}}
		res, err := fakeRunner(t, pickyCLI{}, rt).Run(t.Context(), Request{Profile: "fake", Command: "fakecli", Args: []string{"x"}, Prompt: "p", Workspace: t.TempDir()})
		if err != nil || !res.QuotaExceeded || res.QuotaScope != want {
			t.Errorf("%q: %+v, %v", stderr, res, err)
		}
	}
}

func TestReportedModelStaysInTheResult(t *testing.T) {
	var seen []stream.Event
	var sessions []string
	s := &eventSink{onEvent: func(e stream.Event) { seen = append(seen, e) }, onSession: func(id string) { sessions = append(sessions, id) }}
	s.push(stream.Event{Kind: stream.KindTurnStarted, SessionID: "s", Model: "opus-5"})
	s.push(stream.Event{Kind: stream.KindToolUse, SessionID: "s"})
	if s.model != "opus-5" || len(seen) != 2 || !slices.Equal(sessions, []string{"s"}) || seen[0].Model != "" || seen[0].SessionID != "" {
		t.Errorf("model = %q, sessions = %q, events = %+v", s.model, sessions, seen)
	}
}
