// Package storetest holds the scenarios every account.Store implementation must pass.
//
//	func TestStore(t *testing.T) {
//		storetest.Run(t, func(t *testing.T, now func() time.Time) account.Store { return mine.New(now) })
//	}
package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Factory returns a new, empty store that reads time from now.
type Factory func(t *testing.T, now func() time.Time) account.Store

// Clock is a manually advanced clock.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock returns a clock at a fixed instant.
func NewClock() *Clock { return &Clock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)} }

// Now returns the current time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

const provider = "cli:codex"

func fileCreds(content string) *account.Credentials {
	return &account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte(content)}}
}

func keyCreds(key string) *account.Credentials {
	return &account.Credentials{Env: map[string]string{"CODEX_API_KEY": key}}
}

type fixture struct {
	t     *testing.T
	s     account.Store
	clock *Clock
	ctx   context.Context
}

func (f *fixture) put(id string, mutate func(*account.Account), creds *account.Credentials) uint64 {
	f.t.Helper()
	acc := account.Account{ID: id, Provider: provider, Profile: "some_profile"}
	if mutate != nil {
		mutate(&acc)
	}
	rev, err := f.s.Put(f.ctx, acc, creds, account.PutCreate)
	if err != nil {
		f.t.Fatalf("Put %s: %v", id, err)
	}
	return rev
}

func (f *fixture) acquire(req account.AcquireRequest) (*account.Lease, error) {
	if req.Provider == "" {
		req.Provider = provider
	}
	return f.s.Acquire(f.ctx, req)
}

func (f *fixture) mustAcquire(req account.AcquireRequest) *account.Lease {
	f.t.Helper()
	l, err := f.acquire(req)
	if err != nil {
		f.t.Fatalf("Acquire: %v", err)
	}
	return l
}

func (f *fixture) noAccount(req account.AcquireRequest) *account.NoAccountError {
	f.t.Helper()
	_, err := f.acquire(req)
	var na *account.NoAccountError
	if !errors.As(err, &na) {
		f.t.Fatalf("Acquire err = %v, want *NoAccountError", err)
	}
	return na
}

func (f *fixture) get(id string) account.Account {
	f.t.Helper()
	a, _, err := f.s.Get(f.ctx, id)
	if err != nil {
		f.t.Fatalf("Get %s: %v", id, err)
	}
	return a
}

// Run runs every scenario against stores made by newStore.
func Run(t *testing.T, newStore Factory) {
	scenarios := []struct {
		name string
		fn   func(*testing.T, *fixture)
	}{
		{"create, get, exists and not found", createGet},
		{"put validation", putValidation},
		{"MaxConcurrent is normalized for file credentials", maxConcurrent},
		{"PutUpdate checks the revision and keeps the credentials", putUpdate},
		{"PutReplace swaps credentials and clears AuthInvalid", putReplace},
		{"list filters and orders", listing},
		{"acquire ranks by priority then least recently selected", ranking},
		{"a file account gives one lease at a time", fileExclusive},
		{"an expired lease frees an API-key account", leaseExpiry},
		{"an expired lease makes login files uncertain until a new sign-in", fileLeaseExpiry},
		{"the holder of an expired lease on login files can still account for them", lateHolder},
		{"a new login starts a generation that old leases cannot touch", generations},
		{"an old lease expiring does not make a new login uncertain", oldLeaseExpiry},
		{"renew extends a lease and fails once it is gone", renew},
		{"model match and model cooldown", modelMatch},
		{"NoAccountError classification", classification},
		{"revision stays put for API-key leases", revisionStable},
		{"SaveCredentials checks lease and revision", saveCredentials},
		{"release records quota cooldowns", releaseQuota},
		{"models that share a limit rest together", groupQuota},
		{"release records the quota state, and only a new login clears it", quotaState},
		{"a request among logins gets no other", among},
		{"a lease to inspect leaves the selection alone", inspect},
		{"release quarantines only a confirmed failure of the current revision", releaseQuarantine},
		{"a recovery accounts for the crashed run, checks, and ends the uncertainty", recovery},
		{"a recovery cannot skip a step", recoveryOrder},
		{"only one recovery at a time, where the run was", recoveryClaim},
		{"a recovery that dies can be repeated", recoveryCrash},
		{"a new login overtakes a recovery", recoveryOvertaken},
		{"a release that cannot vouch for login files makes them uncertain", releaseUncertain},
		{"release with an unknown lease fails", releaseUnknown},
		{"remove", remove},
		{"concurrent acquire of one file account", concurrentAcquire},
		{"returned values are copies", copies},
		{"access metadata round trip and validation", accessMetadata},
		{"a subject sees only the accounts it may use", subjectVisibility},
		{"tiered and flat routing, preference", routing},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			clock := NewClock()
			sc.fn(t, &fixture{t: t, s: newStore(t, clock.Now), clock: clock, ctx: context.Background()})
		})
	}
}

func createGet(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("one"))
	acc, creds, err := f.s.Get(f.ctx, "a")
	if err != nil || acc.Revision != 1 || string(creds.Files[".codex/auth.json"]) != "one" || acc.Provider != provider {
		t.Fatalf("Get = %+v, %+v, %v", acc, creds, err)
	}
	both := fileCreds("one")
	both.Env = keyCreds("k").Env
	f.put("key", nil, keyCreds("k"))
	f.put("both", nil, both)
	list, err := f.s.List(f.ctx, account.Filter{})
	if err != nil || len(list) != 3 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	for _, x := range append(list, f.get("a"), f.get("key"), f.get("both")) {
		if x.FileLogin != (x.ID == "a") {
			t.Errorf("FileLogin of %q = %v", x.ID, x.FileLogin)
		}
	}
	if _, err := f.s.Put(f.ctx, account.Account{ID: "a", Provider: provider}, fileCreds("two"), account.PutCreate); !errors.Is(err, account.ErrExists) {
		t.Errorf("duplicate create err = %v, want ErrExists", err)
	}
	if _, _, err := f.s.Get(f.ctx, "nope"); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("Get unknown err = %v", err)
	}
	for _, mode := range []account.PutMode{account.PutReplace, account.PutUpdate} {
		if _, err := f.s.Put(f.ctx, account.Account{ID: "nope", Provider: provider}, fileCreds("x"), mode); !errors.Is(err, account.ErrNotFound) && !errors.Is(err, account.ErrInvalidAccount) {
			t.Errorf("mode %d on unknown id err = %v", mode, err)
		}
	}
}

