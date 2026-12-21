// Package account stores CLI logins (OAuth files or API keys) for several accounts and lends
// them out one run at a time. It has no user or tenant model and no database driver: an
// application plugs its own storage in behind Store, and account/filestore is a plain local
// directory implementation.
//
// A Store lends a login with a lease. A refresh-token file must never be used by two processes
// at once (a refresh redeems the old token), so an account that holds files allows one lease at a
// time. Pool picks accounts, renews the lease while the CLI runs, keeps a login the CLI refreshed,
// records cooldowns and quarantines a login that is provably dead.
package account

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Defaults.
const (
	// DefaultLeaseTTL is how long a lease lives without a renewal.
	DefaultLeaseTTL = 2 * time.Minute
	// DefaultCooldown is how long an account rests after a quota error that gave no reset time.
	DefaultCooldown = 5 * time.Minute
)

// Account is an account's metadata. Credentials are separate: see Credentials.
type Account struct {
	ID string
	// Provider is profile.Profile.CredentialProvider ("cli:codex", "cli:claude", ...). Profiles
	// of one vendor share a provider, so they share the one login record.
	Provider string
	// Profile is the profile ref aicli-auth used to log in and runs its auth check with.
	Profile string
	// Models restricts the account to these model names; empty means any model.
	Models   []string
	Priority int
	// MaxConcurrent is the number of simultaneous leases; 0 means unlimited. An account that
	// holds files always has 1.
	MaxConcurrent  int
	Disabled       bool
	AuthInvalid    bool
	CooldownUntil  time.Time
	ModelCooldowns map[string]time.Time
	// LastSelectedAt is set by Acquire.
	LastSelectedAt time.Time

	// Owner is the opaque ID of the user the account belongs to ("" for one an administrator or
	// the system created). Scope says who may lease it (see Subject.CanUse); empty means
	// ScopeGlobal, which is how records written before scopes existed behave. Groups are the
	// groups of a ScopeGroup account. Label is a display name.
	Owner  string
	Scope  Scope
	Groups []string
	Label  string
	// Revision changes only when the credentials or their trust change (see Store).
	Revision uint64

	// ActiveLeases is the number of unexpired leases when the record was read. Corrupt is set by
	// List for a record that cannot be parsed; only ID is then valid. Both are read-only.
	ActiveLeases int
	Corrupt      bool
}

// Credentials is a login: files the CLI reads from its HOME and/or API-key variables.
type Credentials struct {
	// Files maps a HOME-relative path (an entry of profile.Profile.CredentialFiles) to content.
	Files map[string][]byte
	// Env maps a credential variable name to its value.
	Env map[string]string
}

// Empty reports whether c holds nothing.
func (c Credentials) Empty() bool { return len(c.Files) == 0 && len(c.Env) == 0 }

// Clone returns a deep copy.
func (c Credentials) Clone() Credentials {
	out := Credentials{}
	if c.Files != nil {
		out.Files = make(map[string][]byte, len(c.Files))
		for k, v := range c.Files {
			out.Files[k] = append([]byte(nil), v...)
		}
	}
	if c.Env != nil {
		out.Env = make(map[string]string, len(c.Env))
		for k, v := range c.Env {
			out.Env[k] = v
		}
	}
	return out
}

// Lease is a login lent to one run.
type Lease struct {
	ID        string
	Account   Account
	Creds     Credentials
	ExpiresAt time.Time
}

// Filter selects accounts for List.
type Filter struct {
	// Provider limits the list to one provider; empty means all.
	Provider        string
	IncludeDisabled bool
}

// AcquireRequest asks for a lease.
type AcquireRequest struct {
	Provider string
	// Model is the model the run names, or empty. With a model, an account must allow it and not
	// be cooling down for it.
	Model string
	// AccountID pins one account (an explicit choice or the owner of a session to resume).
	AccountID string
	LeaseTTL  time.Duration
	// Subject, when set, limits the request to the accounts it may use (Subject.CanUse); the
	// others are invisible: never leased, never counted, and pinning one is ErrNotFound. Nil
	// means no visibility check, as before scopes existed.
	Subject *Subject
	// Routing orders the candidates of a request with a Subject (see Routing).
	Routing Routing
	// Prefer names an account to take first when it is eligible (the account of a
	// conversation's previous turn); it is a preference, not a pin.
	Prefer string
}

