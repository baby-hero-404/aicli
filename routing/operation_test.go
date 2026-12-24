package routing

import "testing"

func TestOperationNeeds(t *testing.T) {
	for _, tt := range []struct {
		op   Operation
		want Features
		kind Kind
	}{
		{OpAsk, Features{Text: true}, ""},
		{OpJob, Features{Agent: true, Stream: true}, ""},
		{OpChat, Features{Agent: true, Stream: true, Resume: true}, ""},
		{"", Features{}, KindInvalidRequest},
		{"Ask", Features{}, KindInvalidRequest},
	} {
		got, err := tt.op.Needs()
		if got != tt.want || KindOf(err) != tt.kind && !(tt.kind == "" && err == nil) {
			t.Errorf("%q needs %+v, %v", tt.op, got, err)
		}
	}
	if len(Operations()) != 3 {
		t.Errorf("operations = %v", Operations())
	}
}
