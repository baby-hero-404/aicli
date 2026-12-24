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
	use := Use{Outcome: Outcome{Uncertain: true}} // if fn panics
	defer func() {
		saveErr, relErr := finish(ctx, s, runner, log, ending{lease: lease, outcome: use.Outcome, files: use.UpdatedFiles, running: use.Outcome.Uncertain})
		err = errors.Join(saveErr, relErr)
	}()
	use = fn(ctx)
	return nil
}

// finish ends a lease after its CLI ran: it stores the login files that the CLI rewrote, releases the
// lease with the outcome, tells the log, and lets the runtime delete what it kept. It does so even when ctx
// has ended, because the token that a rewritten file replaces may be spent. saveErr wraps
// ErrCredentialWriteBack.
func finish(ctx context.Context, s Store, runner any, log *slog.Logger, e ending) (saveErr, relErr error) {
	// Each step has its own time, so a slow store cannot use up that of the release.
	step := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
	}
	id, rev := e.lease.Account.ID, e.lease.Account.Revision
	// After a lost lease the store still decides: it takes the files only if nobody else can have
	// been given the login since, and they are what a recovery needs.
	if len(e.files) > 0 && (!e.lost || len(e.lease.Creds.Files) > 0) {
		creds := e.lease.Creds.Clone()
		if creds.Files == nil {
			creds.Files = map[string][]byte{}
		}
		for name, content := range e.files {
			creds.Files[name] = []byte(content)
		}
		bg, stop := step()
		next, err := s.SaveCredentials(bg, id, e.lease.ID, rev, creds)
		stop()
		if err != nil {
			e.outcome.Success, e.outcome.CredentialWriteBackFailed = false, true
			saveErr = fmt.Errorf("%w: %w", ErrCredentialWriteBack, err)
		} else {
			rev = next
		}
	}
	e.outcome.FilesStored = saveErr == nil && !e.running
	bg, stop := step()
	defer stop()
	if err := s.Release(bg, id, e.lease.ID, rev, e.model, e.outcome); err != nil {
		relErr = fmt.Errorf("account: release lease: %w", err)
	}
	e.saveErr, e.relErr = saveErr, relErr
	logState(ctx, log, e)
	if len(e.files) > 0 && !e.running {
		discard(bg, s, runner, e.lease, log, saveErr == nil && relErr == nil)
	}
	return saveErr, relErr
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
