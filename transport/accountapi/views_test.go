package accountapi

import (
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
)

func TestState(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		want string
		acc  account.Account
	}{
		{StateOK, account.Account{MaxConcurrent: 1}},
		{StateBusy, account.Account{MaxConcurrent: 1, ActiveLeases: 1}},
		{StateCooldown, account.Account{CooldownUntil: now.Add(time.Minute)}},
		{StateUncertain, account.Account{Uncertain: true, CooldownUntil: now.Add(time.Minute)}},
		{StateAuthInvalid, account.Account{AuthInvalid: true, Uncertain: true}},
		{StateDisabled, account.Account{Disabled: true, Uncertain: true}},
		{StateCorrupt, account.Account{Corrupt: true}},
	}
	for _, tt := range tests {
		if got := state(tt.acc, now); got != tt.want {
			t.Errorf("state(%+v) = %q, want %q", tt.acc, got, tt.want)
		}
	}
}
