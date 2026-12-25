package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

const (
	loginFile = `{"tokens":{"refresh_token":"refresh-value-0001"}}`
	apiKey    = "sk-test-key-0123456789"
)

type rig struct {
	t           *testing.T
	store       *accountmock.Store
	rt          *sandboxmock.Runtime
	home        string
	stdin       string
	tty         bool
	login       func(argv []string, home string, env []string) error
	logins      int
	loginAt     string // the temporary HOME the last login ran in
	loginEnv    []string
	out, errOut bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return &rig{t: t, store: accountmock.New(nil), rt: &sandboxmock.Runtime{}, home: t.TempDir()}
}

func (r *rig) deps() deps {
	return deps{
		home: func() (string, error) { return r.home, nil },
		getenv: func(k string) string {
			return map[string]string{"PATH": "/usr/bin", "OPENAI_API_KEY": "must-not-leak", "TERM": "xterm"}[k]
		},
		openStore:  func(string) (account.Store, error) { return r.store, nil },
		newRuntime: func() (sandbox.Runtime, error) { return r.rt, nil },
		runLogin: func(_ context.Context, argv []string, home string, env []string, _ io.Reader, _, _ io.Writer) error {
			r.logins++
			r.loginAt, r.loginEnv = home, env
			if r.login != nil {
				return r.login(argv, home, env)
			}
			return nil
		},
		isTerminal:    func(io.Reader) bool { return r.tty },
		sleep:         func(ctx context.Context, d time.Duration) error { return ctx.Err() },
		checkBusyWait: 50 * time.Millisecond,
	}
}

func (r *rig) run(args ...string) int {
	r.t.Helper()
	r.out.Reset()
	r.errOut.Reset()
	return runCommand(context.Background(), args, strings.NewReader(r.stdin), &r.out, &r.errOut, r.deps())
}

func (r *rig) get(id string) (account.Account, account.Credentials) {
	r.t.Helper()
	a, c, err := r.store.Get(context.Background(), id)
	if err != nil {
		r.t.Fatalf("Get %s: %v", id, err)
	}
	return a, c
}

func writeLogin(home string) error {
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte(loginFile), 0o600)
}

func (r *rig) addKey(id string) {
	r.t.Helper()
	r.stdin = apiKey
	if code := r.run("add-key", "--profile", "claude_code", "--id", id); code != exitOK {
		r.t.Fatalf("add-key exit %d: %s", code, r.errOut.String())
	}
}

func TestUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "missing command"},
		{"unknown command", []string{"frobnicate"}, "unknown command"},
		{"relative store", []string{"--store", "rel", "list"}, "absolute"},
		{"bad flag", []string{"list", "--nope"}, "list"},
		{"stray argument", []string{"list", "extra"}, "unexpected argument"},
		{"login without flags", []string{"login"}, "--profile and --id"},
		{"unknown profile", []string{"login", "--profile", "nope", "--id", "a"}, "unknown profile"},
		{"bad id", []string{"add-key", "--profile", "claude_code", "--id", "a/b"}, "invalid account ID"},
		{"antigravity has no login aicli can drive", []string{"login", "--profile", "antigravity", "--id", "a"}, "no login aicli can drive"},
		{"antigravity has no login", []string{"login", "--profile", "antigravity", "--id", "a"}, "no login aicli can drive"},
		{"antigravity takes no key", []string{"add-key", "--profile", "antigravity", "--id", "a"}, "takes no API key"},
		{"foreign env name", []string{"add-key", "--profile", "claude_code", "--id", "a", "--env-name", "PATH"}, "not a credential variable"},
		{"import-dir without dir", []string{"import-dir", "--profile", "openai_codex", "--id", "a"}, "--dir must be an absolute path"},
		{"import-dir relative", []string{"import-dir", "--profile", "openai_codex", "--id", "a", "--dir", "x"}, "--dir must be an absolute path"},
		{"import-dir with a missing login file", []string{"import-dir", "--profile", "antigravity", "--id", "a", "--dir", "/x"}, "login file"},
		{"enable without id", []string{"enable"}, "--id is required"},
		{"remove without id", []string{"remove"}, "--id is required"},
		{"check without id", []string{"check"}, "--id is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			if code := r.run(tt.args...); code != exitUsageErr || !strings.Contains(r.errOut.String(), tt.want) {
				t.Errorf("exit = %d, stderr = %q, want a usage error mentioning %q", code, r.errOut.String(), tt.want)
			}
			accs, _ := r.store.List(context.Background(), account.Filter{IncludeDisabled: true})
			if len(accs) != 0 || r.logins != 0 {
				t.Errorf("a usage error changed something: %v, logins %d", accs, r.logins)
			}
		})
	}
}

