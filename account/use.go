package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"
)

// bookkeepingTimeout bounds what must be stored after a CLI ran, even if the caller gave up.
const bookkeepingTimeout = 30 * time.Second

// Use is what a CLI did with a leased login.
type Use struct {
	// UpdatedFiles are the login files it rewrote, HOME-relative path -> content.
	UpdatedFiles map[string]string
	Outcome      Outcome
}

// UseLease runs fn, which may start one CLI with the leased login, then stores the login files the
// CLI rewrote and releases the lease. It does so whatever fn's outcome is and even when ctx has
// ended, because the token a rewritten file replaces may be spent. It does not renew the lease: take
// one that outlives fn. Pool does more, for runs of any length. runner is what fn starts the CLI
// with; if it is a *run.Runner, or has the same Discard, the files it kept are deleted at the end.
// log gets what changed about the login (see Pool.Logger) and may be nil.
//
// The error wraps ErrCredentialWriteBack when the new files could not be stored. It is another one
// when the lease could not be released. Either way the account becomes Uncertain, unless its login
// was replaced meanwhile (ErrLeaseLost).
func UseLease(ctx context.Context, s Store, runner any, lease *Lease, log *slog.Logger, fn func(ctx context.Context) Use) (err error) {
	id, rev := lease.Account.ID, lease.Account.Revision
	use := Use{Outcome: Outcome{Uncertain: true}} // if fn panics
	defer func() {
		bg, stop := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
		defer stop()
		saveErr := err
		rerr := s.Release(bg, id, lease.ID, rev, "", use.Outcome)
		if rerr != nil {
			err = errors.Join(err, fmt.Errorf("account: release lease: %w", rerr))
		}
		logState(ctx, log, ending{lease: lease, outcome: use.Outcome, updated: len(use.UpdatedFiles) > 0, saveErr: saveErr, relErr: rerr})
		if len(use.UpdatedFiles) > 0 && !use.Outcome.Uncertain {
			discard(bg, s, runner, lease, log, err == nil)
		}
	}()
	use = fn(ctx)
	if len(use.UpdatedFiles) == 0 {
		return nil
	}
	creds := lease.Creds.Clone()
	if creds.Files == nil {
		creds.Files = map[string][]byte{}
	}
	for name, content := range use.UpdatedFiles {
		creds.Files[name] = []byte(content)
	}
	bg, stop := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
	defer stop()
	next, err := s.SaveCredentials(bg, id, lease.ID, rev, creds)
	if err != nil {
		use.Outcome.Success, use.Outcome.CredentialWriteBackFailed = false, true
		return fmt.Errorf("%w: %w", ErrCredentialWriteBack, err)
	}
	rev = next
	return nil
}

// discard deletes the login files that the runtime kept for a lease whose process has ended. settled
// means that the store has them and the lease is released. If not, they are what a recovery needs,
// unless the login they belong to is gone.
func discard(ctx context.Context, s Store, runner any, lease *Lease, log *slog.Logger, settled bool) {
	r, ok := runner.(interface {
		Discard(ctx context.Context, leaseID string) error
	})
	if !ok {
		return
	}
	if !settled {
		now, _, err := s.Get(ctx, lease.Account.ID)
		if gone := errors.Is(err, ErrNotFound) || err == nil && now.Generation != lease.Account.Generation; !gone {
			return
		}
	}
	if err := r.Discard(ctx, lease.ID); err != nil && !errors.Is(err, sandbox.ErrCannotReclaim) {
		leaseLogger(ctx, log, lease).Warn("account: login files of a finished run were not deleted", "err", err)
	}
}