func putValidation(t *testing.T, f *fixture) {
	tests := []struct {
		name  string
		acc   account.Account
		creds *account.Credentials
	}{
		{"empty id", account.Account{Provider: provider}, fileCreds("x")},
		{"id with a slash", account.Account{ID: "a/b", Provider: provider}, fileCreds("x")},
		{"id that is a path step", account.Account{ID: "..", Provider: provider}, fileCreds("x")},
		{"no provider", account.Account{ID: "a"}, fileCreds("x")},
		{"no credentials", account.Account{ID: "a", Provider: provider}, nil},
		{"empty credentials", account.Account{ID: "a", Provider: provider}, &account.Credentials{}},
		{"negative MaxConcurrent", account.Account{ID: "a", Provider: provider, MaxConcurrent: -1}, keyCreds("k")},
	}
	for _, tt := range tests {
		if _, err := f.s.Put(f.ctx, tt.acc, tt.creds, account.PutCreate); !errors.Is(err, account.ErrInvalidAccount) {
			t.Errorf("%s: err = %v, want ErrInvalidAccount", tt.name, err)
		}
	}
	f.put("ok", nil, keyCreds("k"))
	if _, err := f.s.Put(f.ctx, account.Account{ID: "ok", Provider: provider, Revision: 1}, keyCreds("k"), account.PutUpdate); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("PutUpdate with credentials err = %v, want ErrInvalidAccount", err)
	}
	if _, err := f.s.Put(f.ctx, account.Account{ID: "ok", Provider: provider}, nil, account.PutReplace); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("PutReplace without credentials err = %v, want ErrInvalidAccount", err)
	}
}

func maxConcurrent(t *testing.T, f *fixture) {
	f.put("file", nil, fileCreds("x"))
	f.put("key", nil, keyCreds("k"))
	f.put("key3", func(a *account.Account) { a.MaxConcurrent = 3 }, keyCreds("k"))
	if got := f.get("file").MaxConcurrent; got != 1 {
		t.Errorf("file account MaxConcurrent = %d, want 1", got)
	}
	if got := f.get("key").MaxConcurrent; got != 0 {
		t.Errorf("key account MaxConcurrent = %d, want 0 (unlimited)", got)
	}
	if got := f.get("key3").MaxConcurrent; got != 3 {
		t.Errorf("key account MaxConcurrent = %d, want 3", got)
	}
	if _, err := f.s.Put(f.ctx, account.Account{ID: "bad", Provider: provider, MaxConcurrent: 2}, fileCreds("x"), account.PutCreate); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("two leases on a file account err = %v, want ErrInvalidAccount", err)
	}
	// An update cannot raise the limit of a file account either.
	acc := f.get("file")
	acc.MaxConcurrent = 2
	if _, err := f.s.Put(f.ctx, acc, nil, account.PutUpdate); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("update to 2 leases err = %v, want ErrInvalidAccount", err)
	}
}

func putUpdate(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("secret-one"))
	acc := f.get("a")
	acc.Priority, acc.Models = 7, []string{"m1"}
	rev, err := f.s.Put(f.ctx, acc, nil, account.PutUpdate)
	if err != nil || rev != 2 {
		t.Fatalf("update = %d, %v", rev, err)
	}
	if _, err := f.s.Put(f.ctx, acc, nil, account.PutUpdate); !errors.Is(err, account.ErrRevisionConflict) {
		t.Errorf("stale update err = %v, want ErrRevisionConflict", err)
	}
	got, creds, _ := f.s.Get(f.ctx, "a")
	if got.Priority != 7 || len(got.Models) != 1 || string(creds.Files[".codex/auth.json"]) != "secret-one" {
		t.Errorf("after update: %+v %+v", got, creds)
	}
}

func putReplace(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("old"))
	l := f.mustAcquire(account.AcquireRequest{})
	if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{AuthInvalidConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	if !f.get("a").AuthInvalid {
		t.Fatal("not quarantined")
	}
	acc := f.get("a")
	rev, err := f.s.Put(f.ctx, acc, fileCreds("new"), account.PutReplace)
	if err != nil {
		t.Fatal(err)
	}
	got, creds, _ := f.s.Get(f.ctx, "a")
	if got.AuthInvalid || got.Revision != rev || string(creds.Files[".codex/auth.json"]) != "new" {
		t.Errorf("after replace: %+v %+v", got, creds)
	}
	f.mustAcquire(account.AcquireRequest{})
}

func listing(t *testing.T, f *fixture) {
	f.put("b", nil, keyCreds("k"))
	f.put("a", nil, keyCreds("k"))
	f.put("off", func(a *account.Account) { a.Disabled = true }, keyCreds("k"))
	f.put("other", func(a *account.Account) { a.Provider = "cli:claude" }, keyCreds("k"))
	ids := func(filter account.Filter) []string {
		accs, err := f.s.List(f.ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range accs {
			out = append(out, a.ID)
		}
		return out
	}
	eq := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("List = %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("List = %v, want %v", got, want)
			}
		}
	}
	eq(ids(account.Filter{}), "a", "b", "other")
	eq(ids(account.Filter{IncludeDisabled: true}), "a", "b", "off", "other")
	eq(ids(account.Filter{Provider: provider}), "a", "b")
	f.mustAcquire(account.AcquireRequest{AccountID: "a"})
	accs, _ := f.s.List(f.ctx, account.Filter{})
	if accs[0].ID != "a" || accs[0].ActiveLeases != 1 {
		t.Errorf("ActiveLeases = %+v", accs[0])
	}
}

func ranking(t *testing.T, f *fixture) {
	f.put("low", func(a *account.Account) { a.Priority = 5 }, keyCreds("k"))
	f.put("first", func(a *account.Account) { a.Priority = 1 }, keyCreds("k"))
	f.put("second", func(a *account.Account) { a.Priority = 1 }, keyCreds("k"))
	var got []string
	for range 4 {
		f.clock.Advance(time.Second)
		l := f.mustAcquire(account.AcquireRequest{})
		got = append(got, l.Account.ID)
	}
	want := []string{"first", "second", "first", "second"} // round robin inside the best priority
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	f.put("late", func(a *account.Account) { a.Priority = 1 }, keyCreds("k"))
	if l := f.mustAcquire(account.AcquireRequest{}); l.Account.ID != "late" {
		t.Errorf("a never-selected account must go first, got %s", l.Account.ID)
	}
}

func fileExclusive(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("x"))
	l := f.mustAcquire(account.AcquireRequest{})
	if na := f.noAccount(account.AcquireRequest{}); !na.Busy {
		t.Errorf("second lease: %+v, want Busy", na)
	}
	if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{Success: true}); err != nil {
		t.Fatal(err)
	}
	f.mustAcquire(account.AcquireRequest{})
}

func leaseExpiry(t *testing.T, f *fixture) {
	f.put("k", func(a *account.Account) { a.MaxConcurrent = 1 }, keyCreds("k"))
	l := f.mustAcquire(account.AcquireRequest{LeaseTTL: time.Minute})
	f.clock.Advance(59 * time.Second)
	if na := f.noAccount(account.AcquireRequest{}); !na.Busy {
		t.Fatalf("lease still live: %+v", na)
	}
	f.clock.Advance(2 * time.Second)
	l2 := f.mustAcquire(account.AcquireRequest{})
	if l2.ID == l.ID {
		t.Error("lease ID reused")
	}
	f.leaseIsLost("k", l)
}

// leaseIsLost checks that l can do nothing any more.
func (f *fixture) leaseIsLost(id string, l *account.Lease) {
	f.t.Helper()
	rev := f.get(id).Revision
	if _, err := f.s.Renew(f.ctx, id, l.ID, time.Minute); !errors.Is(err, account.ErrLeaseLost) {
		f.t.Errorf("renew err = %v, want ErrLeaseLost", err)
	}
	if _, err := f.s.SaveCredentials(f.ctx, id, l.ID, rev, *fileCreds("stolen")); !errors.Is(err, account.ErrLeaseLost) {
		f.t.Errorf("save err = %v, want ErrLeaseLost", err)
	}
	if err := f.s.Release(f.ctx, id, l.ID, rev, "", account.Outcome{Success: true}); !errors.Is(err, account.ErrLeaseLost) {
		f.t.Errorf("release err = %v, want ErrLeaseLost", err)
	}
}

