package run

import (
	"encoding/json"
	"sort"
	"strings"
)

// minSecretLen is the shortest value taken as a secret to scrub: shorter strings ("true", a
// port, a small number) would blank ordinary text.
const minSecretLen = 8

// valueRedactor removes exact secret values from text, on top of the shape-based RedactSecrets,
// which cannot know a value that has no recognizable shape (an opaque refresh token, an
// account ID). The values of a run are its credential variables and the string values inside
// its login files.
type valueRedactor struct{ secrets []string }

// newValueRedactor collects the values to remove: every CredentialEnv value, and for each login
// file its whole trimmed content plus every string inside it when it is JSON.
func newValueRedactor(credentialEnv, credentialFiles map[string]string) *valueRedactor {
	seen := map[string]bool{}
	add := func(s string) {
		if len(s) >= minSecretLen {
			seen[s] = true
		}
	}
	for _, v := range credentialEnv {
		if v != "" {
			seen[v] = true
		}
	}
	for _, c := range credentialFiles {
		add(strings.TrimSpace(c))
		var v any
		if json.Unmarshal([]byte(c), &v) == nil {
			walkStrings(v, add)
		}
	}
	r := &valueRedactor{}
	for s := range seen {
		r.secrets = append(r.secrets, s)
	}
	// Longest first, so a value that contains another is removed whole.
	sort.Slice(r.secrets, func(i, j int) bool { return len(r.secrets[i]) > len(r.secrets[j]) })
	return r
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

// redact returns s without any collected value and without secret-shaped strings. A nil
// redactor only applies the shapes.
func (r *valueRedactor) redact(s string) string {
	if r != nil {
		for _, secret := range r.secrets {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	return RedactSecrets(s)
}
