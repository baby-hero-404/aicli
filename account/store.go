package account

import (
	"context"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"
)

// Store keeps accounts and lends their credentials. An implementation must make each method
// atomic per account and be safe for concurrent use, also by several processes if it is shared
// (a database, or a directory). account/storetest holds the scenarios every implementation
// must pass.
//
// Revision changes only when the credentials or their trust change: every Put, SaveCredentials,
// and a Release that sets AuthInvalid. Acquire, Renew, LastSelectedAt, lease bookkeeping and
// cooldowns never change it, so concurrent runs of an API-key account all release against the
// revision they acquired. A Release with a stale revision still frees its lease and records
// cooldowns; it only skips the quarantine, so a failure seen with an old login cannot disable
// one that has since been refreshed. A Release of a lease on a login that was replaced meanwhile
// (another Generation) only frees the lease. Release alone writes Account.Quota: windows that its
// report does not name keep their last state, PutUpdate keeps all of it and a new login clears it.
//
// A lease on an API key simply stops counting when it expires. A lease on login files that expires
// without a Release makes the account Uncertain and it is not leased again: the CLI may still be
// running, or may have redeemed a token that was never stored. Its own holder can still Renew,
// SaveCredentials and Release it, which ends that state, because nobody else was given the files.
// ClaimRecovery takes that right away. After it, the state ends with a PutReplace of a new login,
// or when the recovery's lease is released with Outcome.Success after SaveRecovered: every run
// is then stopped, its files are stored and they passed a login check. The lease must be stored before Acquire
// returns the files.
type Store interface {
	// List returns the accounts, in ID order. A record that cannot be parsed is listed with
	// Corrupt set.
	List(ctx context.Context, filter Filter) ([]Account, error)
	// Get returns an account and a copy of its credentials; ErrNotFound if there is none.
	Get(ctx context.Context, id string) (Account, Credentials, error)
	// Put creates or changes an account (see PutMode) and returns the new revision.
	Put(ctx context.Context, acc Account, creds *Credentials, mode PutMode) (newRev uint64, err error)
	// Acquire leases the best eligible account without blocking: eligible accounts are ranked by
	// Priority, then least recently selected. It returns *NoAccountError when there is none.
	Acquire(ctx context.Context, req AcquireRequest) (*Lease, error)
	// Renew extends a lease to now+ttl and returns the new expiry; ErrLeaseLost if it ended.
	Renew(ctx context.Context, id, leaseID string, ttl time.Duration) (time.Time, error)
	// SaveCredentials replaces the credentials of the leased account when its revision is still
	// expectedRev (else ErrRevisionConflict) and returns the new revision.
	SaveCredentials(ctx context.Context, id, leaseID string, expectedRev uint64, creds Credentials) (newRev uint64, err error)
	// Release ends a lease and records its outcome (see Outcome); model is the model the run
	// named, or empty.
	Release(ctx context.Context, id, leaseID string, expectedRev uint64, model string, out Outcome) error
	// ClaimRecovery starts recovering an Uncertain account whose runs all happened at holder, for
	// ttl. While the returned lease lives nobody else can claim (ErrLeaseActive); the leases of the
	// abandoned runs end for good. It fails with ErrNotUncertain or ErrHeldElsewhere.
	ClaimRecovery(ctx context.Context, id string, holder sandbox.Holder, ttl time.Duration) (*Recovery, error)
	// SaveRecovered records under a recovery's lease that all of Recovery.Runs are stopped, and
	// replaces the credentials unless creds is nil (they were unchanged), in one step. Errors and
	// the result are those of SaveCredentials.
	SaveRecovered(ctx context.Context, id, leaseID string, expectedRev uint64, creds *Credentials) (newRev uint64, err error)
	// Remove deletes an account; ErrLeaseActive if it has unexpired leases and force is false.
	Remove(ctx context.Context, id string, force bool) error
}