func (f *fixture) replace(id string, creds *account.Credentials) error {
	_, err := f.s.Put(f.ctx, account.Account{ID: id, Provider: provider}, creds, account.PutReplace)
	return err
}

// isUncertain checks that the account is reported as such and never leased.
func (f *fixture) isUncertain(id string) {
	f.t.Helper()
	if got := f.get(id); !got.Uncertain || got.ActiveLeases != 0 {
		f.t.Errorf("account = %+v, want uncertain without a live lease", got)
	}
	list, err := f.s.List(f.ctx, account.Filter{})
	if err != nil || len(list) == 0 || !list[0].Uncertain {
		f.t.Errorf("List = %+v, %v", list, err)
	}
	for _, req := range []account.AcquireRequest{{}, {AccountID: id}} {
		if na := f.noAccount(req); na.Busy || na.Kind != account.KindUncertain {
			f.t.Errorf("Acquire(%+v) = %+v, want uncertain", req, na)
		}
	}
}

func fileLeaseExpiry(t *testing.T, f *fixture) {
	rev := f.put("a", nil, fileCreds("x"))
	l := f.mustAcquire(account.AcquireRequest{LeaseTTL: time.Minute})
	if f.get("a").Uncertain {
		t.Error("uncertain while the lease is live")
	}
	f.clock.Advance(time.Minute)
	f.isUncertain("a")
	f.clock.Advance(1000 * time.Hour)
	f.isUncertain("a")

	// Nothing but a new login ends it.
	if _, err := f.s.Put(f.ctx, account.Account{ID: "a", Provider: provider, Revision: rev}, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	f.isUncertain("a")
	if err := f.replace("a", fileCreds("x")); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("storing the same files again: err = %v, want ErrInvalidAccount", err)
	}
	f.isUncertain("a")

	// Other accounts are used meanwhile, and one that is cooling down is the better answer.
	f.put("b", nil, keyCreds("k"))
	lb := f.mustAcquire(account.AcquireRequest{})
	if lb.Account.ID != "b" {
		t.Errorf("leased %s", lb.Account.ID)
	}
	_ = f.s.Release(f.ctx, "b", lb.ID, lb.Account.Revision, "", account.Outcome{QuotaExceeded: true})
	if na := f.noAccount(account.AcquireRequest{}); na.Kind != account.KindQuota {
		t.Errorf("Acquire = %+v, want quota", na)
	}

	if err := f.replace("a", fileCreds("signed in again")); err != nil {
		t.Fatal(err)
	}
	f.leaseIsLost("a", l)
	if got := f.mustAcquire(account.AcquireRequest{AccountID: "a"}); string(got.Creds.Files[".codex/auth.json"]) != "signed in again" {
		t.Errorf("leased %q", got.Creds.Files)
	}
}

func lateHolder(t *testing.T, f *fixture) {
	rev := f.put("a", nil, fileCreds("x"))
	l := f.mustAcquire(account.AcquireRequest{LeaseTTL: time.Minute})
	f.clock.Advance(time.Hour) // a suspended machine
	if _, err := f.s.Renew(f.ctx, "a", l.ID, time.Minute); err != nil {
		t.Fatalf("renew by the holder: %v", err)
	}
	if na := f.noAccount(account.AcquireRequest{}); !na.Busy {
		t.Errorf("Acquire = %+v, want busy", na)
	}
	f.clock.Advance(time.Hour)
	rev, err := f.s.SaveCredentials(f.ctx, "a", l.ID, rev, *fileCreds("refreshed"))
	if err != nil {
		t.Fatalf("save by the holder: %v", err)
	}
	f.isUncertain("a")
	if err := f.s.Release(f.ctx, "a", l.ID, rev, "", account.Outcome{Success: true}); err != nil {
		t.Fatalf("release by the holder: %v", err)
	}
	if got := f.mustAcquire(account.AcquireRequest{}); string(got.Creds.Files[".codex/auth.json"]) != "refreshed" {
		t.Errorf("leased %q", got.Creds.Files)
	}
}

func generations(t *testing.T, f *fixture) {
	rev := f.put("a", nil, fileCreds("one"))
	first := f.get("a").Generation
	if first == "" {
		t.Fatal("no generation")
	}
	old := f.mustAcquire(account.AcquireRequest{LeaseTTL: time.Minute})
	rev, err := f.s.SaveCredentials(f.ctx, "a", old.ID, rev, *fileCreds("refreshed"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Put(f.ctx, account.Account{ID: "a", Provider: provider, Revision: rev, Generation: "forged"}, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	if got := f.get("a").Generation; got != first || old.Account.Generation != first {
		t.Errorf("generation = %q (lease %q) after a refresh and an update, want %q", got, old.Account.Generation, first)
	}
	if err := f.replace("a", fileCreds("refreshed")); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("replacing a lent login by itself: err = %v, want ErrInvalidAccount", err)
	}
	if err := f.replace("a", fileCreds("two")); err != nil {
		t.Fatal(err)
	}
	now := f.get("a")
	if now.Generation == "" || now.Generation == first {
		t.Errorf("generation = %q after a new login, was %q", now.Generation, first)
	}
	// Whatever a run on the old login reports, the new one is untouched.
	out := account.Outcome{QuotaExceeded: true, AuthInvalidConfirmed: true, CredentialWriteBackFailed: true, Uncertain: true}
	if err := f.s.Release(f.ctx, "a", old.ID, now.Revision, "", out); err != nil {
		t.Fatal(err)
	}
	if got := f.get("a"); got.AuthInvalid || got.Uncertain || got.ActiveLeases != 0 || !got.CooldownUntil.IsZero() || got.Revision != now.Revision {
		t.Errorf("a release on the old login changed the new one: %+v", got)
	}
	if err := f.s.Remove(f.ctx, "a", false); err != nil {
		t.Fatal(err)
	}
	f.put("a", nil, fileCreds("three"))
	if got := f.get("a").Generation; got == "" || got == now.Generation {
		t.Errorf("a recreated account kept its generation %q", got)
	}
}

// A run on a login that is replaced and then dies must not make the new login uncertain.
func oldLeaseExpiry(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("one"))
	f.mustAcquire(account.AcquireRequest{LeaseTTL: time.Minute})
	if err := f.replace("a", fileCreds("two")); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour)
	if f.get("a").Uncertain {
		t.Error("the new login is uncertain")
	}
	f.mustAcquire(account.AcquireRequest{})
}

func renew(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("x"))
	l := f.mustAcquire(account.AcquireRequest{LeaseTTL: time.Minute})
	f.clock.Advance(50 * time.Second)
	exp, err := f.s.Renew(f.ctx, "a", l.ID, time.Minute)
	if err != nil || !exp.Equal(f.clock.Now().Add(time.Minute)) {
		t.Fatalf("Renew = %v, %v", exp, err)
	}
	f.clock.Advance(50 * time.Second)
	if na := f.noAccount(account.AcquireRequest{}); !na.Busy {
		t.Errorf("renewed lease expired early: %+v", na)
	}
	if _, err := f.s.Renew(f.ctx, "a", "nope", time.Minute); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("unknown lease err = %v", err)
	}
	if _, err := f.s.Renew(f.ctx, "missing", l.ID, time.Minute); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("unknown account err = %v", err)
	}
}

