package rules

import (
	"strings"
	"testing"
)

func TestGenericAuthInvalid(t *testing.T) {
	cases := []struct {
		name   string
		window string
		want   bool
	}{
		{"bare 401", "request failed: 401 unauthorized", true},
		{"authentication required", "authentication required", true},
		{"revoked token", "OAuth access token has been revoked", true},
		{"no match", "panic: nil pointer dereference", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := GenericAuthInvalid(tc.window); got != tc.want {
				t.Errorf("GenericAuthInvalid(%q) = %v, want %v", tc.window, got, tc.want)
			}
		})
	}
}

func TestTailWindow(t *testing.T) {
	long := strings.Repeat("x", 5000) + "END"
	if got := TailWindow(long, AuthInvalidTailWindowBytes); len(got) != AuthInvalidTailWindowBytes || !strings.HasSuffix(got, "END") {
		t.Errorf("TailWindow kept %d bytes ending %q", len(got), got[len(got)-3:])
	}
	if got := TailWindow("short", AuthInvalidTailWindowBytes); got != "short" {
		t.Errorf("short input changed: %q", got)
	}
}
