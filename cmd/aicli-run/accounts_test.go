package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/sandbox"
)

const storeLogin = `{"tokens":{"refresh_token":"store-refresh-value-77","account_id":"store-acct-id-88"}}`

func (e *env) withStore(t *testing.T) *accountmock.Store {
	t.Helper()
	st := accountmock.New(nil)
	e.accounts = st
	return st
}

func putFile(t *testing.T, st account.Store, id, content string, priority int) {
	t.Helper()
	acc := account.Account{ID: id, Provider: "cli:codex", Profile: "openai_codex", Priority: priority}
	creds := &account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte(content)}}
	if _, err := st.Put(context.Background(), acc, creds, account.PutCreate); err != nil {
		t.Fatal(err)
	}
}

func TestRun_LoginFromTheAccountStore(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "work", storeLogin, 0)
	// HOME has a different login: the store's is the one that runs.
	e.rt.OnRun = func(req sandbox.CommandRequest) {
		_, _ = req.LogWriter.Write([]byte("seen " + "store-refresh-value-77" + "\n"))
	}
	if code := e.run(context.Background(), "--account-store", "/store", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	req := e.rt.Requests()[0]
	if got := req.CredentialFiles[containerCred]; got != storeLogin {
		t.Errorf("injected login = %q, want the store's", got)
	}
	r := e.result(t)
	if r.AccountID != "work" || len(r.CredentialFiles) != 0 {
		t.Errorf("run.json = %+v", r)
	}
	if got := e.outputs(t); strings.Contains(got, "store-refresh-value-77") || strings.Contains(got, "store-acct-id-88") {
		t.Errorf("an account login value reached an output:\n%s", got)
	}
	if acc, _, _ := st.Get(context.Background(), "work"); acc.ActiveLeases != 0 {
		t.Error("the lease was not released")
	}
}

func TestRun_AccountPinsAndFlagsAreValidated(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	putFile(t, st, "b", `{"tokens":{"refresh_token":"second-refresh-value"}}`, 1)
	if code := e.run(context.Background(), "--account-store", "/store", "--account", "b", "--", "exec", "-"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, e.stderr.String())
	}
	if !strings.Contains(e.rt.Requests()[0].CredentialFiles[containerCred], "second-refresh-value") || e.result(t).AccountID != "b" {
		t.Errorf("the pinned account b was not used: %+v", e.result(t))
	}

	for name, extra := range map[string][]string{
		"account without a store": {"--account", "a"},
		"relative store":          {"--account-store", "store"},
		"store with auth-dir":     {"--account-store", "/s", "--auth-dir", "/d"},
		"store with pass-env":     {"--account-store", "/s", "--pass-env", "CODEX_API_KEY"},
		"store with write-back":   {"--account-store", "/s", "--write-back"},
	} {
		e2 := newEnv(t)
		e2.withStore(t)
		if code := e2.run(context.Background(), append(extra, "--", "exec", "-")...); code != exitUsageErr {
			t.Errorf("%s: exit = %d, stderr = %s", name, code, e2.stderr.String())
		}
		if len(e2.rt.Requests()) != 0 {
			t.Errorf("%s: a container was created", name)
		}
	}
}

func TestRun_UnknownOrDisabledAccountFails(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "nope", "--", "exec", "-"); code != exitRunFail {
		t.Errorf("unknown account exit = %d", code)
	}
	acc, _, _ := st.Get(context.Background(), "a")
	acc.Disabled = true
	if _, err := st.Put(context.Background(), acc, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "a", "--", "exec", "-"); code != exitRunFail || e.result(t).Success || e.result(t).ErrorKind != "auth" {
		t.Errorf("disabled account exit = %d", code)
	}
	if len(e.rt.Requests()) != 0 {
		t.Error("a container ran for an account that cannot be leased")
	}
}

func TestRun_QuotaFromAnAccountIsRecorded(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	e.rt.Results = []*sandbox.CommandResult{{ExitCode: 1, Stderr: "429 rate limit exceeded: you have hit your usage limit"}}
	if code := e.run(context.Background(), "--account-store", "/s", "--", "exec", "-"); code != exitRunFail {
		t.Fatalf("exit = %d", code)
	}
	if r := e.result(t); !r.QuotaExceeded {
		t.Fatalf("the quota was not detected: %+v", r)
	}
	if acc, _, _ := st.Get(context.Background(), "a"); acc.CooldownUntil.IsZero() {
		t.Error("the cooldown was not recorded")
	}
}

