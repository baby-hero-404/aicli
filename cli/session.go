package cli

import (
	"encoding/json"
	"regexp"
	"slices"
)

// SessionKeeper declares which files under a profile's state directories hold one session, so that it
// can go on under another login of the same CLI. Login files are never among them.
type SessionKeeper interface {
	// SessionFiles picks, from the HOME-relative paths of all files there are, the ones of a session.
	SessionFiles(sessionID string, names []string) []string
	// SessionText returns everything that a session file says, unpacked. It fails for a file that it
	// cannot read completely.
	SessionText(name string, content []byte) (string, error)
}

// SecretDescriber declares what the secrets in a CLI's login look like, so that they can be found in
// text after the login itself is gone.
type SecretDescriber interface {
	// SecretFormats match whole secrets, also inside other text.
	SecretFormats() []*regexp.Regexp
	// LoginSecrets returns the secret values of a login file, or false when it cannot tell them.
	LoginSecrets(name string, content []byte) ([]string, bool)
}

// SecretFormats returns the declared formats of an adapter's secrets.
func SecretFormats(a Adapter) []*regexp.Regexp {
	if d, ok := a.(SecretDescriber); ok {
		return d.SecretFormats()
	}
	return nil
}

// SecretsCovered reports whether every secret value of a login matches a declared format.
func SecretsCovered(a Adapter, files, env map[string]string) bool {
	d, ok := a.(SecretDescriber)
	if !ok {
		return false
	}
	formats := d.SecretFormats()
	covered := func(v string) bool {
		for _, re := range formats {
			if loc := re.FindStringIndex(v); loc != nil && loc[0] == 0 && loc[1] == len(v) {
				return true
			}
		}
		return false
	}
	for _, v := range env {
		if !covered(v) {
			return false
		}
	}
	for name, content := range files {
		values, ok := d.LoginSecrets(name, []byte(content))
		if !ok {
			return false
		}
		for _, v := range values {
			if !covered(v) {
				return false
			}
		}
	}
	return true
}

// JSONSecrets returns every text in a JSON login file but what is under the public fields, for
// SecretDescriber.LoginSecrets. A field that nobody knew yet thus counts as a secret, and unless it looks
// like one of the SecretFormats, the login is not covered. It returns false for anything but JSON.
func JSONSecrets(content []byte, public ...string) ([]string, bool) {
	var file any
	if json.Unmarshal(content, &file) != nil {
		return nil, false
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			if t != "" {
				out = append(out, t)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for name, e := range t {
				if !slices.Contains(public, name) {
					walk(e)
				}
			}
		}
	}
	walk(file)
	return out, true
}