// Outcome is what a run did to its account.
type Outcome struct {
	Success       bool
	QuotaExceeded bool
	// CooldownUntil is when the quota resets; zero means DefaultCooldown from now.
	CooldownUntil time.Time
	// AuthInvalidConfirmed means the CLI said, in a vendor-specific way, that the login is dead.
	AuthInvalidConfirmed bool
	// CredentialWriteBackFailed means the CLI rewrote its login file and the new content could
	// not be stored: the stored token may already be redeemed.
	CredentialWriteBackFailed bool
}

// PutMode selects what Put does.
type PutMode int

// Values of PutMode.
const (
	// PutCreate fails with ErrExists if the ID exists; credentials are required.
	PutCreate PutMode = iota
	// PutReplace replaces metadata and credentials of an existing account (credentials
	// required) and clears AuthInvalid.
	PutReplace
	// PutUpdate replaces metadata only (credentials must be nil), checking Account.Revision.
	PutUpdate
)

// Errors.
var (
	ErrNotFound = errors.New("account: not found")
	ErrExists   = errors.New("account: already exists")
	// ErrInvalidAccount is a Put the store refuses: a bad ID, missing or unexpected credentials,
	// or MaxConcurrent above 1 for an account that holds files.
	ErrInvalidAccount = errors.New("account: invalid account")
	// ErrRevisionConflict is a PutUpdate or SaveCredentials with a stale revision.
	ErrRevisionConflict = errors.New("account: revision conflict")
	// ErrLeaseLost is a Renew, SaveCredentials or Release on an expired or unknown lease.
	ErrLeaseLost = errors.New("account: lease lost")
	// ErrLeaseActive is a Remove of an account with unexpired leases, without force.
	ErrLeaseActive = errors.New("account: account has active leases")
	// ErrCredentialWriteBack wraps the error of a SaveCredentials that Pool could not complete.
	ErrCredentialWriteBack = errors.New("account: could not store the refreshed login")
)

// NoAccountError is returned by Acquire when nothing can be leased right now.
type NoAccountError struct {
	// Busy: at least one otherwise usable account only lacks a free lease slot.
	Busy bool
	// Kind is "quota" when matching accounts are cooling down, else "auth" (no matching account,
	// or every one disabled or quarantined). Not set when Busy.
	Kind string
	// RetryAfter is the earliest end of a cooldown, for Kind "quota".
	RetryAfter time.Time
}

func (e *NoAccountError) Error() string {
	switch {
	case e.Busy:
		return "account: every usable account is in use"
	case e.Kind == "quota":
		return "account: every matching account is cooling down"
	}
	return "account: no usable account"
}

// Kinds of NoAccountError.
const (
	KindQuota = "quota"
	KindAuth  = "auth"
)

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Limits of the descriptive fields.
const (
	MaxLabelRunes = 64
	MaxOwnerBytes = 256
	MaxGroups     = 32
)

// ValidID reports whether id is acceptable as an account ID (and as a file name).
func ValidID(id string) bool { return idRe.MatchString(id) }

// ValidateForPut checks acc and creds for mode and returns acc with MaxConcurrent normalized.
// hasFiles says whether the account will hold files (creds for Create/Replace, the stored ones
// for Update).
func ValidateForPut(acc Account, creds *Credentials, mode PutMode, hasFiles bool) (Account, error) {
	if !ValidID(acc.ID) {
		return acc, fmt.Errorf("%w: id %q", ErrInvalidAccount, acc.ID)
	}
	if acc.Provider == "" {
		return acc, fmt.Errorf("%w: provider is required", ErrInvalidAccount)
	}
	if acc.MaxConcurrent < 0 {
		return acc, fmt.Errorf("%w: MaxConcurrent must not be negative", ErrInvalidAccount)
	}
	if err := validateAccess(acc); err != nil {
		return acc, err
	}
	switch {
	case mode == PutUpdate && creds != nil:
		return acc, fmt.Errorf("%w: PutUpdate takes no credentials", ErrInvalidAccount)
	case mode != PutUpdate && (creds == nil || creds.Empty()):
		return acc, fmt.Errorf("%w: credentials are required", ErrInvalidAccount)
	}
	if hasFiles {
		switch {
		case acc.MaxConcurrent == 0:
			acc.MaxConcurrent = 1
		case acc.MaxConcurrent > 1:
			return acc, fmt.Errorf("%w: an account that holds login files allows one lease", ErrInvalidAccount)
		}
	}
	return acc, nil
}
