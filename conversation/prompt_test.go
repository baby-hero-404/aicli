package conversation

import (
	"context"
	"strings"
	"testing"
)

// The message is given to the CLI as its prompt. A CLI sent to read it from a file would show the
// read, and everything in the file, among the tool calls of the turn.
func TestTurnGivesTheMessageOnStdin(t *testing.T) {
	for _, profile := range []string{"claude_code", "openai_codex", "antigravity"} {
		t.Run(profile, func(t *testing.T) {
			rt := scripted()
			h := newHarness(t, rt, func(c *Config) { c.Profiles = []string{profile} })
			c, err := h.svc.Create(context.Background(), alice, profile, "t")
			if err != nil {
				t.Fatal(err)
			}
			h.send(alice, c.ID, "say maple", "m1")
			h.settle(c.ID)

			reqs := rt.Requests()
			if len(reqs) != 1 {
				t.Fatalf("runs = %d", len(reqs))
			}
			if argv := strings.Join(reqs[0].Command, " "); strings.Contains(argv, "prompt.md") {
				t.Errorf("the CLI is pointed at a file: %s", argv)
			}
			if !strings.Contains(string(reqs[0].Stdin), "say maple") {
				t.Errorf("Stdin = %q, want the message", reqs[0].Stdin)
			}
		})
	}
}
