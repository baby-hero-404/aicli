package account

import "github.com/baby-hero-404/aicli/profile"

// SetProvenCheck makes the auth check of every profile count as able to detect a spent token. No
// built-in profile has that proof yet, and outside tests nothing else can claim it.
func (r *Recoverer) SetProvenCheck() { r.provenCheck = func(profile.Profile) bool { return true } }
