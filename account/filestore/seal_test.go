package filestore_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/account/storetest"
)

const secret = "refresh-token-SECRET-123"

func sealed(t *testing.T, dir string, pass string) *filestore.Store {
	t.Helper()
	var opts []filestore.Option
	if pass != "" {
		opts = append(opts, filestore.WithPassphrase([]byte(pass)), filestore.WithKDFIterations(1000))
	}
	s, err := filestore.New(dir, nil, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func putSecret(t *testing.T, s *filestore.Store, id string) {
	t.Helper()
	put(t, s, id, account.Credentials{Files: map[string][]byte{".codex/auth.json": []byte(secret)}})
}

func TestEncryptedStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T, now func() time.Time) account.Store {
		s, err := filestore.New(filepath.Join(t.TempDir(), "accounts"), now, filestore.WithPassphrase([]byte("pw")), filestore.WithKDFIterations(1000))
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// The production cost is what an aicli command gets: no option, 600 000 iterations.
func TestDefaultKeyCost(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	s, err := filestore.New(dir, nil, filestore.WithPassphrase([]byte("pw")))
	if err != nil {
		t.Fatal(err)
	}
	putSecret(t, s, "a")
	raw, err := os.ReadFile(filepath.Join(dir, ".aicli-store"))
	if err != nil || !strings.Contains(string(raw), `"iterations":600000`) {
		t.Fatalf("key file = %s, %v, want 600000 iterations", raw, err)
	}
}

func TestEncryptedRecordHidesTheSecret(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	s := sealed(t, dir, "correct horse")
	putSecret(t, s, "a")
	raw, err := os.ReadFile(filepath.Join(dir, "a.account"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("AICLIENC1\n")) || bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("codex")) {
		t.Fatalf("record is not encrypted: %q", raw[:min(len(raw), 40)])
	}
	if info, _ := os.Stat(filepath.Join(dir, ".aicli-store")); info == nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file = %v, want mode 0600", info)
	}
	_, creds, err := sealed(t, dir, "correct horse").Get(context.Background(), "a")
	if err != nil || string(creds.Files[".codex/auth.json"]) != secret {
		t.Fatalf("Get = %+v, %v", creds, err)
	}
}

func TestWrongOrMissingPassphraseChangesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	putSecret(t, sealed(t, dir, "right"), "a")
	before, _ := os.ReadFile(filepath.Join(dir, "a.account"))
	for name, tc := range map[string]struct {
		pass string
		want error
	}{"wrong": {"wrong", filestore.ErrWrongPassphrase}, "missing": {"", filestore.ErrEncrypted}} {
		t.Run(name, func(t *testing.T) {
			s := sealed(t, dir, tc.pass)
			if _, _, err := s.Get(context.Background(), "a"); !errors.Is(err, tc.want) {
				t.Errorf("Get = %v, want %v", err, tc.want)
			}
			if _, err := s.List(context.Background(), account.Filter{IncludeDisabled: true}); !errors.Is(err, tc.want) {
				t.Errorf("List = %v, want %v", err, tc.want)
			}
			if _, err := s.Put(context.Background(), account.Account{ID: "a", Provider: "p", Profile: "x"}, &account.Credentials{Files: map[string][]byte{"f": []byte("g")}}, account.PutReplace); err == nil {
				t.Error("Put over an unreadable record succeeded")
			}
			after, _ := os.ReadFile(filepath.Join(dir, "a.account"))
			if !bytes.Equal(before, after) {
				t.Error("the record changed")
			}
		})
	}
}

func TestPlaintextStoreUpgradesInPlace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	plain := sealed(t, dir, "")
	putSecret(t, plain, "a")
	putSecret(t, plain, "b")
	s := sealed(t, dir, "pw")
	if _, _, err := s.Get(context.Background(), "a"); err != nil {
		t.Fatalf("a plaintext record must stay readable: %v", err)
	}
	n, err := s.Seal(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("Seal = %d, %v, want 2", n, err)
	}
	if n, err := s.Seal(context.Background()); err != nil || n != 0 {
		t.Fatalf("second Seal = %d, %v, want 0", n, err)
	}
	for _, id := range []string{"a", "b"} {
		raw, _ := os.ReadFile(filepath.Join(dir, id+".account"))
		if !strings.HasPrefix(string(raw), "AICLIENC1\n") || bytes.Contains(raw, []byte(secret)) {
			t.Errorf("%s is not encrypted", id)
		}
	}
	if _, err := sealed(t, dir, "").Seal(context.Background()); err == nil {
		t.Error("Seal without a passphrase succeeded")
	}
}

