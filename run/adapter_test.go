package run

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/internal/sealed"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// fakeAdapter is a CLI no aicli package names, which shows that Runner reaches one only through
// its capabilities: it prints "TEXT:<x>" lines, resumes with
// "--again ID", and says "out of juice" when it hits a limit.
type fakeAdapter struct{}

func (fakeAdapter) ParseVersion(out []byte) (string, bool) { return cli.FirstVersion(out) }

func (fakeAdapter) Name() string { return "fake" }

func (fakeAdapter) OutputFormat([]string) cli.Format { return cli.FormatJSONL }

func (fakeAdapter) Decoder(cli.Format) (stream.Decoder, bool) { return fakeDecoder{}, true }

func (fakeAdapter) StreamingArgs(_ profile.Profile, args []string) ([]string, error) {
	return append(slices.Clone(args), "--stream"), nil
}

func (fakeAdapter) ResumeInvocation(args []string, id string) ([]string, error) {
	return append(slices.Clone(args), "--again", id), nil
}

func (fakeAdapter) DetectQuota(combined string, _ int) (bool, time.Duration) {
	if strings.Contains(combined, "out of juice") {
		return true, 7 * time.Minute
	}
	return false, 0
}

func (fakeAdapter) DetectAuthInvalid(window string) bool {
	return strings.Contains(window, "who are you")
}

type fakeDecoder struct{}

func (fakeDecoder) Decode(line []byte) ([]stream.Event, error) {
	if rest, ok := strings.CutPrefix(string(line), "TEXT:"); ok {
		return []stream.Event{{Kind: stream.KindAssistantText, Text: rest + "\n"}, {Kind: stream.KindTurnCompleted, SessionID: "fake-1"}}, nil
	}
	return nil, nil
}

func fakeRegistry(t *testing.T) *cli.Registry {
	t.Helper()
	reg, err := cli.NewRegistry(sealed.New(), append(builtin.Adapters(), fakeAdapter{}),
		map[string]profile.Profile{
			"fake":      {CLI: "fake", Command: "fake", Role: profile.RoleAgent, Args: []string{"-p", "{prompt_file}"}},
			"fake_text": {CLI: "fake", Command: "fake", Role: profile.RoleText, Args: []string{"-p", "{prompt_file}"}, NoTools: true},
		})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// Adding a CLI to the set needs no change in run.
func TestRunner_NewCLINeedsNoCoreChange(t *testing.T) {
	reg := fakeRegistry(t)

	t.Run("streams decoded events and resumes through the adapter", func(t *testing.T) {
		rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "TEXT:hello\n"}}}
		var texts []string
		res, err := (&Runner{Runtime: rt, CLIs: reg}).Run(context.Background(), Request{
			Profile: "fake", Command: "fake", Args: []string{"-p", "{prompt_file}"}, Prompt: "p", Workspace: t.TempDir(),
			ResumeSessionID: "fake-1",
			OnEvent: func(ev stream.Event) {
				if ev.Kind == stream.KindAssistantText {
					texts = append(texts, ev.Text)
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		script := rt.Requests()[0].Command[2]
		if !strings.Contains(script, "'--stream'") || !strings.Contains(script, "'--again' 'fake-1'") {
			t.Errorf("adapter argv not applied: %s", script)
		}
		if !slices.Equal(texts, []string{"hello\n"}) || res.SessionID != "fake-1" {
			t.Errorf("texts = %q, session = %q", texts, res.SessionID)
		}
	})
	t.Run("classifies its quota and login failures", func(t *testing.T) {
		quota, _ := (&Runner{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{ExitCode: 1, Stderr: "out of juice"}}}, CLIs: reg}).
			Run(context.Background(), Request{Profile: "fake", Command: "fake", Prompt: "p", Workspace: t.TempDir()})
		if !quota.QuotaExceeded || quota.QuotaCooldown != 7*time.Minute {
			t.Errorf("quota = %v, cooldown = %v", quota.QuotaExceeded, quota.QuotaCooldown)
		}
		auth, _ := (&Runner{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{ExitCode: 1, Stderr: "who are you"}}}, CLIs: reg}).
			Run(context.Background(), Request{Profile: "fake", Command: "fake", Prompt: "p", Workspace: t.TempDir()})
		if !auth.AuthInvalid || !auth.AuthInvalidConfirmed {
			t.Errorf("auth = %+v", auth)
		}
	})
	t.Run("a profile outside the built-in set is never trusted as no-tools by the runtime", func(t *testing.T) {
		rt := &sandboxmock.Runtime{}
		if _, err := (&Runner{Runtime: rt, CLIs: reg}).Run(context.Background(), Request{
			Profile: "fake_text", Command: "fake", Args: []string{"-p", "{prompt_file}"}, Prompt: "p", Workspace: t.TempDir(),
		}); err != nil {
			t.Fatal(err)
		}
		if got := rt.Requests()[0].Profile; got != "" {
			t.Errorf("CommandRequest.Profile = %q, want empty: sandbox/host only knows built-in profiles", got)
		}
	})
	t.Run("a capability the CLI lacks is refused before launch", func(t *testing.T) {
		rt := &sandboxmock.Runtime{}
		for name, change := range map[string]func(*Request){
			"model":  func(r *Request) { r.Model = "m1" },
			"effort": func(r *Request) { r.Effort = "high" },
		} {
			req := Request{Profile: "fake", Command: "fake", Prompt: "p", Workspace: t.TempDir()}
			change(&req)
			if _, err := (&Runner{Runtime: rt, CLIs: reg}).Run(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("%s: err = %v, want ErrInvalidRequest", name, err)
			}
		}
		if n := len(rt.Requests()); n != 0 {
			t.Errorf("%d processes started", n)
		}
	})
	t.Run("the default registry does not know it", func(t *testing.T) {
		_, err := (&Runner{Runtime: &sandboxmock.Runtime{}}).Run(context.Background(), Request{
			Profile: "fake", Command: "fake", Prompt: "p", Workspace: t.TempDir(), ResumeSessionID: "x",
		})
		if err == nil {
			t.Error("resume on an unknown profile was accepted")
		}
	})
}

// The generic classification still works for a ref nobody wrote an adapter for.
func TestRunner_UnknownProfileUsesGenericRules(t *testing.T) {
	res, err := (&Runner{Runtime: &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{ExitCode: 1, Stderr: "please try again later"}}}}).
		Run(context.Background(), Request{Profile: "custom", Command: "x", Prompt: "p", Workspace: t.TempDir()})
	if err != nil || !res.QuotaExceeded {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if res.AuthInvalid != (rules.GenericAuthInvalid("")) {
		t.Errorf("AuthInvalid = %v", res.AuthInvalid)
	}
}
