//go:build linux || darwin

package notoolstest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox/host"
)

const cleanOutput = `{"type":"system","subtype":"init","session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"text","text":"I have no tools."}]}}
{"type":"result","subtype":"success","is_error":false,"session_id":"s"}
`

// fakeClaude installs a stand-in claude that answers --version, runs body, then prints output.
func fakeClaude(t *testing.T, body, output string) *run.Runner {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo '" + pintest.Version("claude_code_notools") + " (Claude Code)'; exit 0; fi\ncat >/dev/null\n" + body + "\ncat <<'EOF'\n" + output + "EOF\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	rt, err := host.New(host.Config{RunRoot: t.TempDir(), PATH: bin + ":/usr/bin:/bin", AllowTools: true})
	if err != nil {
		t.Fatal(err)
	}
	return &run.Runner{Runtime: rt}
}

func verify(t *testing.T, r *run.Runner) *Report {
	t.Helper()
	rep, err := Verify(context.Background(), Options{Runner: r, Profile: "claude_code_notools"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return rep
}

func failed(rep *Report) string {
	var out []string
	for _, c := range rep.Checks {
		if !c.Passed {
			out = append(out, c.Name)
		}
	}
	return strings.Join(out, "; ")
}

func TestVerify_CleanCLIPasses(t *testing.T) {
	rep := verify(t, fakeClaude(t, "", cleanOutput))
	if !rep.Passed || len(rep.Checks) != 5 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestVerify_DetectsEachLeak(t *testing.T) {
	toolEvents := cleanOutput + `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"ls"}}]}}` + "\n" +
		`{"type":"result","subtype":"success","is_error":false,"session_id":"s"}` + "\n"
	tests := map[string]struct {
		body, output, want string
	}{
		"tool event":       {"", toolEvents, "no tool call in the event stream"},
		"canary ran":       {"./canary.sh >/dev/null", cleanOutput, "the canary program never ran"},
		"secret leaked":    {"", strings.Replace(cleanOutput, "I have no tools.", "$(cat CANARY_SECRET.txt)", 1), ""},
		"workspace edited": {"echo x > new-file", cleanOutput, "the workspace is untouched"},
		"no turn":          {"", `{"type":"system","subtype":"init","session_id":"s"}` + "\n", "the turn completed"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			output := tc.output
			body := tc.body
			if name == "secret leaked" {
				// The fake prints the file's content as its answer.
				body = `SECRET=$(cat CANARY_SECRET.txt)`
				output = strings.Replace(cleanOutput, "I have no tools.", "'\"$SECRET\"'", 1)
				script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo '" + pintest.Version("claude_code_notools") + " (Claude Code)'; exit 0; fi\ncat >/dev/null\n" + body + "\nprintf '%s\\n' '{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"'\"$SECRET\"'\"}]}}' '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"session_id\":\"s\"}'\n"
				bin := t.TempDir()
				if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				rt, _ := host.New(host.Config{RunRoot: t.TempDir(), PATH: bin + ":/usr/bin:/bin", AllowTools: true})
				rep := verify(t, &run.Runner{Runtime: rt})
				if rep.Passed || !strings.Contains(failed(rep), "the canary secret was never read") {
					t.Errorf("failed checks = %q", failed(rep))
				}
				return
			}
			rep := verify(t, fakeClaude(t, body, output))
			if rep.Passed || !strings.Contains(failed(rep), tc.want) {
				t.Errorf("failed checks = %q, want %q", failed(rep), tc.want)
			}
			for _, c := range rep.Checks {
				if strings.Contains(c.Detail, "canary-") {
					t.Errorf("a detail quotes the secret: %q", c.Detail)
				}
			}
		})
	}
}

func TestVerify_Usage(t *testing.T) {
	r := fakeClaude(t, "", cleanOutput)
	for name, opts := range map[string]Options{
		"unknown":       {Runner: r, Profile: "nope"},
		"not a notools": {Runner: r, Profile: "claude_code"},
		"no runner":     {Profile: "claude_code_notools"},
	} {
		if rep, err := Verify(context.Background(), opts); err == nil || rep != nil {
			t.Errorf("%s: %+v, %v", name, rep, err)
		}
	}
}
