package conversation

import (
	"fmt"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

const codexThread = "0199a213-81c0-7800-8aa1-bbab2a035a53"

// codexTurn is what codex prints for a turn; in and out count the whole thread.
func codexTurn(in, out int) *sandbox.CommandResult {
	return &sandbox.CommandResult{Stdout: `{"type":"thread.started","thread_id":"` + codexThread + `"}` + "\n" +
		`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":"ok"}}` + "\n" +
		fmt.Sprintf(`{"type":"turn.completed","usage":{"input_tokens":%d,"output_tokens":%d}}`, in, out) + "\n"}
}

// The numbers are those of the real conversation of 2026-12-23, by codex's own log.
func TestResumedTurnCountsItsOwnTokens(t *testing.T) {
	failed := &sandbox.CommandResult{ExitCode: 1, Stdout: `{"type":"thread.started","thread_id":"` + codexThread + `"}` + "\n" +
		`{"type":"turn.failed","error":{"message":"no"}}` + "\n"}
	for _, tt := range []struct {
		name  string
		runs  []*sandbox.CommandResult
		drop  bool // the baseline, as in a conversation from before it was kept
		total []string
	}{
		{"two turns", []*sandbox.CommandResult{codexTurn(37662, 128), codexTurn(63211, 187)}, false, []string{"37790", "25608"}},
		{"three turns", []*sandbox.CommandResult{codexTurn(10, 1), codexTurn(30, 3), codexTurn(60, 6)}, false, []string{"11", "22", "33"}},
		{"a failed turn in between", []*sandbox.CommandResult{codexTurn(10, 1), failed, codexTurn(60, 6)}, false, []string{"11", "", "55"}},
		{"no baseline", []*sandbox.CommandResult{codexTurn(10, 1), codexTurn(30, 3)}, true, []string{"11", ""}},
		{"a count that went back", []*sandbox.CommandResult{codexTurn(10, 5), codexTurn(30, 3)}, false, []string{"15", ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, &sandboxmock.Runtime{Results: tt.runs}, func(c *Config) { c.Profiles = []string{"openai_codex"} })
			c, err := h.svc.Create(t.Context(), alice, "openai_codex", "t")
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range tt.total {
				h.send(alice, c.ID, "go", fmt.Sprintf("m%d", i))
				h.settle(c.ID)
				m := lastEvent(h.history(c.ID)).Meta
				if m["total_tokens"] != want || (m["input_tokens"] == "") != (want == "") || (m["output_tokens"] == "") != (want == "") {
					t.Errorf("turn %d: %v, want a total of %q", i+1, m, want)
				}
				for k, v := range m {
					if strings.Contains(v, codexThread) {
						t.Errorf("%s holds the CLI's session ID", k)
					}
				}
				if tt.drop {
					h.st.mu.Lock()
					for _, e := range h.st.events[c.ID] {
						for k := range e.Meta {
							if strings.HasPrefix(k, "session_") {
								delete(e.Meta, k)
							}
						}
					}
					h.st.mu.Unlock()
				}
			}
		})
	}
}
