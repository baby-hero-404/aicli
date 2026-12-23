package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/sandbox"
)

// A CLI that is told to read its prompt from a file shows that read, with the whole prompt, as one of
// its tool calls. Where the CLI takes a prompt on stdin, nothing may point it at a file.
func TestRun_PromptViaStdinOnAgentProfiles(t *testing.T) {
	tests := []struct {
		name, profile, resume string
		args                  []string // nil: the CLI must be started directly with these
	}{
		{name: "claude", profile: "claude_code", args: []string{"--allowedTools", "Read,Edit,Write,Bash", "-p", "--output-format", "json"}},
		{name: "claude resumed", profile: "claude_code", resume: "s-1", args: []string{"--allowedTools", "Read,Edit,Write,Bash", "-p", "--output-format", "json", "--resume", "s-1"}},
		{name: "codex", profile: "openai_codex", args: []string{"exec", "--dangerously-bypass-approvals-and-sandbox", "--disable", "apps", "--disable", "plugins", "-"}},
		{name: "codex resumed", profile: "openai_codex", resume: "s-1", args: []string{"exec", "resume", "--dangerously-bypass-approvals-and-sandbox", "--disable", "apps", "--disable", "plugins", "s-1", "-"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, ok := profileset.Lookup(tt.profile)
			if !ok {
				t.Fatalf("no profile %s", tt.profile)
			}
			runner, rt := newRunner()
			req := Request{Profile: tt.profile, Command: p.Command, Args: p.Args, Prompt: "say maple", PromptViaStdin: true,
				ResumeSessionID: tt.resume, Workspace: t.TempDir()}
			if _, err := runner.Run(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			got := rt.reqs[len(rt.reqs)-1]
			if want := append([]string{p.Command}, tt.args...); !slices.Equal(got.Command, want) {
				t.Errorf("Command = %q, want %q", got.Command, want)
			}
			if string(got.Stdin) != req.Prompt {
				t.Errorf("Stdin = %q, want the prompt", got.Stdin)
			}
		})
	}
}

// agy frames the prompt as a line of JSON.
func TestRun_PromptViaStdinOnAgy(t *testing.T) {
	p, _ := profileset.Lookup("antigravity")
	runner, rt := newRunner()
	req := Request{Profile: "antigravity", Command: p.Command, Args: p.Args, Prompt: "say maple", PromptViaStdin: true,
		Model: "m-1", ResumeSessionID: "s-1", Workspace: t.TempDir()}
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := rt.reqs[len(rt.reqs)-1]
	want := []string{"agy", "--dangerously-skip-permissions", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json",
		"--model", "m-1", "-p", "", "--conversation", "s-1"}
	if !slices.Equal(got.Command, want) {
		t.Errorf("Command = %q, want %q", got.Command, want)
	}
	if string(got.Stdin) != `{"event":"user","message":{"content":"say maple"}}`+"\n" {
		t.Errorf("Stdin = %q", got.Stdin)
	}
}

// A caller's own arguments that still name the prompt file win: the CLI reads the file, so it must exist.
func TestRun_PromptViaStdinFallsBackToTheFile(t *testing.T) {
	req := baseReq(t)
	req.PromptViaStdin = true
	runner, rt := newRunner()
	var onDisk string
	rt.onRun = func(r sandbox.CommandRequest) {
		b, _ := os.ReadFile(filepath.Join(r.StateDir, "prompt.md"))
		onDisk = string(b)
	}
	if _, err := runner.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	script := strings.Join(rt.reqs[len(rt.reqs)-1].Command, " ")
	if !strings.Contains(script, "/run/aicli/prompt.md") || strings.Contains(script, "< '") || onDisk != req.Prompt {
		t.Errorf("script = %s, prompt file = %q", script, onDisk)
	}
}
