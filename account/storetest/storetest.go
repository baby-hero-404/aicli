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
		{"an expired lease frees the account", leaseExpiry},
		{"renew extends a lease and fails once it is gone", renew},
		{"model match and model cooldown", modelMatch},
		{"NoAccountError classification", classification},
		{"revision stays put for API-key leases", revisionStable},
		{"SaveCredentials checks lease and revision", saveCredentials},
		{"release records quota cooldowns", releaseQuota},
		{"release quarantines only a confirmed failure of the current revision", releaseQuarantine},
		{"a failed write-back quarantines", releaseWriteBack},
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
	f.put("a", nil, fileCreds("x"))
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
	if _, err := f.s.Renew(f.ctx, "a", l.ID, time.Minute); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("renew of an expired lease err = %v, want ErrLeaseLost", err)
	}
	if _, err := f.s.SaveCredentials(f.ctx, "a", l.ID, l2.Account.Revision, account.Credentials{Files: map[string][]byte{"x": nil}}); !errors.Is(err, account.ErrLeaseLost) {
		t.Errorf("save with an expired lease err = %v, want ErrLeaseLost", err)
	}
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

func releaseWriteBack(t *testing.T, f *fixture) {
	rev := f.put("a", nil, fileCreds("old"))
	l := f.mustAcquire(account.AcquireRequest{})
	if err := f.s.Release(f.ctx, "a", l.ID, rev, "", account.Outcome{CredentialWriteBackFailed: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.get("a"); !got.AuthInvalid || got.Revision != rev+1 {
		t.Errorf("after a failed write-back: %+v", got)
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
