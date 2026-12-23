package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
)

const (
	maxCredentialBytes = 1 << 20
	// minSecretLen is the shortest string value taken from a login file as a secret to scrub. Shorter
	// values ("true", "Bearer", ids of a few characters) would blank ordinary words in the output.
	minSecretLen = 8
	redacted     = "[REDACTED]"
	// minEnvSecretLen is the shortest credential environment value that is scrubbed by value.
	minEnvSecretLen = 4

	writeBackDisabled  = "disabled"
	writeBackUnchanged = "unchanged"
	writeBackWritten   = "written"
	writeBackSkipped   = "skipped: host file changed"
	writeBackFailed    = "failed"
)

// credFile is one login file read from the host.
type credFile struct {
	rel     string // relative to HOME, slash separated, as in profile.CredentialFiles
	path    string // absolute host path
	content string
	sum     [sha256.Size]byte
	mode    fs.FileMode
}

// readCredentials reads the profile's login files under home, by their alias when there is one. Each must be a regular file that is
// not a symlink. Error messages carry the path, never any content.
func readCredentials(home string, p profile.Profile) ([]credFile, error) {
	out := make([]credFile, 0, len(p.CredentialFiles))
	for _, rel := range p.CredentialFiles {
		path := p.CredentialPath(home, rel)
		st, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("login file %s is missing: log in to the CLI on this host first", path)
		case err != nil:
			return nil, fmt.Errorf("login file %s: %w", path, err)
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("login file %s is not a regular file (symlinks are refused)", path)
		case st.Size() > maxCredentialBytes:
			return nil, fmt.Errorf("login file %s is larger than %d bytes", path, maxCredentialBytes)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read login file %s: %w", path, err)
		}
		if strings.TrimSpace(string(b)) == "" {
			return nil, fmt.Errorf("login file %s is empty", path)
		}
		out = append(out, credFile{rel: rel, path: path, content: string(b), sum: sha256.Sum256(b), mode: st.Mode().Perm()})
	}
	return out, nil
}

func credentialMap(creds []credFile) map[string]string {
	m := make(map[string]string, len(creds))
	for _, c := range creds {
		m[c.rel] = c.content
	}
	return m
}

func credNames(creds []credFile) []string {
	names := make([]string, len(creds))
	for i, c := range creds {
		names[i] = c.rel
	}
	return names
}

func newTaskID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "aicli-run-" + hex.EncodeToString(b[:])
}

// scrubber removes the exact secret values of the login files from text, on top of the
// shape-based run.RedactSecrets (which cannot know a value that has no recognizable shape).
type scrubber struct{ secrets []string }

func newScrubber(creds []credFile, values ...string) *scrubber {
	seen := map[string]bool{}
	for _, v := range values {
		// A value the caller named as a credential is scrubbed whole, whatever its length.
		if len(v) >= minEnvSecretLen {
			seen[v] = true
		}
	}
	add := func(s string) {
		if len(s) >= minSecretLen && !seen[s] {
			seen[s] = true
		}
	}
	for _, c := range creds {
		add(strings.TrimSpace(c.content))
		var v any
		if json.Unmarshal([]byte(c.content), &v) == nil {
			walkStrings(v, add)
		}
	}
	s := &scrubber{}
	for k := range seen {
		s.secrets = append(s.secrets, k)
	}
	// Longest first, so a value that contains another is removed whole.
	sort.Slice(s.secrets, func(i, j int) bool { return len(s.secrets[i]) > len(s.secrets[j]) })
	return s
}

func walkStrings(v any, f func(string)) {
	switch t := v.(type) {
	case string:
		f(t)
	case []any:
		for _, e := range t {
			walkStrings(e, f)
		}
	case map[string]any:
		for _, e := range t {
			walkStrings(e, f)
		}
	}
}

// addCredentials adds the secret values of a login lent by an account store. It must be called
// before anything is scrubbed concurrently, which a Pool's OnLease hook guarantees.
func (s *scrubber) addCredentials(c account.Credentials) {
	seen := map[string]bool{}
	for _, secret := range s.secrets {
		seen[secret] = true
	}
	add := func(v string, min int) {
		if len(v) >= min && !seen[v] {
			seen[v] = true
			s.secrets = append(s.secrets, v)
		}
	}
	for _, v := range c.Env {
		add(v, minEnvSecretLen)
	}
	for _, content := range c.Files {
		add(strings.TrimSpace(string(content)), minSecretLen)
		var v any
		if json.Unmarshal(content, &v) == nil {
			walkStrings(v, func(leaf string) { add(leaf, minSecretLen) })
		}
	}
	sort.Slice(s.secrets, func(i, j int) bool { return len(s.secrets[i]) > len(s.secrets[j]) })
}

// Scrub returns s without any login value and without secret-shaped strings.
func (s *scrubber) Scrub(text string) string {
	for _, secret := range s.secrets {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	return run.RedactSecrets(text)
}

// writeBack replaces a host login file with the content the CLI rewrote, only when the host file
// is still exactly what was read at the start (the host's own CLI may have refreshed it too).
// The check and the rename are not one atomic step; the window is a few microseconds.
func writeBack(creds []credFile, updated map[string]string) string {
	status := writeBackUnchanged
	for _, c := range creds {
		content, ok := updated[c.rel]
		if !ok || content == c.content {
			continue
		}
		cur, err := os.ReadFile(c.path)
		if err != nil || sha256.Sum256(cur) != c.sum {
			if status != writeBackFailed {
				status = writeBackSkipped
			}
			continue
		}
		if err := replaceFile(c.path, []byte(content), c.mode); err != nil {
			status = writeBackFailed
			continue
		}
		if status == writeBackUnchanged {
			status = writeBackWritten
		}
	}
	return status
}

// replaceFile writes content to path through a temporary file in the same directory and a rename.
func replaceFile(path string, content []byte, mode fs.FileMode) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".aicli-run-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
