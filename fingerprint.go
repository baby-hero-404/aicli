package aicli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// fingerprint identifies what a list of choices was made from, without telling it.
func fingerprint(who caller, parts []string) string {
	// Strings, numbers and maps of them always marshal, and maps in the order of their keys.
	b, _ := json.Marshal(struct {
		User  string
		Perms any
		Parts []string
	}{who.subject.UserID, who.perms, parts})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}
