package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// snapshot returns every file below dir with its content, mode and time of change.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content := ""
		if !d.IsDir() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			content = string(b)
		}
		out[path] = info.Mode().String() + info.ModTime().String() + content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func same(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for path, x := range before {
		if after[path] != x {
			t.Errorf("%s: %s was changed or removed", what, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s: %s was added", what, path)
		}
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// oldInstallation writes what an installation of the previous generation leaves on disk: records
// without a marker.
func oldInstallation(t *testing.T, dir string) {
	t.Helper()
	write(t, filepath.Join(dir, "accounts", "a.json"), `{"account":{"ID":"a","Provider":"cli:codex","Revision":1},"creds":{"Env":{"K":"k"}}}`)
	write(t, filepath.Join(dir, "state", "sessions", "openai_codex", "c1", ".codex", "sessions", "r.jsonl"), "{}\n")
}

// The cutover: a new installation beside an old one, used and cleaned up, then a return to the old one.
func TestCutoverAndRollback(t *testing.T) {
	old := t.TempDir()
	oldInstallation(t, old)
	before := snapshot(t, old)

	h := newHost(t, "true")
	fresh := filepath.Dir(h.config)
	h.run("models", "refresh", "x")
	code, id := h.run("conversation", "create", "--task", "repo")
	if code != exitOK {
		t.Fatal(h.stderr)
	}
	id = strings.TrimSpace(id)
	h.want(exitOK, "re: one", "", "conversation", "send", id, "one")
	same(t, "the old installation after the cutover", before, snapshot(t, old))

	// A new command that is pointed at the old roots by mistake refuses them and changes nothing.
	config, err := os.ReadFile(h.config)
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"accounts", "state"} {
		wrong := filepath.Join(t.TempDir(), "config.json")
		write(t, wrong, strings.Replace(string(config), filepath.Join(fresh, root), filepath.Join(old, root), 1))
		right := h.config
		h.config = wrong
		if code, _ := h.run("ask", "hi"); code == exitOK {
			t.Errorf("the old %s was used", root)
		}
		h.config = right
		same(t, "the old "+root, before, snapshot(t, old))
	}

	// The return to the old roots leaves the new history where it is, for a later cutover.
	h.want(exitOK, "re: two", "", "conversation", "send", id, "two")
}

// Every store of the new installation refuses a place that something else wrote to.
func TestStoresRefuseUnknownPlaces(t *testing.T) {
	for _, place := range []string{"accounts", "state/models", "state/routing", "state/conversations", "state/sessions"} {
		for name, files := range map[string]map[string]string{
			"unmarked":        {"left.json": "{}"},
			"another kind":    {".aicli-format": `{"kind":"something","version":1}`},
			"another version": {".aicli-format": `{"kind":"accounts","version":99}`},
		} {
			t.Run(strings.ReplaceAll(place, "/", "_")+"/"+name, func(t *testing.T) {
				h := newHost(t, "true")
				dir := filepath.Join(filepath.Dir(h.config), filepath.FromSlash(place))
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
				for file, content := range files {
					write(t, filepath.Join(dir, file), content)
				}
				before := snapshot(t, dir)
				if code, _ := h.run("ask", "hi"); code != exitUsageErr {
					t.Errorf("exit %d: %s", code, h.stderr)
				}
				same(t, place, before, snapshot(t, dir))
			})
		}
	}
}