func modelMatch(t *testing.T, f *fixture) {
	f.put("any", func(a *account.Account) { a.Priority = 2 }, keyCreds("k"))
	f.put("m1only", func(a *account.Account) { a.Priority = 1; a.Models = []string{"m1"} }, keyCreds("k"))
	if l := f.mustAcquire(account.AcquireRequest{Model: "m1"}); l.Account.ID != "m1only" {
		t.Errorf("model m1 got %s", l.Account.ID)
	}
	if l := f.mustAcquire(account.AcquireRequest{Model: "m2"}); l.Account.ID != "any" {
		t.Errorf("model m2 got %s", l.Account.ID)
	}
	// No model named: every account matches.
	if l := f.mustAcquire(account.AcquireRequest{}); l.Account.ID != "m1only" {
		t.Errorf("no model got %s", l.Account.ID)
	}
	// A cooldown for one model leaves the others usable.
	l := f.mustAcquire(account.AcquireRequest{Model: "m1"})
	until := f.clock.Now().Add(time.Hour)
	if err := f.s.Release(f.ctx, "m1only", l.ID, l.Account.Revision, "m1", account.Outcome{QuotaExceeded: true, CooldownUntil: until}); err != nil {
		t.Fatal(err)
	}
	if l := f.mustAcquire(account.AcquireRequest{Model: "m1"}); l.Account.ID != "any" {
		t.Errorf("m1 cooling: got %s", l.Account.ID)
	}
	if l := f.mustAcquire(account.AcquireRequest{Model: "m3"}); l.Account.ID != "m1only" && l.Account.ID != "any" {
		t.Errorf("m3: got %s", l.Account.ID)
	}
}

func classification(t *testing.T, f *fixture) {
	req := account.AcquireRequest{}
	if na := f.noAccount(req); na.Busy || na.Kind != account.KindAuth {
		t.Errorf("empty store: %+v, want auth", na)
	}
	f.put("busy", nil, fileCreds("x"))
	f.put("cool", nil, keyCreds("k"))
	f.put("dead", nil, keyCreds("k"))
	f.put("off", func(a *account.Account) { a.Disabled = true }, keyCreds("k"))
	hold := f.mustAcquire(account.AcquireRequest{AccountID: "busy"})
	cl := f.mustAcquire(account.AcquireRequest{AccountID: "cool"})
	end := f.clock.Now().Add(10 * time.Minute)
	_ = f.s.Release(f.ctx, "cool", cl.ID, cl.Account.Revision, "", account.Outcome{QuotaExceeded: true, CooldownUntil: end})
	dl := f.mustAcquire(account.AcquireRequest{AccountID: "dead"})
	_ = f.s.Release(f.ctx, "dead", dl.ID, dl.Account.Revision, "", account.Outcome{AuthInvalidConfirmed: true})

	if na := f.noAccount(req); !na.Busy {
		t.Errorf("busy outranks cooling: %+v", na)
	}
	_ = f.s.Release(f.ctx, "busy", hold.ID, hold.Account.Revision, "", account.Outcome{Success: true})
	_ = f.s.Remove(f.ctx, "busy", true)
	if na := f.noAccount(req); na.Busy || na.Kind != account.KindQuota || !na.RetryAfter.Equal(end) {
		t.Errorf("cooling: %+v, want quota until %v", na, end)
	}
	f.clock.Advance(11 * time.Minute)
	f.mustAcquire(req) // the cooldown ended
	if _, err := f.acquire(account.AcquireRequest{AccountID: "unknown"}); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("pinned unknown account err = %v, want ErrNotFound", err)
	}
	if na := f.noAccount(account.AcquireRequest{Provider: "cli:other"}); na.Kind != account.KindAuth {
		t.Errorf("no account of the provider: %+v, want auth", na)
	}
}

func revisionStable(t *testing.T, f *fixture) {
	rev := f.put("k", func(a *account.Account) { a.MaxConcurrent = 0 }, keyCreds("k"))
	var leases []*account.Lease
	for range 3 {
		l := f.mustAcquire(account.AcquireRequest{})
		if l.Account.Revision != rev {
			t.Fatalf("lease revision = %d, want %d", l.Account.Revision, rev)
		}
		leases = append(leases, l)
	}
	if _, err := f.s.Renew(f.ctx, "k", leases[0].ID, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, l := range leases {
		out := account.Outcome{Success: true}
		if l == leases[1] {
			out = account.Outcome{QuotaExceeded: true}
		}
		if err := f.s.Release(f.ctx, "k", l.ID, rev, "", out); err != nil {
			t.Fatalf("release against the acquired revision: %v", err)
		}
	}
	if got := f.get("k").Revision; got != rev {
		t.Errorf("revision = %d after leases and a cooldown, want %d", got, rev)
	}
}

func saveCredentials(t *testing.T, f *fixture) {
	rev := f.put("a", nil, fileCreds("old"))
	l := f.mustAcquire(account.AcquireRequest{})
	newRev, err := f.s.SaveCredentials(f.ctx, "a", l.ID, rev, *fileCreds("new"))
	if err != nil || newRev != rev+1 {
		t.Fatalf("save = %d, %v", newRev, err)
	}
	if _, err := f.s.SaveCredentials(f.ctx, "a", l.ID, rev, *fileCreds("again")); !errors.Is(err, account.ErrRevisionConflict) {
		t.Errorf("stale save err = %v, want ErrRevisionConflict", err)
	}
	if _, err := f.s.SaveCredentials(f.ctx, "a", "wrong-lease", newRev, *fileCreds("x")); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("save with another lease err = %v, want ErrLeaseLost", err)
	}
	_, creds, _ := f.s.Get(f.ctx, "a")
	if string(creds.Files[".codex/auth.json"]) != "new" {
		t.Errorf("stored = %q", creds.Files[".codex/auth.json"])
	}
	if err := f.s.Release(f.ctx, "a", l.ID, newRev, "", account.Outcome{Success: true}); err != nil {
		t.Fatal(err)
	}
	if f.get("a").Revision != newRev {
		t.Error("a successful release changed the revision")
	}
}

func releaseQuota(t *testing.T, f *fixture) {
	f.put("a", nil, keyCreds("k"))
	l := f.mustAcquire(account.AcquireRequest{})
	now := f.clock.Now()
	if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{QuotaExceeded: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.get("a").CooldownUntil; !got.Equal(now.Add(account.DefaultCooldown)) {
		t.Errorf("default cooldown ends %v, want %v", got, now.Add(account.DefaultCooldown))
	}
	f.clock.Advance(account.DefaultCooldown)
	l = f.mustAcquire(account.AcquireRequest{})
	reset := f.clock.Now().Add(time.Hour)
	_ = f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{QuotaExceeded: true, CooldownUntil: reset})
	if got := f.get("a").CooldownUntil; !got.Equal(reset) {
		t.Errorf("reported cooldown ends %v, want %v", got, reset)
	}
	if f.get("a").Revision != 1 {
		t.Error("a cooldown changed the revision")
	}
}

