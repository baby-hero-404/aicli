package codexstream

import (
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Since 0.180.0 codex names calls that have no item type of their own in a "tool_call" item. Most of them
// are only reported once they are over. Recorded against a stand-in model server that asked for 19 tools.
func TestDecode_ToolCallItems(t *testing.T) {
	used, ended := map[string]int{}, map[string]int{}
	for _, e := range decodeFile(t, "standin-0.180.0-toolcalls.jsonl") {
		switch e.Kind {
		case stream.KindToolUse:
			used[e.Tool.Name]++
		case stream.KindToolResult:
			ended[e.Tool.Name]++
			if used[e.Tool.Name] != ended[e.Tool.Name] {
				t.Errorf("%s ended without a start", e.Tool.Name)
			}
		}
	}
	tests := []struct {
		name        string
		used, ended int
	}{
		{"exec", 0, 0},        // the command that ran inside it is reported instead
		{"spawn_agent", 1, 1}, // completed only
		{"apply_patch", 1, 0}, // started only: aborted
		{"shell", 2, 2},       // one tool_call and one command_execution
	}
	for _, tt := range tests {
		if used[tt.name] != tt.used || ended[tt.name] != tt.ended {
			t.Errorf("%s: %d started and %d ended, want %d and %d", tt.name, used[tt.name], ended[tt.name], tt.used, tt.ended)
		}
	}
}

// In an ordinary run a "tool_call" item encloses the command it runs: that is one use, not two.
func TestDecode_ToolCallAroundACommand(t *testing.T) {
	const (
		start   = `{"type":"item.started","item":{"id":"w1","type":"tool_call","tool":"exec"}}`
		end     = `{"type":"item.completed","item":{"id":"w1","type":"tool_call","tool":"exec"}}`
		start2  = `{"type":"item.started","item":{"id":"w2","type":"tool_call","tool":"wait"}}`
		end2    = `{"type":"item.completed","item":{"id":"w2","type":"tool_call","tool":"wait"}}`
		command = `{"type":"item.started","item":{"id":"c1","type":"command_execution","command":"ls"}}`
		ran     = `{"type":"item.completed","item":{"id":"c1","type":"command_execution","exit_code":0}}`
		failed  = `{"type":"turn.failed","error":{"message":"x"}}`
	)
	tests := []struct {
		name  string
		lines []string
		want  string
	}{
		{"one command", []string{start, command, ran, end}, "use shell,result shell"},
		{"two commands", []string{start, command, ran, command, ran, end}, "use shell,result shell,use shell,result shell"},
		{"nothing inside", []string{start, end}, "use exec,result exec"},
		{"another call beside it", []string{start, start2, command, ran, end, end2}, "use shell,result shell,use wait,result wait"},
		{"never ended", []string{start, failed}, "use exec,turn.failed "},
		{"enclosing call never ended", []string{start, command, failed}, "use shell,turn.failed "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var d Decoder
			var got []string
			for _, l := range tt.lines {
				evs, err := d.Decode([]byte(l))
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range evs {
					name := ""
					if e.Tool != nil {
						name = e.Tool.Name
					}
					got = append(got, strings.TrimPrefix(string(e.Kind), "tool.")+" "+name)
				}
			}
			if s := strings.Join(got, ","); s != tt.want {
				t.Errorf("events = %s, want %s", s, tt.want)
			}
		})
	}
}

func TestDecode_ToolCallWithoutAName(t *testing.T) {
	var d Decoder
	evs, err := d.Decode([]byte(`{"type":"item.completed","item":{"id":"item_1","type":"tool_call"}}`))
	if err != nil || len(evs) != 2 || evs[0].Tool.Name != "tool_call" {
		t.Errorf("events = %+v, err = %v", evs, err)
	}
}