func TestLogin_StoresTheLoginFromAPrivateHome(t *testing.T) {
	r := newRig(t)
	t.Setenv("OPENAI_API_KEY", "must-not-leak")
	r.login = func(argv []string, home string, env []string) error {
		if len(argv) == 0 || argv[0] != "codex" {
			t.Errorf("argv = %v", argv)
		}
		if info, err := os.Stat(home); err != nil || info.Mode().Perm() != 0o700 || home == r.home {
			t.Errorf("login HOME = %s (%v, %v), want a private directory of its own", home, info, err)
		}
		return writeLogin(home)
	}
	if code := r.run("login", "--profile", "openai_codex", "--id", "work", "--priority", "3", "--models", "m1, m2"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, r.errOut.String())
	}
	acc, creds := r.get("work")
	if string(creds.Files[".codex/auth.json"]) != loginFile || acc.Provider != "cli:codex" || acc.Profile != "openai_codex" ||
		acc.Priority != 3 || len(acc.Models) != 2 || acc.Models[1] != "m2" || acc.MaxConcurrent != 1 {
		t.Errorf("account = %+v, creds = %+v", acc, creds)
	}
	if _, err := os.Stat(r.loginAt); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary HOME was left: %v", err)
	}
	joined := strings.Join(r.loginEnv, "\n")
	if strings.Contains(joined, "must-not-leak") || !strings.Contains(joined, "HOME="+r.loginAt) {
		t.Errorf("login environment = %v", r.loginEnv)
	}
	if entries, _ := os.ReadDir(r.home); len(entries) != 0 {
		t.Errorf("the invoking user's HOME was touched: %v", entries)
	}
	if strings.Contains(r.out.String()+r.errOut.String(), "refresh-value") {
		t.Error("a credential was printed")
	}
}

func TestLogin_FailuresStoreNothingAndRemoveTheHome(t *testing.T) {
	tests := []struct {
		name  string
		login func(argv []string, home string, env []string) error
	}{
		{"the command fails", func([]string, string, []string) error { return errors.New("exit status 1") }},
		{"the command leaves no login", func([]string, string, []string) error { return nil }},
		{"the command leaves a symlink", func(_ []string, home string, _ []string) error {
			if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
				return err
			}
			return os.Symlink("/etc/hostname", filepath.Join(home, ".codex", "auth.json"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.login = tt.login
			if code := r.run("login", "--profile", "openai_codex", "--id", "a"); code != exitFail {
				t.Fatalf("exit = %d, want %d: %s", code, exitFail, r.errOut.String())
			}
			if accs, _ := r.store.List(context.Background(), account.Filter{IncludeDisabled: true}); len(accs) != 0 {
				t.Errorf("a failed login stored %v", accs)
			}
			if _, err := os.Stat(r.loginAt); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the temporary HOME was left: %v", err)
			}
		})
	}
}

