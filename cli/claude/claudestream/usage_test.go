package claudestream

import "testing"

// Claude reports cached prompt tokens apart from input_tokens. They are input all the same, and the
// other CLIs count them as input.
func TestDecode_InputTokensIncludeTheCache(t *testing.T) {
	tests := []struct {
		name, usage, input, total string
	}{
		{"cached", `{"input_tokens":2,"cache_creation_input_tokens":6170,"cache_read_input_tokens":9498,"output_tokens":4}`, "15670", "15674"},
		{"no cache fields", `{"input_tokens":10,"output_tokens":5}`, "10", "15"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var d Decoder
			evs, err := d.Decode([]byte(`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s","usage":` + tt.usage + `}`))
			if err != nil {
				t.Fatal(err)
			}
			last := evs[len(evs)-1]
			if got := last.Meta["input_tokens"]; got != tt.input {
				t.Errorf("input_tokens = %s, want %s", got, tt.input)
			}
			if got := last.Meta["total_tokens"]; got != tt.total {
				t.Errorf("total_tokens = %s, want %s", got, tt.total)
			}
		})
	}
}
