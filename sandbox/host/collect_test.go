//go:build linux || darwin

package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

func writeAged(t *testing.T, path string, size int, content string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if err := os.Truncate(path, int64(size)); err != nil { // sparse
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestCollect(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	writeAged(t, outside, 0, "secret", 0)
	for name, tc := range map[string]struct {
		make func(t *testing.T, home, dir string)
		want string
		err  bool
	}{
		"no directory": {func(*testing.T, string, string) {}, "", false},
		"newest last, in subdirectories, without empty files": {func(t *testing.T, _, dir string) {
			writeAged(t, filepath.Join(dir, "a", "new"), 0, "new", time.Minute)
			writeAged(t, filepath.Join(dir, "b", "old"), 0, "old", time.Hour)
			writeAged(t, filepath.Join(dir, "empty"), 0, "", 0)
		}, "old new", false},
		"links are not followed": {func(t *testing.T, _, dir string) {
			writeAged(t, filepath.Join(dir, "own"), 0, "own", time.Minute)
			if err := errors.Join(os.Symlink(outside, filepath.Join(dir, "file")), os.Symlink(filepath.Dir(outside), filepath.Join(dir, "dir"))); err != nil {
				t.Fatal(err)
			}
		}, "own", false},
		"the directory is a link out of HOME": {func(t *testing.T, _, dir string) {
			if err := errors.Join(os.MkdirAll(filepath.Dir(dir), 0o700), os.Symlink(filepath.Dir(outside), dir)); err != nil {
				t.Fatal(err)
			}
		}, "", true},
		"only the newest eight": {func(t *testing.T, _, dir string) {
			for i := range maxCollectedFiles + 2 {
				writeAged(t, filepath.Join(dir, strconv.Itoa(i)), 0, strconv.Itoa(i), time.Duration(i)*time.Minute)
			}
		}, "7 6 5 4 3 2 1 0", false},
		"nothing older than a file that is too much": {func(t *testing.T, _, dir string) {
			writeAged(t, filepath.Join(dir, "new"), 0, "new", time.Minute)
			writeAged(t, filepath.Join(dir, "big"), maxCollectedBytes, "", time.Hour)
			writeAged(t, filepath.Join(dir, "old"), 0, "old", 2*time.Hour)
		}, "new", false},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, ".cli", "pictures")
			tc.make(t, home, dir)
			got, err := collect(home, dir)
			var s []string
			for _, b := range got {
				s = append(s, string(b))
			}
			if strings.Join(s, " ") != tc.want || (err != nil) != tc.err {
				t.Errorf("collect = %q, %v; want %q", s, err, tc.want)
			}
		})
	}
}

func TestRun_CollectDirMustBeInsideHome(t *testing.T) {
	rt := newRuntime(t)
	for _, dir := range []string{"/etc", "relative", "HOME", "HOME/../../x"} {
		req := shReq(t, "true")
		l, err := rt.Layout(req)
		if err != nil {
			t.Fatal(err)
		}
		req.CollectDir = strings.Replace(dir, "HOME", l.Home, 1)
		if _, err := rt.Run(context.Background(), req); err == nil {
			t.Errorf("%s: collected", dir)
		}
	}
}

// The image profile over the real host runtime: refused unless the operator allows it, still tied to the
// pinned version, and its pictures come back although the run's HOME is gone.
func TestRunnerImageProfile(t *testing.T) {
	const ref = "openai_codex_image"
	p, _ := profileset.Lookup(ref)
	bin := t.TempDir()
	fake := func(version string) {
		writeFakeBinary(t, filepath.Join(bin, "codex"), `#!/bin/sh
if [ "$1" = --version ]; then echo "codex-cli `+version+`"; exit 0; fi
cat > /dev/null
d="$HOME/`+p.ImageDir+`/thread"; mkdir -p "$d"; printf picture > "$d/ig_1.png"
echo '{"type":"item.completed","item":{"id":"i","type":"tool_call","tool":"image_generation"}}'
echo '{"type":"turn.completed"}'
`, version)
	}
	paint := func(change func(*Config)) (*Runtime, *run.OneShotResult, error) {
		rt := newRuntime(t, guarded, func(c *Config) { c.PATH = bin + ":" + defaultPATH }, change)
		res, err := (&run.Runner{Runtime: rt}).OneShot(t.Context(), run.OneShotRequest{Profile: ref, Prompt: "a cat"})
		return rt, res, err
	}
	allow := func(c *Config) { c.AllowImageTool = true }

	fake(pintest.Version(ref))
	if _, _, err := paint(func(*Config) {}); !errors.Is(err, ErrToolsNotAllowed) || !strings.Contains(err.Error(), "AllowImageTool") {
		t.Errorf("not allowed: %v", err)
	}
	rt, res, err := paint(allow)
	if err != nil || !res.Success || len(res.Images) != 1 || string(res.Images[0]) != "picture" {
		t.Fatalf("OneShot = %+v, %v", res, err)
	}
	assertRunDirGone(t, rt)

	// Allowing pictures allows no other profile with tools.
	req := shReq(t, "true")
	req.Profile = "openai_codex"
	if _, err := rt.Run(t.Context(), req); !errors.Is(err, ErrToolsNotAllowed) || !strings.Contains(err.Error(), "AllowTools ") {
		t.Errorf("a job profile: %v", err)
	}
	// Nor another release, which may have other tools.
	fake("9.9.9")
	if _, res, err := paint(allow); !errors.Is(err, run.ErrVersionMismatch) || res != nil {
		t.Errorf("another version: %+v, %v", res, err)
	}
	if _, err := rt.Run(t.Context(), sandbox.CommandRequest{TaskID: "direct", Workspace: t.TempDir(), Profile: ref, Command: []string{"codex", "exec"}}); !errors.Is(err, ErrToolsNotAllowed) {
		t.Errorf("another version without the runner: %v", err)
	}
}
