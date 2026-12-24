package profileset

import (
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/profile"
)

// Two CLIs that declare the same ref must not end with one of them silently in place of the other: a
// tool-free profile could turn into one with tools.
func TestMerge(t *testing.T) {
	a := map[string]profile.Profile{"one": {CLI: "a"}, "both": {CLI: "a", NoTools: true}}
	b := map[string]profile.Profile{"two": {CLI: "b"}}
	dup := map[string]profile.Profile{"both": {CLI: "c"}}
	tests := []struct {
		name    string
		groups  []map[string]profile.Profile
		want    int
		wantErr string
	}{
		{"distinct", []map[string]profile.Profile{a, b}, 3, ""},
		{"none", nil, 0, ""},
		{"duplicate", []map[string]profile.Profile{a, b, dup}, 0, `"both"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := merge(tt.groups...)
			if len(got) != tt.want {
				t.Errorf("%d profiles, want %d", len(got), tt.want)
			}
			if (err != nil) != (tt.wantErr != "") || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want one with %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoad_BuiltinSetHasNoDuplicate(t *testing.T) {
	ps, err := Load()
	if err != nil || len(ps) == 0 || len(ps) != len(List()) {
		t.Errorf("Load = %d profiles, %v; List = %d", len(ps), err, len(List()))
	}
}