func groupQuota(t *testing.T, f *fixture) {
	f.put("a", nil, keyCreds("k"))
	f.put("b", func(a *account.Account) { a.Disabled = true }, keyCreds("k"))
	ask := func(model, group string) account.AcquireRequest {
		return account.AcquireRequest{Model: model, QuotaGroup: group}
	}
	release := func(l *account.Lease, model string, out account.Outcome) {
		t.Helper()
		if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, model, out); err != nil {
			t.Fatal(err)
		}
	}
	rests := func(when string, req account.AcquireRequest, until time.Time) {
		t.Helper()
		if na := f.noAccount(req); na.Kind != account.KindQuota || !na.RetryAfter.Equal(until) {
			t.Errorf("%s: %+v, want quota until %v", when, na, until)
		}
	}
	runs := func(when string, req account.AcquireRequest) {
		t.Helper()
		if l, err := f.acquire(req); err != nil {
			t.Errorf("%s: %v", when, err)
		} else {
			release(l, req.Model, account.Outcome{Success: true})
		}
	}
	if g := f.get("a").GroupCooldowns; g != nil {
		t.Errorf("a new account has group cooldowns: %v", g)
	}

	until := f.clock.Now().Add(time.Hour)
	used := account.Outcome{QuotaExceeded: true, CooldownUntil: until, QuotaGroup: "g"}
	other := f.mustAcquire(ask("n1", "h"))
	release(f.mustAcquire(ask("m1", "g")), "m1", used)
	rests("the model that ran", ask("m1", "g"), until)
	rests("the same model without its group", ask("m1", ""), until)
	rests("another model of the group", ask("m2", "g"), until)
	runs("a model of no group", ask("m3", ""))
	runs("a model of another group", ask("n1", "h"))
	runs("no model", ask("", ""))
	if a := f.get("a"); !a.CooldownUntil.IsZero() || !a.GroupCooldowns["g"].Equal(until) || a.Revision != 1 {
		t.Errorf("account = %+v, want only the group and the model resting", a)
	}

	// An earlier end does not shorten the rest.
	release(other, "m9", account.Outcome{QuotaExceeded: true, CooldownUntil: until.Add(-time.Minute), QuotaGroup: "g"})
	rests("after an earlier end", ask("m2", "g"), until)

	// A returned account is a copy.
	f.get("a").GroupCooldowns["g"] = time.Time{}
	rests("after a change to a copy", ask("m2", "g"), until)

	// Limits overlap: the last one to end decides, for each model.
	long, whole := until.Add(time.Hour), until.Add(2*time.Hour)
	release(f.mustAcquire(ask("n2", "h")), "m3", account.Outcome{QuotaExceeded: true, CooldownUntil: long})
	rests("a model that rests longer than its group", ask("m3", "g"), long)
	f.clock.Advance(time.Hour)
	runs("the group's rest is over", ask("m2", "g"))
	rests("but not the model's own", ask("m3", "g"), long)
	release(f.mustAcquire(ask("", "")), "", account.Outcome{QuotaExceeded: true, CooldownUntil: whole})
	rests("the login's rest covers every group", ask("n1", "h"), whole)
	rests("and outlasts the model's", ask("m3", "g"), whole)
	f.clock.Advance(2 * time.Hour)
	runs("everything is over", ask("m3", "g"))

	// Clearing it ends it for the whole group.
	until = f.clock.Now().Add(time.Hour)
	used.CooldownUntil = until
	release(f.mustAcquire(ask("m1", "g")), "m1", used)
	a := f.get("a")
	a.ModelCooldowns, a.GroupCooldowns = nil, nil
	if _, err := f.s.Put(f.ctx, a, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	runs("cleared", ask("m1", "g"))

	// A run on the old login says nothing about the new one.
	l := f.mustAcquire(ask("m1", "g"))
	if _, err := f.s.Put(f.ctx, account.Account{ID: "a", Provider: l.Account.Provider, Profile: l.Account.Profile}, keyCreds("k2"), account.PutReplace); err != nil {
		t.Fatal(err)
	}
	release(l, "m1", used)
	runs("a new login", ask("m1", "g"))
}

