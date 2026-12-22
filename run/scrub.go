package run

import (
	"regexp"
	"strings"
)

const removed = "[REDACTED]"

// Scrubber removes login secrets and identifiers from text that leaves the CLI they belong to. It
// finds values as they are; one that was encoded or reworded passes.
type Scrubber struct {
	values  []*valueRedactor
	formats []*regexp.Regexp
	ids     []string
}

// AddLogin adds the current values of one login.
func (s *Scrubber) AddLogin(files, env map[string]string) {
	s.values = append(s.values, newValueRedactor(env, files))
}

// AddFormats adds declared formats of secrets.
func (s *Scrubber) AddFormats(res ...*regexp.Regexp) { s.formats = append(s.formats, res...) }

// AddIDs adds exact strings, such as native session IDs.
func (s *Scrubber) AddIDs(ids ...string) {
	for _, id := range ids {
		if id != "" {
			s.ids = append(s.ids, id)
		}
	}
}

// Scrub returns text without anything that s knows, or that looks like a secret (RedactSecrets).
func (s *Scrubber) Scrub(text string) string { return RedactSecrets(s.known(text)) }

// Finds reports whether text holds something that s knows.
func (s *Scrubber) Finds(text string) bool { return s.known(text) != text }

func (s *Scrubber) known(text string) string {
	for _, id := range s.ids {
		text = strings.ReplaceAll(text, id, removed)
	}
	for _, v := range s.values {
		for _, secret := range v.secrets {
			text = strings.ReplaceAll(text, secret, removed)
		}
	}
	for _, re := range s.formats {
		text = re.ReplaceAllLiteralString(text, removed)
	}
	return text
}
