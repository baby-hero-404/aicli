package account

import (
	"errors"
	"testing"
)

// S2.3: use and management rights.
func TestSubject_Rights(t *testing.T) {
	priv := Account{Owner: "alice", Scope: ScopePrivate}
	group := Account{Owner: "alice", Scope: ScopeGroup, Groups: []string{"backend"}}
	global := Account{Owner: "", Scope: ""}
	tests := []struct {
		name        string
		s           Subject
		acc         Account
		use, manage bool
		tier        int
	}{
		{"owner private", Subject{UserID: "alice"}, priv, true, true, 0},
		{"other private", Subject{UserID: "bob"}, priv, false, false, 0},
		{"admin private", Subject{UserID: "root", IsAdmin: true}, priv, false, true, 0},
		{"empty user never owns", Subject{}, Account{Scope: ScopePrivate}, false, false, 0},
		{"group member", Subject{UserID: "bob", Groups: []string{"backend"}}, group, true, false, 1},
		{"not a member", Subject{UserID: "bob", Groups: []string{"web"}}, group, false, false, 1},
		{"legacy global", Subject{UserID: "bob"}, global, true, false, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.CanUse(tc.acc); got != tc.use {
				t.Errorf("CanUse = %v, want %v", got, tc.use)
			}
			if got := tc.s.CanManage(tc.acc); got != tc.manage {
				t.Errorf("CanManage = %v, want %v", got, tc.manage)
			}
			if got := tc.s.Tier(tc.acc); got != tc.tier {
				t.Errorf("Tier = %d, want %d", got, tc.tier)
			}
		})
	}
}

// S2.4: who may set which access.
func TestPolicy_CheckChange(t *testing.T) {
	alice := Subject{UserID: "alice", Groups: []string{"backend"}}
	mine := Account{Owner: "alice", Scope: ScopePrivate}
	bobs := Account{Owner: "bob", Scope: ScopePrivate}
	tests := []struct {
		name    string
		p       Policy
		s       Subject
		cur     *Account
		next    Account
		allowed bool
	}{
		{"user creates private", Policy{}, alice, nil, mine, true},
		{"user creates for someone else", Policy{}, alice, nil, bobs, false},
		{"user publishes without policy", Policy{}, alice, &mine, Account{Owner: "alice", Scope: ScopeGlobal}, false},
		{"user publishes with policy", Policy{AllowUserPublish: true}, alice, &mine, Account{Owner: "alice", Scope: ScopeGlobal}, true},
		{"user shares to own group", Policy{AllowUserPublish: true}, alice, &mine, Account{Owner: "alice", Scope: ScopeGroup, Groups: []string{"backend"}}, true},
		{"user shares to foreign group", Policy{AllowUserPublish: true}, alice, &mine, Account{Owner: "alice", Scope: ScopeGroup, Groups: []string{"web"}}, false},
		{"user changes another's account", Policy{AllowUserPublish: true}, alice, &bobs, Account{Owner: "alice", Scope: ScopePrivate}, false},
		{"user gives away own account", Policy{}, alice, &mine, Account{Owner: "bob", Scope: ScopePrivate}, false},
		{"no user", Policy{}, Subject{}, nil, Account{Scope: ScopeGlobal}, false},
		{"admin anything", Policy{}, Subject{UserID: "root", IsAdmin: true}, &bobs, Account{Scope: ScopeGlobal}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.p.CheckChange(tc.s, tc.cur, tc.next)
			if tc.allowed && err != nil {
				t.Errorf("err = %v, want allowed", err)
			}
			if !tc.allowed && !errors.Is(err, ErrForbidden) {
				t.Errorf("err = %v, want ErrForbidden", err)
			}
		})
	}
}