func TestSealedRecordIsBoundToItsName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	s := sealed(t, dir, "pw")
	putSecret(t, s, "a")
	raw, _ := os.ReadFile(filepath.Join(dir, "a.account"))
	if err := os.WriteFile(filepath.Join(dir, "b.account"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(context.Background(), "b"); err == nil || errors.Is(err, filestore.ErrWrongPassphrase) {
		t.Errorf("a record copied to another name: %v, want it refused as damaged", err)
	}
	listed, err := s.List(context.Background(), account.Filter{IncludeDisabled: true})
	if err != nil || len(listed) != 2 || !listed[1].Corrupt {
		t.Errorf("List = %+v, %v, want b listed as corrupt", listed, err)
	}
}

func TestTamperedRecordIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	s := sealed(t, dir, "pw")
	putSecret(t, s, "a")
	p := filepath.Join(dir, "a.account")
	raw, _ := os.ReadFile(p)
	raw[len(raw)-3] ^= 0xff
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(context.Background(), "a"); err == nil || errors.Is(err, filestore.ErrWrongPassphrase) || strings.Contains(err.Error(), secret) {
		t.Errorf("Get = %v, want a refusal as damaged, not as a wrong passphrase", err)
	}
	listed, err := s.List(context.Background(), account.Filter{IncludeDisabled: true})
	if err != nil || len(listed) != 1 || !listed[0].Corrupt {
		t.Fatalf("List = %+v, %v, want a corrupt a", listed, err)
	}
	// A damaged record can be removed, and the account logged in again.
	if err := s.Remove(context.Background(), "a", true); err != nil {
		t.Errorf("Remove of a damaged record: %v", err)
	}
	putSecret(t, s, "a")
}

func TestConcurrentFirstWritesShareOneSalt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	if _, err := filestore.New(dir, nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := sealed(t, dir, "pw")
			putSecret(t, s, id)
		}()
	}
	wg.Wait()
	s := sealed(t, dir, "pw")
	for _, id := range []string{"a", "b", "c", "d"} {
		if _, _, err := s.Get(context.Background(), id); err != nil {
			t.Errorf("Get %s: %v", id, err)
		}
	}
}

func TestPassphraseFileChecks(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good", "hunter2\n", 0o600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		path string
		ok   bool
		msg  string
	}{
		"good":      {good, true, ""},
		"group":     {write("group", "x", 0o640), false, "other users"},
		"symlink":   {link, false, "not a regular file"},
		"empty":     {write("empty", "\n", 0o600), false, "empty"},
		"oversized": {write("big", strings.Repeat("x", 2000), 0o600), false, "larger"},
		"missing":   {filepath.Join(dir, "nope"), false, "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			opts, err := filestore.OptionsFromEnv(func(string) (string, bool) { return tc.path, true })
			if tc.ok != (err == nil) || (!tc.ok && !strings.Contains(err.Error(), tc.msg)) {
				t.Fatalf("err = %v, want ok=%v containing %q", err, tc.ok, tc.msg)
			}
			if tc.ok && len(opts) != 1 {
				t.Errorf("options = %d", len(opts))
			}
			if err != nil && strings.Contains(err.Error(), "hunter2") {
				t.Error("error leaks the passphrase")
			}
		})
	}
	if opts, err := filestore.OptionsFromEnv(func(string) (string, bool) { return "", false }); err != nil || opts != nil {
		t.Errorf("unset: %v, %v", opts, err)
	}
}

func TestSealSkipsARecordRemovedMeanwhile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	plain := sealed(t, dir, "")
	putSecret(t, plain, "a")
	putSecret(t, plain, "b")
	s := sealed(t, dir, "pw")
	if err := s.Remove(context.Background(), "a", true); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Seal(context.Background()); err != nil || n != 1 {
		t.Fatalf("Seal = %d, %v, want 1", n, err)
	}
}

func TestSealWithAWrongPassphraseFailsEvenWhenAllRecordsAreEncrypted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	putSecret(t, sealed(t, dir, "right"), "a")
	n, err := sealed(t, dir, "wrong").Seal(context.Background())
	if !errors.Is(err, filestore.ErrWrongPassphrase) || n != 0 {
		t.Fatalf("Seal = %d, %v, want ErrWrongPassphrase", n, err)
	}
	if n, err := sealed(t, dir, "right").Seal(context.Background()); err != nil || n != 0 {
		t.Fatalf("Seal with the right passphrase = %d, %v, want 0, nil", n, err)
	}
}

// A record the store cannot read back (it refuses files over 8 MiB) must be refused when it is
// written, and the previous record stays.
func TestOversizedRecordIsRefusedAtWrite(t *testing.T) {
	for name, pass := range map[string]string{"plain": "", "encrypted": "pw"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "accounts")
			s := sealed(t, dir, pass)
			putSecret(t, s, "a")
			before, _ := os.ReadFile(filepath.Join(dir, "a.account"))
			big := account.Credentials{Files: map[string][]byte{"big": bytes.Repeat([]byte("x"), 7<<20)}} // base64 in JSON: ~9.3 MiB
			_, err := s.Put(context.Background(), account.Account{ID: "a", Provider: "cli:codex"}, &big, account.PutReplace)
			if !errors.Is(err, account.ErrInvalidAccount) {
				t.Fatalf("Put = %v, want ErrInvalidAccount", err)
			}
			if after, _ := os.ReadFile(filepath.Join(dir, "a.account")); !bytes.Equal(before, after) {
				t.Error("the previous record was replaced")
			}
			if _, _, err := s.Get(context.Background(), "a"); err != nil {
				t.Errorf("Get after the refused Put: %v", err)
			}
		})
	}
}