func quotaState(t *testing.T, f *fixture) {
	f.put("a", func(a *account.Account) { a.Quota = &account.QuotaSnapshot{Status: "made up"} }, keyCreds("k"))
	if q := f.get("a").Quota; q != nil {
		t.Errorf("Put stored a quota state that no run reported: %+v", q)
	}
	reset := f.clock.Now().Add(time.Hour)
	window := func(used float64) account.QuotaWindow {
		return account.QuotaWindow{Status: "allowed", Utilization: &used, ResetsAt: reset}
	}
	release := func(q *account.QuotaSnapshot) {
		t.Helper()
		l := f.mustAcquire(account.AcquireRequest{})
		if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{Success: true, Quota: q}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when, status string, used map[string]float64) {
		t.Helper()
		q := f.get("a").Quota
		if q == nil || q.Status != status || len(q.Windows) != len(used) {
			t.Fatalf("%s: quota = %+v, want status %q and windows %v", when, q, status, used)
		}
		for name, u := range used {
			if w := q.Windows[name]; w.Utilization == nil || *w.Utilization != u || !w.ResetsAt.Equal(reset) {
				t.Errorf("%s: %s = %+v, want %v used", when, name, w, u)
			}
		}
	}

	release(&account.QuotaSnapshot{Status: "allowed_warning", Windows: map[string]account.QuotaWindow{"five_hour": window(0.8), "seven_day": window(0.3)}})
	want("first report", "allowed_warning", map[string]float64{"five_hour": 0.8, "seven_day": 0.3})
	release(nil)
	want("no report", "allowed_warning", map[string]float64{"five_hour": 0.8, "seven_day": 0.3})
	release(&account.QuotaSnapshot{Status: "allowed"})
	want("a report without windows", "allowed", map[string]float64{"five_hour": 0.8, "seven_day": 0.3})
	release(&account.QuotaSnapshot{Status: "allowed", Windows: map[string]account.QuotaWindow{"five_hour": window(0.9)}})
	want("a report of one window", "allowed", map[string]float64{"five_hour": 0.9, "seven_day": 0.3})

	got := f.get("a")
	got.Quota.Status = "changed"
	*got.Quota.Windows["five_hour"].Utilization = 0
	delete(got.Quota.Windows, "seven_day")
	want("a change to a returned value", "allowed", map[string]float64{"five_hour": 0.9, "seven_day": 0.3})

	// A run may end between the read and the write of a metadata change.
	got.Label = "renamed"
	if _, err := f.s.Put(f.ctx, got, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	want("PutUpdate", "allowed", map[string]float64{"five_hour": 0.9, "seven_day": 0.3})
	if _, err := f.s.Put(f.ctx, f.get("a"), keyCreds("k2"), account.PutReplace); err != nil {
		t.Fatal(err)
	}
	if q := f.get("a").Quota; q != nil {
		t.Errorf("a new login kept the quota state of the old one: %+v", q)
	}
}

func releaseQuarantine(t *testing.T, f *fixture) {
	rev := f.put("a", nil, fileCreds("old"))
	l := f.mustAcquire(account.AcquireRequest{})
	// The login was refreshed while this run held the old revision: its failure says nothing about
	// the new login.
	newRev, err := f.s.SaveCredentials(f.ctx, "a", l.ID, rev, *fileCreds("new"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Release(f.ctx, "a", l.ID, rev, "", account.Outcome{AuthInvalidConfirmed: true}); err != nil {
		t.Fatalf("a stale release must not fail: %v", err)
	}
	if got := f.get("a"); got.AuthInvalid || got.Revision != newRev || got.ActiveLeases != 0 {
		t.Errorf("stale revision quarantined or kept the lease: %+v", got)
	}
	l = f.mustAcquire(account.AcquireRequest{})
	if err := f.s.Release(f.ctx, "a", l.ID, newRev, "", account.Outcome{Success: false}); err != nil {
		t.Fatal(err)
	}
	if f.get("a").AuthInvalid {
		t.Error("an unconfirmed failure quarantined the account")
	}
	l = f.mustAcquire(account.AcquireRequest{})
	if err := f.s.Release(f.ctx, "a", l.ID, newRev, "", account.Outcome{AuthInvalidConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	got := f.get("a")
	if !got.AuthInvalid || got.Revision != newRev+1 {
		t.Errorf("confirmed failure: %+v", got)
	}
	if na := f.noAccount(account.AcquireRequest{}); na.Kind != account.KindAuth {
		t.Errorf("quarantined account still leased: %+v", na)
	}
}

var here = sandbox.Holder{Machine: "m1", Runtime: "r1"}

// crash lends login files to a run at here that never reports back, and returns its lease.
func (f *fixture) crash(id string) *account.Lease {
	f.t.Helper()
	f.put(id, nil, fileCreds("old"))
	l := f.mustAcquire(account.AcquireRequest{AccountID: id, LeaseTTL: time.Minute, Holder: here})
	f.clock.Advance(time.Hour)
	return l
}

func (f *fixture) claim(id string) *account.Recovery {
	f.t.Helper()
	rec, err := f.s.ClaimRecovery(f.ctx, id, here, time.Minute)
	if err != nil {
		f.t.Fatalf("ClaimRecovery: %v", err)
	}
	return rec
}

func (f *fixture) end(id string, l *account.Lease, out account.Outcome) {
	f.t.Helper()
	if err := f.s.Release(f.ctx, id, l.ID, f.get(id).Revision, "", out); err != nil {
		f.t.Fatalf("Release: %v", err)
	}
}

func recovery(t *testing.T, f *fixture) {
	l := f.crash("a")
	rec := f.claim("a")
	if len(rec.Runs) != 1 || rec.Runs[0] != l.ID || string(rec.Lease.Creds.Files[".codex/auth.json"]) != "old" {
		t.Fatalf("recovery = %+v", rec)
	}
	f.leaseIsLost("a", l) // the old holder comes back too late
	rev, err := f.s.SaveRecovered(f.ctx, "a", rec.Lease.ID, rec.Lease.Account.Revision, fileCreds("rotated"))
	if err != nil || rev != rec.Lease.Account.Revision+1 {
		t.Fatalf("SaveRecovered = %d, %v", rev, err)
	}
	if na := f.noAccount(account.AcquireRequest{}); na.Busy || na.Kind != account.KindUncertain {
		t.Errorf("leased during the recovery: %+v", na)
	}
	f.end("a", rec.Lease, account.Outcome{Success: true})
	got := f.mustAcquire(account.AcquireRequest{})
	if got.Account.Generation != l.Account.Generation || string(got.Creds.Files[".codex/auth.json"]) != "rotated" {
		t.Errorf("after the recovery: %+v, %q", got.Account, got.Creds.Files)
	}
}

func recoveryOrder(t *testing.T, f *fixture) {
	f.crash("a")
	// The run was not accounted for, so a passed check proves nothing.
	f.end("a", f.claim("a").Lease, account.Outcome{Success: true})
	f.isUncertain("a")

	// Accounted for, but not checked: the next recovery only has the check left to do.
	rec := f.claim("a")
	rev := rec.Lease.Account.Revision
	if got, err := f.s.SaveRecovered(f.ctx, "a", rec.Lease.ID, rev, nil); err != nil || got != rev {
		t.Fatalf("SaveRecovered without changes = %d, %v, want revision %d", got, err, rev)
	}
	if _, err := f.s.SaveRecovered(f.ctx, "a", rec.Lease.ID, rev+1, nil); !errors.Is(err, account.ErrRevisionConflict) {
		t.Errorf("stale revision err = %v", err)
	}
	f.end("a", rec.Lease, account.Outcome{})
	f.isUncertain("a")
	if rec = f.claim("a"); len(rec.Runs) != 0 {
		t.Errorf("runs = %v, want none left", rec.Runs)
	}
	f.end("a", rec.Lease, account.Outcome{AuthInvalidConfirmed: true})
	if got := f.get("a"); !got.AuthInvalid || !got.Uncertain {
		t.Errorf("after a failed check: %+v", got)
	}

	// An ordinary lease gives no right to any of this.
	f.put("b", nil, fileCreds("x"))
	l := f.mustAcquire(account.AcquireRequest{AccountID: "b"})
	if _, err := f.s.SaveRecovered(f.ctx, "b", l.ID, l.Account.Revision, nil); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("SaveRecovered with a normal lease err = %v", err)
	}
	// A run that ended with its files stored needs only the check.
	f.end("b", l, account.Outcome{Uncertain: true, FilesStored: true})
	if rec := f.claim("b"); len(rec.Runs) != 0 {
		t.Errorf("runs = %v, want none", rec.Runs)
	}
}

func recoveryClaim(t *testing.T, f *fixture) {
	f.put("fine", nil, fileCreds("x"))
	if _, err := f.s.ClaimRecovery(f.ctx, "fine", here, time.Minute); !errors.Is(err, account.ErrNotUncertain) {
		t.Errorf("claim of a healthy account err = %v", err)
	}
	if _, err := f.s.ClaimRecovery(f.ctx, "missing", here, time.Minute); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("claim of a missing account err = %v", err)
	}
	l := f.crash("a")
	for _, other := range []sandbox.Holder{{}, {Machine: "m2", Runtime: "r1"}, {Machine: "m1", Runtime: "r2"}} {
		if _, err := f.s.ClaimRecovery(f.ctx, "a", other, time.Minute); !errors.Is(err, account.ErrHeldElsewhere) {
			t.Errorf("claim from %+v err = %v, want ErrHeldElsewhere", other, err)
		}
	}
	// A refused claim changes nothing: the holder can still report back.
	if _, err := f.s.Renew(f.ctx, "a", l.ID, time.Minute); err != nil {
		t.Errorf("renew after refused claims: %v", err)
	}
	f.clock.Advance(time.Hour)

	var won atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, err := f.s.ClaimRecovery(f.ctx, "a", here, time.Minute)
			switch {
			case err == nil:
				won.Add(1)
			case !errors.Is(err, account.ErrLeaseActive):
				t.Errorf("losing claim err = %v, want ErrLeaseActive", err)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Errorf("%d recoveries at once, want 1", won.Load())
	}

	// Without a known holder nobody can recover the login.
	f.put("lost", nil, fileCreds("x"))
	f.mustAcquire(account.AcquireRequest{AccountID: "lost", LeaseTTL: time.Minute})
	f.clock.Advance(time.Hour)
	for _, h := range []sandbox.Holder{{}, here} {
		if _, err := f.s.ClaimRecovery(f.ctx, "lost", h, time.Minute); !errors.Is(err, account.ErrHeldElsewhere) {
			t.Errorf("claim of an unknown place from %+v err = %v", h, err)
		}
	}
}

func recoveryCrash(t *testing.T, f *fixture) {
	l := f.crash("a")
	first := f.claim("a")
	f.clock.Advance(time.Hour) // it dies before it stored anything
	f.isUncertain("a")
	second := f.claim("a")
	if len(second.Runs) != 1 || second.Runs[0] != l.ID {
		t.Errorf("runs = %v, want only the original run", second.Runs)
	}
	f.leaseIsLost("a", first.Lease)
	if _, err := f.s.SaveRecovered(f.ctx, "a", second.Lease.ID, second.Lease.Account.Revision, fileCreds("rotated")); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour) // it dies during the login check, which had the files
	third := f.claim("a")
	if len(third.Runs) != 1 || third.Runs[0] != second.Lease.ID {
		t.Errorf("runs = %v, want the check of the second recovery", third.Runs)
	}
}

func recoveryOvertaken(t *testing.T, f *fixture) {
	f.crash("a")
	rec := f.claim("a")
	if err := f.replace("a", fileCreds("old")); !errors.Is(err, account.ErrInvalidAccount) {
		t.Errorf("storing the same files during a recovery err = %v", err)
	}
	if err := f.replace("a", fileCreds("new login")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveRecovered(f.ctx, "a", rec.Lease.ID, rec.Lease.Account.Revision, fileCreds("stale")); err == nil {
		t.Error("a recovery of the old login overwrote the new one")
	}
	f.end("a", rec.Lease, account.Outcome{AuthInvalidConfirmed: true})
	if got := f.mustAcquire(account.AcquireRequest{}); string(got.Creds.Files[".codex/auth.json"]) != "new login" || got.Account.AuthInvalid {
		t.Errorf("the new login was changed: %+v %q", got.Account, got.Creds.Files)
	}
}

func releaseUncertain(t *testing.T, f *fixture) {
	for name, out := range map[string]account.Outcome{
		"write-back failed": {Success: true, CredentialWriteBackFailed: true},
		"not stopped":       {Uncertain: true},
	} {
		rev := f.put("a", nil, fileCreds("old"))
		l := f.mustAcquire(account.AcquireRequest{})
		if err := f.s.Release(f.ctx, "a", l.ID, rev, "", out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f.isUncertain("a")
		f.leaseIsLost("a", l)
		// It holds no live lease, so it can be removed without force.
		if err := f.s.Remove(f.ctx, "a", false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// An API key cannot be spent, so the same outcome leaves it usable.
		rev = f.put("a", nil, keyCreds("k"))
		l = f.mustAcquire(account.AcquireRequest{})
		if err := f.s.Release(f.ctx, "a", l.ID, rev, "", out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := f.get("a"); got.Uncertain || got.AuthInvalid || got.ActiveLeases != 0 {
			t.Errorf("%s: API-key account = %+v", name, got)
		}
		if err := f.s.Remove(f.ctx, "a", false); err != nil {
			t.Fatal(err)
		}
	}
}

func releaseUnknown(t *testing.T, f *fixture) {
	rev := f.put("a", nil, keyCreds("k"))
	if err := f.s.Release(f.ctx, "a", "nope", rev, "", account.Outcome{QuotaExceeded: true}); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("err = %v, want ErrLeaseLost", err)
	}
	if !f.get("a").CooldownUntil.IsZero() {
		t.Error("an unknown lease recorded a cooldown")
	}
	l := f.mustAcquire(account.AcquireRequest{})
	if err := f.s.Release(f.ctx, "a", l.ID, rev, "", account.Outcome{Success: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Release(f.ctx, "a", l.ID, rev, "", account.Outcome{Success: true}); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("second release err = %v, want ErrLeaseLost", err)
	}
}

func remove(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("x"))
	l := f.mustAcquire(account.AcquireRequest{})
	if err := f.s.Remove(f.ctx, "a", false); !errors.Is(err, account.ErrLeaseActive) {
		t.Errorf("remove with a live lease err = %v, want ErrLeaseActive", err)
	}
	if err := f.s.Remove(f.ctx, "a", true); err != nil {
		t.Fatalf("forced remove: %v", err)
	}
	if _, _, err := f.s.Get(f.ctx, "a"); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("removed account err = %v", err)
	}
	if err := f.s.Release(f.ctx, "a", l.ID, 1, "", account.Outcome{}); !errors.Is(err, account.ErrNotFound) && !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("release after remove err = %v", err)
	}
	if err := f.s.Remove(f.ctx, "a", false); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("remove twice err = %v, want ErrNotFound", err)
	}
	f.put("b", nil, fileCreds("x"))
	if err := f.s.Remove(f.ctx, "b", false); err != nil {
		t.Errorf("remove an idle account: %v", err)
	}
}

// Two workers must never both get the login file of one OAuth account.
func concurrentAcquire(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("x"))
	var won, busy atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.acquire(account.AcquireRequest{LeaseTTL: time.Hour})
			var na *account.NoAccountError
			switch {
			case err == nil:
				won.Add(1)
			case errors.As(err, &na) && na.Busy:
				busy.Add(1)
			default:
				t.Errorf("Acquire: %v", err)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 || busy.Load() != 15 {
		t.Errorf("won %d, busy %d, want 1 and 15", won.Load(), busy.Load())
	}
}

func copies(t *testing.T, f *fixture) {
	f.put("a", func(a *account.Account) { a.Models = []string{"m"} }, fileCreds("secret"))
	_, creds, _ := f.s.Get(f.ctx, "a")
	creds.Files[".codex/auth.json"][0] = 'X'
	creds.Files["extra"] = []byte("x")
	l := f.mustAcquire(account.AcquireRequest{})
	l.Creds.Files[".codex/auth.json"][0] = 'Y'
	l.Account.Models[0] = "changed"
	acc, again, _ := f.s.Get(f.ctx, "a")
	if string(again.Files[".codex/auth.json"]) != "secret" || len(again.Files) != 1 || acc.Models[0] != "m" {
		t.Errorf("the store was changed through a returned value: %+v %+v", acc, again)
	}
}

// accessMetadata: S2.1, S2.2.
func accessMetadata(t *testing.T, f *fixture) {
	f.put("legacy", nil, keyCreds("k0"))
	if a := f.get("legacy"); a.Scope != "" || a.EffectiveScope() != account.ScopeGlobal || a.Owner != "" {
		t.Errorf("a record without scope = %+v, want global and no owner", a)
	}
	f.put("mine", func(a *account.Account) {
		a.Owner, a.Scope, a.Label = "alice", account.ScopePrivate, "Alice's work login"
	}, keyCreds("k1"))
	f.put("team", func(a *account.Account) {
		a.Scope, a.Groups = account.ScopeGroup, []string{"backend", "ops"}
	}, keyCreds("k2"))
	if a := f.get("mine"); a.Owner != "alice" || a.Scope != account.ScopePrivate || a.Label != "Alice's work login" {
		t.Errorf("mine = %+v", a)
	}
	team := f.get("team")
	if len(team.Groups) != 2 || team.Groups[0] != "backend" {
		t.Errorf("team groups = %v", team.Groups)
	}
	team.Groups[0] = "changed"
	if f.get("team").Groups[0] != "backend" {
		t.Error("Groups must be a copy")
	}
	bad := []func(*account.Account){
		func(a *account.Account) { a.Scope = "everyone" },
		func(a *account.Account) { a.Scope = account.ScopePrivate },
		func(a *account.Account) { a.Scope = account.ScopeGroup },
		func(a *account.Account) { a.Scope, a.Groups = account.ScopeGlobal, []string{"x"} },
		func(a *account.Account) { a.Scope, a.Groups = account.ScopeGroup, []string{"bad group"} },
		func(a *account.Account) { a.Label = "line\nbreak" },
		func(a *account.Account) { a.Label = strings.Repeat("x", account.MaxLabelRunes+1) },
		func(a *account.Account) { a.Owner = strings.Repeat("o", account.MaxOwnerBytes+1) },
	}
	for i, mutate := range bad {
		acc := account.Account{ID: fmt.Sprintf("bad%d", i), Provider: provider}
		mutate(&acc)
		if _, err := f.s.Put(f.ctx, acc, keyCreds("k"), account.PutCreate); !errors.Is(err, account.ErrInvalidAccount) {
			t.Errorf("case %d: Put err = %v, want ErrInvalidAccount", i, err)
		}
	}
}

// subjectVisibility: S3.2, S3.3.
func subjectVisibility(t *testing.T, f *fixture) {
	alice := &account.Subject{UserID: "alice"}
	bob := &account.Subject{UserID: "bob", Groups: []string{"backend"}}
	f.put("a1", func(a *account.Account) { a.Owner, a.Scope = "alice", account.ScopePrivate }, fileCreds("a"))
	f.put("t1", func(a *account.Account) { a.Scope, a.Groups = account.ScopeGroup, []string{"backend"} }, fileCreds("t"))

	// Bob cannot see a1: pinning it is "not found", and it is never leased or counted.
	if _, err := f.acquire(account.AcquireRequest{AccountID: "a1", Subject: bob}); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("bob pins a1: %v, want ErrNotFound", err)
	}
	l := f.mustAcquire(account.AcquireRequest{Subject: bob})
	if l.Account.ID != "t1" {
		t.Errorf("bob got %s, want t1", l.Account.ID)
	}
	if na := f.noAccount(account.AcquireRequest{Subject: bob}); !na.Busy {
		t.Errorf("bob with t1 leased = %+v, want Busy", na)
	}
	// Alice is not in backend: only a1.
	la := f.mustAcquire(account.AcquireRequest{Subject: alice})
	if la.Account.ID != "a1" {
		t.Errorf("alice got %s, want a1", la.Account.ID)
	}
	// An admin uses accounts by the same rules.
	if na := f.noAccount(account.AcquireRequest{Subject: &account.Subject{UserID: "root", IsAdmin: true}}); na.Kind != account.KindAuth {
		t.Errorf("admin = %+v, want auth (nothing usable)", na)
	}
	// Without a subject everything is visible, as before.
	if _, err := f.acquire(account.AcquireRequest{AccountID: "a1"}); err == nil || errors.Is(err, account.ErrNotFound) {
		t.Errorf("no subject pins a1 (leased): %v, want busy", err)
	}
}

// routing: S3.4.
func routing(t *testing.T, f *fixture) {
	alice := &account.Subject{UserID: "alice", Groups: []string{"backend"}}
	f.put("g1", func(a *account.Account) { a.Priority = 1 }, keyCreds("g"))
	f.put("t1", func(a *account.Account) {
		a.Priority, a.Scope, a.Groups = 2, account.ScopeGroup, []string{"backend"}
	}, keyCreds("t"))
	f.put("a1", func(a *account.Account) { a.Priority, a.Owner, a.Scope = 5, "alice", account.ScopePrivate }, keyCreds("a"))

	if l := f.mustAcquire(account.AcquireRequest{Subject: alice}); l.Account.ID != "a1" {
		t.Errorf("tiered: got %s, want a1 (own private first)", l.Account.ID)
	}
	if l := f.mustAcquire(account.AcquireRequest{Subject: alice, Routing: account.RoutingFlat}); l.Account.ID != "g1" {
		t.Errorf("flat: got %s, want g1 (lowest priority)", l.Account.ID)
	}
	if l := f.mustAcquire(account.AcquireRequest{Subject: alice, Prefer: "t1"}); l.Account.ID != "t1" {
		t.Errorf("prefer: got %s, want t1", l.Account.ID)
	}
	if l := f.mustAcquire(account.AcquireRequest{Prefer: "missing"}); l.Account.ID != "g1" {
		t.Errorf("no subject, unknown preference: got %s, want g1 (priority order unchanged)", l.Account.ID)
	}
}

func inspect(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("t"))
	l := f.mustAcquire(account.AcquireRequest{Provider: provider})
	until := f.clock.Now().Add(time.Hour)
	if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{QuotaExceeded: true, CooldownUntil: until}); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	before := f.get("a")
	req := account.AcquireRequest{Provider: provider, AccountID: "a", Inspect: true}
	l = f.mustAcquire(req) // a cooldown is a reason to look, not one to wait
	var none *account.NoAccountError
	if _, err := f.s.Acquire(f.ctx, req); !errors.As(err, &none) || !none.Busy {
		t.Errorf("a second lease = %v, want busy", err)
	}
	if err := f.s.Release(f.ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{}); err != nil {
		t.Fatal(err)
	}
	after := f.get("a")
	if !after.LastSelectedAt.Equal(before.LastSelectedAt) || !after.CooldownUntil.Equal(until) || after.Revision != before.Revision {
		t.Errorf("after = %+v, before = %+v", after, before)
	}
}

func among(t *testing.T, f *fixture) {
	f.put("a", nil, fileCreds("t"))
	f.put("b", nil, fileCreds("t"))
	login := func(id string) account.Login { return account.Login{AccountID: id, Generation: f.get(id).Generation} }
	old := login("a")
	req := account.AcquireRequest{Provider: provider, Among: []account.Login{login("b")}}
	if l := f.mustAcquire(req); l.Account.ID != "b" {
		t.Errorf("leased %s", l.Account.ID)
	}
	var none *account.NoAccountError
	if _, err := f.s.Acquire(f.ctx, req); !errors.As(err, &none) || !none.Busy {
		t.Errorf("while a is free: %v, want busy", err)
	}
	if _, err := f.s.Put(f.ctx, account.Account{ID: "a", Provider: provider, Profile: "some_profile"}, fileCreds("t2"), account.PutReplace); err != nil {
		t.Fatal(err)
	}
	for name, logins := range map[string][]account.Login{"an earlier sign-in": {old}, "none": {}} {
		if _, err := f.s.Acquire(f.ctx, account.AcquireRequest{Provider: provider, Among: logins}); !errors.As(err, &none) || none.Busy || none.Kind != account.KindAuth {
			t.Errorf("%s: %v", name, err)
		}
	}
}
