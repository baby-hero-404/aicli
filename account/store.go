package account

import (
	"context"
	"time"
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
// one that has since been refreshed.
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
	// Renew extends a lease to now+ttl and returns the new expiry; ErrLeaseLost if it expired.
	Renew(ctx context.Context, id, leaseID string, ttl time.Duration) (time.Time, error)
	// SaveCredentials replaces the credentials of the leased account when its revision is still
	// expectedRev (else ErrRevisionConflict) and returns the new revision.
	SaveCredentials(ctx context.Context, id, leaseID string, expectedRev uint64, creds Credentials) (newRev uint64, err error)
	// Release ends a lease and records its outcome (see Outcome); model is the model the run
	// named, or empty.
	Release(ctx context.Context, id, leaseID string, expectedRev uint64, model string, out Outcome) error
	// Remove deletes an account; ErrLeaseActive if it has unexpired leases and force is false.
	Remove(ctx context.Context, id string, force bool) error
}
