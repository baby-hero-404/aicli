package filestore_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/account/storetest"
)

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T, now func() time.Time) account.Store {
		s, err := filestore.New(filepath.Join(t.TempDir(), "accounts"), now)
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

func newStore(t *testing.T) (*filestore.Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "accounts")
	s, err := filestore.New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func put(t *testing.T, s *filestore.Store, id string, creds account.Credentials) {
	t.Helper()
	if _, err := s.Put(context.Background(), account.Account{ID: id, Provider: "cli:codex"}, &creds, account.PutCreate); err != nil {
		t.Fatal(err)
	}
}

func TestNew_Permissions(t *testing.T) {
	s, dir := newStore(t)
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode = %v, %v, want 0700", info.Mode(), err)
	}
	put(t, s, "a", account.Credentials{Env: map[string]string{"K": "secret-value"}})
	for _, name := range []string{"a.account", "a.lock"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, %v, want 0600", name, info.Mode(), err)
		}
	}
	if _, err := filestore.New("relative", nil); err == nil {
		t.Error("a relative directory was accepted")
	}
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := filestore.New(open, nil); err == nil || !strings.Contains(err.Error(), "accessible to other users") {
		t.Errorf("a world-readable directory err = %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := filestore.New(link, nil); err == nil {
		t.Error("a symbolic link was accepted")
	}
}

func TestCorruptRecordIsListedAndNeverLeased(t *testing.T) {
	s, dir := newStore(t)
	ctx := context.Background()
	put(t, s, "good", account.Credentials{Env: map[string]string{"K": "k"}})
	if err := os.WriteFile(filepath.Join(dir, "bad.account"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	accs, err := s.List(ctx, account.Filter{})
	if err != nil || len(accs) != 2 || accs[0].ID != "bad" || !accs[0].Corrupt || accs[1].Corrupt {
		t.Fatalf("List = %+v, %v", accs, err)
	}
	if _, _, err := s.Get(ctx, "bad"); err == nil || errors.Is(err, account.ErrNotFound) {
		t.Errorf("Get corrupt err = %v", err)
	}
	for range 3 {
		l, err := s.Acquire(ctx, account.AcquireRequest{Provider: "cli:codex"})
		if err != nil || l.Account.ID != "good" {
			t.Fatalf("Acquire = %v, %v", l, err)
		}
	}
	// A record whose content names another account is as damaged as an unparsable one.
	b, _ := json.Marshal(map[string]any{"account": map[string]any{"ID": "someone-else"}})
	if err := os.WriteFile(filepath.Join(dir, "liar.account"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	accs, _ = s.List(ctx, account.Filter{})
	for _, a := range accs {
		if a.ID == "liar" && !a.Corrupt {
			t.Error("a record that names another ID was trusted")
		}
	}
	// A re-login repairs a damaged record; Remove deletes one.
	repl := account.Account{ID: "bad", Provider: "cli:codex"}
	if _, err := s.Put(ctx, repl, &account.Credentials{Env: map[string]string{"K": "k"}}, account.PutReplace); err != nil {
		t.Errorf("replace over a corrupt record: %v", err)
	}
	if err := s.Remove(ctx, "liar", false); err != nil {
		t.Errorf("remove a corrupt record: %v", err)
	}
}

func TestLeftoverTemporaryFileIsRemoved(t *testing.T) {
	s, dir := newStore(t)
	put(t, s, "a", account.Credentials{Env: map[string]string{"K": "k"}})
	tmp := filepath.Join(dir, "a.account.tmp")
	if err := os.WriteFile(tmp, []byte("half-written secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary file was left: %v", err)
	}
	accs, _ := s.List(context.Background(), account.Filter{})
	if len(accs) != 1 {
		t.Errorf("List = %+v, want only the real record", accs)
	}
}

// Several stores on one directory stand for several processes: the lock is the file's.
func TestTwoStoresShareOneDirectory(t *testing.T) {
	a, dir := newStore(t)
	b, err := filestore.New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	put(t, a, "oauth", account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte("x")}})
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := a
			if i%2 == 1 {
				s = b
			}
			if _, err := s.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:codex", LeaseTTL: time.Hour}); err == nil {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Errorf("%d workers got the same OAuth login, want 1", won.Load())
	}
}

func TestLockWaitHonoursContext(t *testing.T) {
	s, dir := newStore(t)
	put(t, s, "a", account.Credentials{Env: map[string]string{"K": "k"}})
	hold, err := os.OpenFile(filepath.Join(dir, "a.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	lockHeld(t, hold)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Renew(ctx, "a", "x", time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the context's deadline", err)
	}
}

func TestRemoveLeavesNoLockFile(t *testing.T) {
	s, dir := newStore(t)
	put(t, s, "a", account.Credentials{Env: map[string]string{"K": "k"}})
	if err := s.Remove(context.Background(), "a", false); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != ".aicli-format" {
		t.Errorf("files left after Remove: %v", entries)
	}
}

// A directory of an older aicli, or one an older aicli also wrote to, is refused untouched.
func TestNew_RefusesAnotherFormat(t *testing.T) {
	const old = `{"account":{"ID":"a","Provider":"cli:codex","Revision":1},"creds":{"Env":{"K":"k"}}}`
	for _, marked := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "accounts")
		if marked {
			if _, err := filestore.New(dir, nil); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		rec := filepath.Join(dir, "a.json")
		if err := os.WriteFile(rec, []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadDir(dir)
		if _, err := filestore.New(dir, nil); !errors.Is(err, filestore.ErrUnsupportedFormat) {
			t.Errorf("marked %v: err = %v, want ErrUnsupportedFormat", marked, err)
		}
		after, _ := os.ReadDir(dir)
		if b, _ := os.ReadFile(rec); string(b) != old || len(after) != len(before) {
			t.Errorf("marked %v: the refused directory was changed: %v", marked, after)
		}
	}
}

// An old record renamed to the new name has no login generation, so it is not trusted either.
func TestRecordWithoutAGenerationIsCorrupt(t *testing.T) {
	s, dir := newStore(t)
	b := []byte(`{"account":{"ID":"a","Provider":"cli:codex","Revision":1},"creds":{"Env":{"K":"k"}}}`)
	if err := os.WriteFile(filepath.Join(dir, "a.account"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if accs, err := s.List(context.Background(), account.Filter{}); err != nil || len(accs) != 1 || !accs[0].Corrupt {
		t.Errorf("List = %+v, %v", accs, err)
	}
}

const crashEnv = "AICLI_TEST_CRASH_DIR"

// TestCrashingWorker is the child of TestACrashedProcessLeavesTheLoginUncertain.
func TestCrashingWorker(t *testing.T) {
	dir := os.Getenv(crashEnv)
	if dir == "" {
		t.Skip("helper process")
	}
	s, err := filestore.New(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:codex", LeaseTTL: 100 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	_ = os.Stdout.Sync()
	os.Exit(7) // dies holding the login: no Release
}

func TestACrashedProcessLeavesTheLoginUncertain(t *testing.T) {
	s, dir := newStore(t)
	put(t, s, "oauth", account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte("x")}})
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashingWorker$")
	cmd.Env = append(os.Environ(), crashEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("worker: %v\n%s", err, out)
	}
	time.Sleep(150 * time.Millisecond) // past the dead worker's lease
	_, err = s.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:codex"})
	var na *account.NoAccountError
	if !errors.As(err, &na) || na.Kind != account.KindUncertain {
		t.Fatalf("a second process got the crashed one's login: err = %v", err)
	}
}
