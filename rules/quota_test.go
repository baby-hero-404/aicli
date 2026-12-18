package rules

import (
	"testing"
	"time"
)

func TestGenericQuotaExceeded(t *testing.T) {
	cases := []struct {
		combined string
		want     bool
	}{
		{"please try again later", true},
		{"Rate Limit hit", true},
		{"monthly quota used", true},
		{"panic: nil pointer dereference", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := GenericQuotaExceeded(tc.combined); got != tc.want {
			t.Errorf("GenericQuotaExceeded(%q) = %v, want %v", tc.combined, got, tc.want)
		}
	}
}

func TestParseResetDuration(t *testing.T) {
	tests := []struct {
		name    string
		h, m, s string
		want    time.Duration
	}{
		{"full", "17", "40", "33", 17*time.Hour + 40*time.Minute + 33*time.Second},
		{"minutes only", "", "5", "", 5 * time.Minute},
		{"none", "", "", "", 0},
		{"overflow degrades to zero", "99999999999999999999", "1", "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseResetDuration(tt.h, tt.m, tt.s); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResetInDuration(t *testing.T) {
	if got := ResetInDuration(`{"error":"Individual quota reached. Resets in 17h40m33s."}`); got != 17*time.Hour+40*time.Minute+33*time.Second {
		t.Errorf("got %v", got)
	}
	if got := ResetInDuration("quota reached"); got != 0 {
		t.Errorf("no phrase: got %v", got)
	}
}

func TestResetAtDuration(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	if got := ResetAtDuration("limit · Resets 12:10pm (UTC)", now); got != 2*time.Hour+10*time.Minute {
		t.Errorf("later today: got %v", got)
	}
	if got := ResetAtDuration("limit · Resets 9:00am (UTC)", now); got != 23*time.Hour {
		t.Errorf("already passed rolls to tomorrow: got %v", got)
	}
	if got := ResetAtDuration("limit · resets 7:10pm", now); got != 0 {
		t.Errorf("unparsable zone degrades to 0: got %v", got)
	}
}