func TestLogin_ExistingAccountNeedsReplace(t *testing.T) {
	r := newRig(t)
	r.login = func(_ []string, home string, _ []string) error { return writeLogin(home) }
	if code := r.run("login", "--profile", "openai_codex", "--id", "a"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	logins := r.logins
	if code := r.run("login", "--profile", "openai_codex", "--id", "a"); code != exitUsageErr || r.logins != logins {
		t.Errorf("a second login over an existing account: exit %d, logins %d -> %d", code, logins, r.logins)
	}
	if code := r.run("login", "--profile", "openai_codex", "--id", "new", "--replace"); code != exitUsageErr {
		t.Errorf("--replace of a missing account exit = %d", code)
	}
	// --replace clears a quarantine and keeps nothing of the old login.
	acc, _ := r.get("a")
	l, _ := r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:codex"})
	_ = r.store.Release(context.Background(), "a", l.ID, acc.Revision, "", account.Outcome{AuthInvalidConfirmed: true})
	if a, _ := r.get("a"); !a.AuthInvalid {
		t.Fatal("not quarantined")
	}
	if code := r.run("login", "--profile", "openai_codex", "--id", "a", "--replace"); code != exitOK {
		t.Fatalf("replace exit = %d: %s", code, r.errOut.String())
	}
	if a, _ := r.get("a"); a.AuthInvalid {
		t.Error("--replace did not clear the quarantine")
	}
}

func TestAddKey(t *testing.T) {
	r := newRig(t)
	r.addKey("k")
	acc, creds := r.get("k")
	if creds.Env["ANTHROPIC_API_KEY"] != apiKey || acc.Provider != "cli:claude" || acc.MaxConcurrent != 0 {
		t.Errorf("account = %+v, creds = %+v", acc, creds)
	}
	if strings.Contains(r.out.String()+r.errOut.String(), apiKey) {
		t.Error("the key was printed")
	}

	r.stdin = apiKey + "\n"
	if code := r.run("add-key", "--profile", "claude_code", "--id", "k"); code != exitUsageErr {
		t.Errorf("a second add-key without --replace exit = %d", code)
	}
	r.stdin = "  new-key-value-1234 \n"
	if code := r.run("add-key", "--profile", "claude_code", "--id", "k", "--replace", "--max-concurrent", "4"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	acc, creds = r.get("k")
	if creds.Env["ANTHROPIC_API_KEY"] != "new-key-value-1234" || acc.MaxConcurrent != 4 {
		t.Errorf("after replace: %+v %+v", acc, creds)
	}
}

func TestAddKey_RefusesAnythingButAPipedKey(t *testing.T) {
	tests := []struct {
		name  string
		stdin string
		tty   bool
	}{
		{"terminal", apiKey, true},
		{"empty", "  \n", false},
		{"two lines", "a\nb", false},
		{"too long", strings.Repeat("k", 4097), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.stdin, r.tty = tt.stdin, tt.tty
			if code := r.run("add-key", "--profile", "claude_code", "--id", "k"); code != exitUsageErr {
				t.Errorf("exit = %d: %s", code, r.errOut.String())
			}
			if accs, _ := r.store.List(context.Background(), account.Filter{IncludeDisabled: true}); len(accs) != 0 {
				t.Errorf("stored %v", accs)
			}
		})
	}
}

func TestImportDir(t *testing.T) {
	r := newRig(t)
	dir := t.TempDir()
	if code := r.run("import-dir", "--profile", "openai_codex", "--id", "a", "--dir", dir); code != exitUsageErr {
		t.Errorf("an empty directory exit = %d", code)
	}
	if err := writeLogin(dir); err != nil {
		t.Fatal(err)
	}
	if code := r.run("import-dir", "--profile", "openai_codex", "--id", "a", "--dir", dir); code != exitOK {
		t.Fatalf("exit = %d: %s", code, r.errOut.String())
	}
	if _, creds := r.get("a"); string(creds.Files[".codex/auth.json"]) != loginFile {
		t.Errorf("creds = %+v", creds)
	}
}

func TestListShowsStateAndNoSecrets(t *testing.T) {
	r := newRig(t)
	r.addKey("fine")
	r.addKey("off")
	r.addKey("dead")
	if code := r.run("disable", "--id", "off"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	acc, _ := r.get("dead")
	l, _ := r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude", AccountID: "dead"})
	_ = r.store.Release(context.Background(), "dead", l.ID, acc.Revision, "", account.Outcome{AuthInvalidConfirmed: true})
	if code := r.run("list"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	out := r.out.String()
	for _, want := range []string{"ID", "fine", "ok", "off", "disabled", "dead", "auth_invalid", "cli:claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, apiKey) {
		t.Errorf("list printed a key:\n%s", out)
	}
	if code := r.run("list", "--provider", "cli:codex"); code != exitOK || strings.Contains(r.out.String(), "fine") {
		t.Errorf("provider filter: exit %d\n%s", code, r.out.String())
	}
}

func TestStateShowsEveryCooldown(t *testing.T) {
	now := time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		acc  account.Account
		want string
	}{
		{"none", account.Account{}, "ok"},
		{"over", account.Account{ModelCooldowns: map[string]time.Time{"m": now}}, "ok"},
		{"a group and models, in a fixed order", account.Account{
			GroupCooldowns: map[string]time.Time{"g": now.Add(2 * time.Hour)},
			ModelCooldowns: map[string]time.Time{"b": now.Add(time.Hour), "a": now.Add(3 * time.Hour), "over": now.Add(-time.Hour)},
		}, "ok (g models cooling until 2026-12-25T07:00:00Z, a cooling until 2026-12-25T08:00:00Z, b cooling until 2026-12-25T06:00:00Z)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := state(tt.acc, now); got != tt.want {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnableDisableClearCooldownRemove(t *testing.T) {
	r := newRig(t)
	r.addKey("a")
	if code := r.run("disable", "--id", "a"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if a, _ := r.get("a"); !a.Disabled {
		t.Error("not disabled")
	}
	if code := r.run("enable", "--id", "a"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if a, _ := r.get("a"); a.Disabled {
		t.Error("not enabled")
	}
	l, _ := r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude", Model: "m"})
	acc, _ := r.get("a")
	_ = r.store.Release(context.Background(), "a", l.ID, acc.Revision, "", account.Outcome{QuotaExceeded: true})
	l, _ = r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude"})
	if l != nil {
		t.Fatal("the account should be cooling down")
	}
	if code := r.run("clear-cooldown", "--id", "a"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if a, _ := r.get("a"); !a.CooldownUntil.IsZero() {
		t.Errorf("cooldown = %v", a.CooldownUntil)
	}
	// A limit that models share is shown, survives a new key like the other cooldowns, and is cleared.
	l, err := r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.store.Release(context.Background(), "a", l.ID, l.Account.Revision, "m", account.Outcome{QuotaExceeded: true, QuotaGroup: "g"})
	r.stdin = apiKey
	if code := r.run("add-key", "--profile", "claude_code", "--id", "a", "--replace"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	r.out.Reset()
	if code := r.run("list"); code != exitOK || !strings.Contains(r.out.String(), "ok (g models cooling until ") {
		t.Errorf("list exit = %d:\n%s", code, r.out.String())
	}
	if code := r.run("clear-cooldown", "--id", "a"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if a, _ := r.get("a"); len(a.ModelCooldowns)+len(a.GroupCooldowns) != 0 {
		t.Errorf("cooldowns = %v, %v", a.ModelCooldowns, a.GroupCooldowns)
	}
	for _, cmd := range []string{"enable", "disable", "clear-cooldown", "remove"} {
		if code := r.run(cmd, "--id", "missing"); code != exitUsageErr {
			t.Errorf("%s of an unknown account exit = %d", cmd, code)
		}
	}
	if code := r.run("remove", "--id", "a"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if _, _, err := r.store.Get(context.Background(), "a"); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("a still exists: %v", err)
	}
}

func TestRemoveRefusesALeasedAccountWithoutForce(t *testing.T) {
	r := newRig(t)
	r.addKey("a")
	if _, err := r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude", LeaseTTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if code := r.run("remove", "--id", "a"); code != exitFail || !strings.Contains(r.errOut.String(), "--force") {
		t.Errorf("exit = %d, stderr = %q", code, r.errOut.String())
	}
	if code := r.run("remove", "--id", "a", "--force"); code != exitOK {
		t.Errorf("--force exit = %d: %s", code, r.errOut.String())
	}
}

func okThen(stdout string, updated map[string]string) []*sandbox.CommandResult {
	return []*sandbox.CommandResult{{}, {Stdout: stdout, UpdatedCredentialFiles: updated}}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name        string
		results     []*sandbox.CommandResult
		wantExit    int
		wantWord    string
		wantInvalid bool
	}{
		{"ok", okThen(`{"loggedIn": true}`, nil), exitOK, "ok", false},
		{"confirmed logout quarantines", okThen(`{"loggedIn": false}`, nil), exitFail, "auth_invalid", true},
		{"inconclusive check is an error and quarantines nothing", []*sandbox.CommandResult{{}, {ExitCode: 3, Stderr: "boom"}}, exitFail, "error", false},
		{"a non-zero exit says nothing about a key", []*sandbox.CommandResult{{}, {ExitCode: 1, Stderr: "Not logged in"}}, exitFail, "error", false},
		{"missing binary is an error", []*sandbox.CommandResult{{ExitCode: 1}}, exitFail, "error", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.addKey("k")
			r.rt.Results = tt.results
			code := r.run("check", "--id", "k")
			if code != tt.wantExit || strings.TrimSpace(r.out.String()) != tt.wantWord {
				t.Errorf("exit = %d, out = %q, stderr = %q", code, r.out.String(), r.errOut.String())
			}
			acc, _ := r.get("k")
			if acc.AuthInvalid != tt.wantInvalid || acc.ActiveLeases != 0 {
				t.Errorf("account = %+v, want AuthInvalid %v and no lease left", acc, tt.wantInvalid)
			}
			if strings.Contains(r.out.String()+r.errOut.String(), apiKey) {
				t.Error("the key was printed")
			}
		})
	}
}

func TestCheck_PassesTheKeyAndNetworkToTheRuntime(t *testing.T) {
	r := newRig(t)
	r.addKey("k")
	r.rt.Results = okThen(`{"loggedIn": true}`, nil)
	if code := r.run("check", "--id", "k"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	reqs := r.rt.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d runtime calls", len(reqs))
	}
	for _, req := range reqs {
		if req.CredentialEnv["ANTHROPIC_API_KEY"] != apiKey || req.NetworkMode != sandbox.NetworkModeBridge {
			t.Errorf("request = %+v", req)
		}
	}
}

func TestCheck_DeadLoginWithANonZeroExit(t *testing.T) {
	r := newRig(t)
	r.login = func(_ []string, home string, _ []string) error { return writeLogin(home) }
	if code := r.run("login", "--profile", "openai_codex", "--id", "o"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	r.out.Reset()
	r.rt.Results = []*sandbox.CommandResult{{}, {ExitCode: 1, Stderr: "Not logged in"}}
	if code := r.run("check", "--id", "o"); code != exitFail || strings.TrimSpace(r.out.String()) != "auth_invalid" {
		t.Errorf("exit = %d, out = %q, stderr = %q", code, r.out.String(), r.errOut.String())
	}
	if acc, _ := r.get("o"); !acc.AuthInvalid || acc.ActiveLeases != 0 {
		t.Errorf("account = %+v, want it quarantined and no lease left", acc)
	}
}

func TestCheck_KeepsARefreshedLogin(t *testing.T) {
	r := newRig(t)
	r.login = func(_ []string, home string, _ []string) error { return writeLogin(home) }
	if code := r.run("login", "--profile", "openai_codex", "--id", "o"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	r.rt.Results = okThen("Logged in using ChatGPT", map[string]string{"/home/agent/.codex/auth.json": "refreshed"})
	if code := r.run("check", "--id", "o"); code != exitOK {
		t.Fatalf("exit = %d: %s %s", code, r.out.String(), r.errOut.String())
	}
	acc, creds := r.get("o")
	if string(creds.Files[".codex/auth.json"]) != "refreshed" || acc.Revision != 2 || acc.AuthInvalid {
		t.Errorf("account = %+v, creds = %+v", acc, creds)
	}
}

func TestCheck_UsageAndStateErrors(t *testing.T) {
	r := newRig(t)
	r.addKey("k")
	if code := r.run("check", "--id", "missing"); code != exitUsageErr {
		t.Errorf("unknown account exit = %d", code)
	}
	if code := r.run("check", "--id", "k", "--profile", "openai_codex"); code != exitUsageErr {
		t.Errorf("a profile of another provider exit = %d", code)
	}
	if code := r.run("check", "--id", "k", "--profile", "nope"); code != exitUsageErr {
		t.Errorf("unknown profile exit = %d", code)
	}
	r.run("disable", "--id", "k")
	if code := r.run("check", "--id", "k"); code != exitFail || strings.TrimSpace(r.out.String()) != "disabled" {
		t.Errorf("a disabled account: exit %d, out %q", code, r.out.String())
	}
}

func TestCheck_BusyAccount(t *testing.T) {
	r := newRig(t)
	r.addKey("k")
	r.login = nil
	// A file-less API key account allows many leases, so use a one-lease account.
	if code := r.run("add-key", "--profile", "claude_code", "--id", "one", "--max-concurrent", "1"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if _, err := r.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude", AccountID: "one", LeaseTTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if code := r.run("check", "--id", "one"); code != exitFail || strings.TrimSpace(r.out.String()) != "busy" {
		t.Errorf("exit = %d, out = %q, stderr = %q", code, r.out.String(), r.errOut.String())
	}
	if len(r.rt.Requests()) != 0 {
		t.Error("the check ran beside a live lease")
	}
}

// The real file store, end to end: the same commands, a directory on disk, a damaged record.
func TestWithTheFileStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	var out, errOut bytes.Buffer
	d := defaultDeps()
	d.home = func() (string, error) { return t.TempDir(), nil }
	d.getenv = func(string) string { return "" }
	d.isTerminal = func(io.Reader) bool { return false }
	do := func(stdin string, args ...string) int {
		out.Reset()
		errOut.Reset()
		return runCommand(context.Background(), append([]string{"--store", dir}, args...), strings.NewReader(stdin), &out, &errOut, d)
	}
	if code := do(apiKey, "add-key", "--profile", "claude_code", "--id", "k"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, errOut.String())
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.account"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := do("", "list"); code != exitOK || !strings.Contains(out.String(), "broken") || !strings.Contains(out.String(), "corrupt") {
		t.Errorf("list: exit %d\n%s", code, out.String())
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "k.account"))
	if !strings.Contains(string(raw), apiKey) {
		t.Error("the record does not hold the key (it is stored unencrypted, see docs)")
	}
	if info, _ := os.Stat(filepath.Join(dir, "k.account")); info.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %v", info.Mode())
	}
	if code := do("", "remove", "--id", "broken"); code != exitOK {
		t.Errorf("remove a corrupt record exit = %d: %s", code, errOut.String())
	}
	var _ account.Store = (*filestore.Store)(nil)
}

func TestDefaultStoreIsUnderHome(t *testing.T) {
	r := newRig(t)
	var got string
	d := r.deps()
	d.openStore = func(dir string) (account.Store, error) { got = dir; return r.store, nil }
	runCommand(context.Background(), []string{"list"}, strings.NewReader(""), &r.out, &r.errOut, d)
	if want := filepath.Join(r.home, ".aicli", "v2", "accounts"); got != want {
		t.Errorf("default store = %q, want %q", got, want)
	}
	d.getenv = func(k string) string {
		if k == "AICLI_ACCOUNT_STORE" {
			return "/srv/accounts"
		}
		return ""
	}
	runCommand(context.Background(), []string{"list"}, strings.NewReader(""), &r.out, &r.errOut, d)
	if got != "/srv/accounts" {
		t.Errorf("store from the environment = %q", got)
	}
}

// --replace changes the login only: a setting the command line does not name keeps its value.
func TestReplaceKeepsSettingsNotNamed(t *testing.T) {
	r := newRig(t)
	r.stdin = apiKey
	if code := r.run("add-key", "--profile", "claude_code", "--id", "k", "--priority", "3", "--models", "m1,m2", "--max-concurrent", "4"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	r.stdin = "another-key-value-1234"
	if code := r.run("add-key", "--profile", "claude_code", "--id", "k", "--replace"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	acc, creds := r.get("k")
	if acc.Priority != 3 || len(acc.Models) != 2 || acc.MaxConcurrent != 4 || creds.Env["ANTHROPIC_API_KEY"] != "another-key-value-1234" {
		t.Errorf("account = %+v, creds = %+v", acc, creds)
	}
	r.stdin = "third-key-value-12345"
	if code := r.run("add-key", "--profile", "claude_code", "--id", "k", "--replace", "--priority", "0", "--models", "m9"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	if acc, _ := r.get("k"); acc.Priority != 0 || len(acc.Models) != 1 || acc.Models[0] != "m9" || acc.MaxConcurrent != 4 {
		t.Errorf("an explicit flag must win, even a zero one: %+v", acc)
	}
}

// encrypt rewrites a plaintext store encrypted when a passphrase file is set, and refuses
// (usage error, nothing touched) when it is not.
func TestEncryptCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	pass := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(pass, []byte("a passphrase\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	d := defaultDeps()
	d.home = func() (string, error) { return t.TempDir(), nil }
	d.getenv = os.Getenv
	d.isTerminal = func(io.Reader) bool { return false }
	do := func(stdin string, args ...string) int {
		out.Reset()
		errOut.Reset()
		return runCommand(context.Background(), append([]string{"--store", dir}, args...), strings.NewReader(stdin), &out, &errOut, d)
	}
	if code := do(apiKey, "add-key", "--profile", "claude_code", "--id", "k"); code != exitOK {
		t.Fatalf("add-key: %s", errOut.String())
	}
	if code := do("", "encrypt"); code != exitUsageErr || !strings.Contains(errOut.String(), filestore.PassphraseFileEnv) {
		t.Errorf("without a passphrase file: exit %d, %q", code, errOut.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "k.account")); !strings.Contains(string(raw), apiKey) {
		t.Fatal("a refused encrypt changed the record")
	}
	t.Setenv(filestore.PassphraseFileEnv, pass)
	if code := do("", "encrypt"); code != exitOK || !strings.Contains(out.String(), "encrypted 1 record") {
		t.Fatalf("encrypt: exit %d, %q, %q", code, out.String(), errOut.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "k.account")); strings.Contains(string(raw), apiKey) || !strings.HasPrefix(string(raw), "AICLIENC1\n") {
		t.Error("the record is not encrypted")
	}
	if code := do("", "list"); code != exitOK || !strings.Contains(out.String(), "k ") {
		t.Errorf("list with the passphrase: exit %d, %q", code, out.String())
	}
	if code := do("", "encrypt"); code != exitOK || !strings.Contains(out.String(), "encrypted 0 record") {
		t.Errorf("second encrypt: %q", out.String())
	}
	t.Setenv(filestore.PassphraseFileEnv, "")
	if code := do("", "list"); code == exitOK || strings.Contains(out.String()+errOut.String(), apiKey) {
		t.Errorf("list without the passphrase: exit %d, %q %q", code, out.String(), errOut.String())
	}
}

// S9: access flags on create, set, and the list columns.
func TestAccessFlagsAndSet(t *testing.T) {
	r := newRig(t)
	r.stdin = apiKey
	if code := r.run("add-key", "--profile", "claude_code", "--id", "mine", "--owner", "alice", "--scope", "private", "--label", "Work"); code != exitOK {
		t.Fatalf("add-key exit %d: %s", code, r.errOut.String())
	}
	acc, _ := r.get("mine")
	if acc.Owner != "alice" || acc.Scope != account.ScopePrivate || acc.Label != "Work" {
		t.Errorf("stored = %+v", acc)
	}
	r.stdin = apiKey
	if code := r.run("add-key", "--profile", "claude_code", "--id", "bad", "--scope", "private"); code != exitUsageErr {
		t.Errorf("private without owner: exit %d", code)
	}
	if _, _, err := r.store.Get(context.Background(), "bad"); !errors.Is(err, account.ErrNotFound) {
		t.Errorf("an invalid account was stored: %v", err)
	}
	if code := r.run("set", "--id", "mine", "--scope", "group", "--groups", "backend,ops", "--priority", "4"); code != exitOK {
		t.Fatalf("set exit %d: %s", code, r.errOut.String())
	}
	acc, _ = r.get("mine")
	if acc.Scope != account.ScopeGroup || len(acc.Groups) != 2 || acc.Priority != 4 || acc.Owner != "alice" || acc.Label != "Work" {
		t.Errorf("after set = %+v", acc)
	}
	if code := r.run("set", "--id", "mine", "--scope", "everyone"); code != exitUsageErr {
		t.Errorf("bad scope: exit %d", code)
	}
	if code := r.run("set", "--id", "mine"); code != exitUsageErr {
		t.Errorf("set without changes: exit %d", code)
	}
	if code := r.run("list"); code != exitOK {
		t.Fatal(r.errOut.String())
	}
	for _, want := range []string{"SCOPE", "OWNER", "LABEL", "group:backend,ops", "alice", "Work"} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("list lacks %q:\n%s", want, r.out.String())
		}
	}
}

// A login that a crashed run held is shown as uncertain and is not checked.
func TestUncertainAccount(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	acc := account.Account{ID: "a", Provider: "cli:codex", Profile: "openai_codex"}
	if _, err := r.store.Put(ctx, acc, &account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte(loginFile)}}, account.PutCreate); err != nil {
		t.Fatal(err)
	}
	l, err := r.store.Acquire(ctx, account.AcquireRequest{Provider: "cli:codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Release(ctx, "a", l.ID, l.Account.Revision, "", account.Outcome{Uncertain: true}); err != nil {
		t.Fatal(err)
	}
	if code := r.run("list"); code != exitOK || !strings.Contains(r.out.String(), "uncertain") {
		t.Errorf("list: exit %d, out %q", code, r.out.String())
	}
	if code := r.run("check", "--id", "a"); code != exitFail || strings.TrimSpace(r.out.String()) != "uncertain" {
		t.Errorf("check: exit %d, out %q", code, r.out.String())
	}
	if len(r.rt.Requests()) != 0 {
		t.Error("the check ran on an uncertain login")
	}
}