func TestRun_SessionAccountAffinity(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	putFile(t, st, "b", `{"tokens":{"refresh_token":"second-refresh-value"}}`, 1)
	session := filepath.Join(t.TempDir(), "session")
	e.rt.Results = []*sandbox.CommandResult{{Stdout: `{"type":"thread.started","thread_id":"t-1"}` + "\n" + `{"type":"turn.completed"}` + "\n"}}

	// Turn 1 records its account next to the session.
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "a", "--session-dir", session, "--", "exec", "-"); code != exitOK {
		t.Fatalf("turn 1 exit = %d: %s", code, e.stderr.String())
	}
	b, err := os.ReadFile(filepath.Join(session, accountFileName))
	if err != nil || strings.TrimSpace(string(b)) != "a" {
		t.Fatalf("%s = %q, %v", accountFileName, b, err)
	}
	if info, _ := os.Stat(filepath.Join(session, accountFileName)); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}

	// A resume without --account keeps account a even though b is next in line.
	if code := e.run(context.Background(), "--account-store", "/s", "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitOK {
		t.Fatalf("resume exit = %d: %s", code, e.stderr.String())
	}
	if e.result(t).AccountID != "a" {
		t.Errorf("resumed on %q, want a", e.result(t).AccountID)
	}
	// Another account is refused before anything runs.
	n := len(e.rt.Requests())
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "b", "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitUsageErr || len(e.rt.Requests()) != n {
		t.Errorf("another account: exit = %d", code)
	}
	// Resuming without any store is refused too: the session's login lives in the store.
	if code := e.run(context.Background(), "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitUsageErr || !strings.Contains(e.stderr.String(), "--account-store") {
		t.Errorf("no store: exit = %d, stderr = %s", code, e.stderr.String())
	}
	// A damaged marker is refused rather than guessed.
	if err := os.WriteFile(filepath.Join(session, accountFileName), []byte("../x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := e.run(context.Background(), "--account-store", "/s", "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitUsageErr {
		t.Errorf("damaged marker exit = %d", code)
	}
}

func TestRun_ResumeOfAnAccountThatIsNowDisabledFails(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	putFile(t, st, "b", `{"tokens":{"refresh_token":"second-refresh-value"}}`, 1)
	session := filepath.Join(t.TempDir(), "session")
	e.rt.Results = []*sandbox.CommandResult{{Stdout: `{"type":"thread.started","thread_id":"t-1"}` + "\n" + `{"type":"turn.completed"}` + "\n"}}
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "a", "--session-dir", session, "--", "exec", "-"); code != exitOK {
		t.Fatal(e.stderr.String())
	}
	acc, _, _ := st.Get(context.Background(), "a")
	acc.Disabled = true
	if _, err := st.Put(context.Background(), acc, nil, account.PutUpdate); err != nil {
		t.Fatal(err)
	}
	n := len(e.rt.Requests())
	// b is healthy but does not own the session: the run must not silently move to it.
	if code := e.run(context.Background(), "--account-store", "/s", "--session-dir", session, "--resume", "t-1", "--", "exec", "-"); code != exitUsageErr || len(e.rt.Requests()) != n {
		t.Errorf("exit = %d, requests %d -> %d", code, n, len(e.rt.Requests()))
	}
}

func TestRun_StoreNeedsOwnerToResume(t *testing.T) {
	e := newEnv(t)
	putFile(t, e.withStore(t), "a", storeLogin, 0)
	session := t.TempDir()
	if code := e.run(t.Context(), "--account-store", "/s", "--session-dir", session, "--resume", "x", "--", "exec", "-"); code != exitUsageErr || len(e.rt.Requests()) != 0 {
		t.Fatalf("exit %d, launches %d", code, len(e.rt.Requests()))
	}
}

func TestRun_AccountWaitUsesTimeout(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	if _, err := st.Acquire(t.Context(), account.AcquireRequest{Provider: "cli:codex"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	session := t.TempDir()
	login := filepath.Join(session, ".codex", "auth.json")
	if err := os.Mkdir(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("active"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := e.run(ctx, "--session-dir", session, "--timeout", "20ms", "--account-store", "/s", "--account", "a", "--", "exec", "-")
	if !exists(login) {
		t.Fatal("waiting worker removed the active login")
	}
	if code != exitRunFail || ctx.Err() != nil || e.result(t).ErrorKind != "timeout" || len(e.rt.Requests()) != 0 {
		t.Fatalf("exit %d, parent %v, result %+v", code, ctx.Err(), e.result(t))
	}
}

// A new session must not start in a directory that holds another account's session.
func TestRun_FreshRunRefusesAnotherAccountsSessionDir(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	putFile(t, st, "b", `{"tokens":{"refresh_token":"second-refresh-value"}}`, 1)
	session := filepath.Join(t.TempDir(), "session")
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "a", "--session-dir", session, "--", "exec", "-"); code != exitOK {
		t.Fatalf("first run exit = %d: %s", code, e.stderr.String())
	}
	n := len(e.rt.Requests())
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "b", "--session-dir", session, "--", "exec", "-"); code == exitOK || len(e.rt.Requests()) != n {
		t.Errorf("exit = %d, requests %d -> %d: another account started a session in a's directory", code, n, len(e.rt.Requests()))
	}
	if b, _ := os.ReadFile(filepath.Join(session, accountFileName)); strings.TrimSpace(string(b)) != "a" {
		t.Errorf("owner = %q, want a", b)
	}
}

// Without an account store (host login, --auth-dir) a fresh run must not start in a directory an
// account owns either; nothing else would notice, and the owner marker would stay unchanged.
func TestRun_FreshRunWithoutAStoreRefusesAnAccountOwnedSessionDir(t *testing.T) {
	e := newEnv(t)
	st := e.withStore(t)
	putFile(t, st, "a", storeLogin, 0)
	session := filepath.Join(t.TempDir(), "session")
	if code := e.run(context.Background(), "--account-store", "/s", "--account", "a", "--session-dir", session, "--", "exec", "-"); code != exitOK {
		t.Fatalf("first run exit = %d: %s", code, e.stderr.String())
	}
	n := len(e.rt.Requests())
	if code := e.run(context.Background(), "--session-dir", session, "--", "exec", "-"); code != exitUsageErr || len(e.rt.Requests()) != n || !strings.Contains(e.stderr.String(), "belongs to account") {
		t.Errorf("exit = %d, requests %d -> %d, stderr %q", code, n, len(e.rt.Requests()), e.stderr.String())
	}
}
