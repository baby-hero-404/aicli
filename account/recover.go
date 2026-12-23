package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// RecoveryRunner is the part of *run.Runner a Recoverer uses.
type RecoveryRunner interface {
	Checker
	Holder(ctx context.Context) (sandbox.Holder, error)
	Reclaim(ctx context.Context, leaseID string) (map[string]string, error)
	Discard(ctx context.Context, leaseID string) error
}

var _ RecoveryRunner = (*run.Runner)(nil)

const (
	// DefaultRecoverySettle is how long a login must stay Uncertain before it is touched. A worker
	// renews every DefaultLeaseTTL/4, so one that was only suspended has reported back by then.
	DefaultRecoverySettle = DefaultLeaseTTL / 2
	// recoveryTTL is how long one recovery is exclusive, recoveryTimeout how long it may work.
	recoveryTTL     = 10 * time.Minute
	recoveryTimeout = 8 * time.Minute
)

// Recoverer brings Uncertain logins back into use after a crash, without a new sign-in where that
// is safe. For each login lent to a run at this Runner's Holder it stops what is left of the run,
// stores the login files the CLI last wrote and then runs the profile's auth check. Only a passed
// check of a profile with AuthCheckDetectsSpentLogin makes the login usable; in every other case
// it stays Uncertain until someone signs in again. janitor runs it periodically.
type Recoverer struct {
	Store  Store
	Runner RecoveryRunner
	// CheckBase returns where a login check runs (workspace, image) and a cleanup.
	CheckBase func(ctx context.Context) (run.Request, func(), error)
	// Settle defaults to DefaultRecoverySettle. Make it longer than a quarter of Pool.LeaseTTL.
	Settle time.Duration
	// Logger receives the outcome per account, never credentials; nil means slog.Default().
	Logger *slog.Logger

	mu sync.Mutex
	// done holds, per account ID, the login generation this Recoverer can do no more for.
	done map[string]string
	// provenCheck replaces the profile's own claim (tests).
	provenCheck func(profile.Profile) bool
}

func (r *Recoverer) log() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

// RecoverLogins makes one pass and returns how many logins became usable again.
func (r *Recoverer) RecoverLogins(ctx context.Context) (int, error) {
	seen, err := r.uncertain(ctx)
	if err != nil || len(seen) == 0 {
		return 0, err
	}
	holder, err := r.Runner.Holder(ctx)
	if err != nil {
		return 0, fmt.Errorf("account: recover logins: %w", err)
	}
	settle := r.Settle
	if settle <= 0 {
		settle = DefaultRecoverySettle
	}
	if err := (&Pool{}).sleep(ctx, settle); err != nil {
		return 0, err
	}
	still, err := r.uncertain(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for id, generation := range still {
		if seen[id] != generation {
			continue
		}
		if ctx.Err() != nil {
			return n, errors.Join(append(errs, ctx.Err())...)
		}
		ok, err := r.recoverOne(ctx, id, generation, holder)
		if err != nil {
			errs = append(errs, fmt.Errorf("recover the login of %s: %w", id, err))
		}
		if ok {
			n++
			r.log().Info("account: recovered a login after a crash", "account_id", id)
		}
	}
	return n, errors.Join(errs...)
}

// uncertain returns the generation of every account worth a try, by ID.
func (r *Recoverer) uncertain(ctx context.Context) (map[string]string, error) {
	accs, err := r.Store.List(ctx, Filter{})
	if err != nil {
		return nil, fmt.Errorf("account: recover logins: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for _, a := range accs {
		if a.Uncertain && !a.Corrupt && r.done[a.ID] != a.Generation {
			out[a.ID] = a.Generation
		}
	}
	return out, nil
}

// giveUp leaves a login for a new sign-in and says why, once.
func (r *Recoverer) giveUp(id, generation, why string) {
	r.mu.Lock()
	if r.done == nil {
		r.done = map[string]string{}
	}
	r.done[id] = generation
	r.mu.Unlock()
	r.log().Warn("account: a login stays uncertain; sign in again to use it", "account_id", id, "reason", why)
}

func (r *Recoverer) recoverOne(ctx context.Context, id, generation string, holder sandbox.Holder) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, recoveryTimeout)
	defer cancel()
	rec, err := r.Store.ClaimRecovery(ctx, id, holder, recoveryTTL)
	switch {
	case errors.Is(err, ErrNotUncertain), errors.Is(err, ErrLeaseActive), errors.Is(err, ErrNotFound):
		return false, nil // someone else was faster
	case errors.Is(err, ErrHeldElsewhere):
		r.giveUp(id, generation, "the crashed run was on another machine or runtime, and only a recovery there can finish it")
		return false, nil
	case err != nil:
		return false, err
	}
	acc := rec.Lease.Account
	// Until the check takes the lease over, ending it leaves the login as it was found.
	release := func() {
		bg, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		if err := r.Store.Release(bg, id, rec.Lease.ID, acc.Revision, "", Outcome{}); err != nil {
			r.log().Warn("account: end a recovery", "account_id", id, "err", err)
		}
	}

	if len(rec.Runs) > 0 {
		creds, survived, err := r.reclaim(ctx, rec)
		if err != nil {
			release()
			return false, err
		}
		if !survived {
			release()
			r.giveUp(id, generation, "the login files of the crashed run are gone")
			return false, nil
		}
		rev, err := r.Store.SaveRecovered(ctx, id, rec.Lease.ID, acc.Revision, creds)
		if err != nil {
			release() // the files are still where the run left them
			return false, fmt.Errorf("store the recovered login files: %w", err)
		}
		rec.Lease.Account.Revision, acc.Revision = rev, rev
		if creds != nil {
			rec.Lease.Creds = *creds
		}
		for _, runID := range rec.Runs {
			if err := r.Runner.Discard(ctx, runID); err != nil {
				r.log().Warn("account: login files of a crashed run were stored but not deleted", "account_id", id, "err", err)
			}
		}
	}

	p, known := profileset.Lookup(acc.Profile)
	proven := p.AuthCheckDetectsSpentLogin
	if r.provenCheck != nil {
		proven = r.provenCheck(p)
	}
	switch {
	case acc.AuthInvalid:
		release()
		r.giveUp(id, generation, "the login is quarantined")
		return false, nil
	case !known || p.AuthCheckCommand == "" || p.CredentialProvider != acc.Provider || !proven:
		release()
		r.giveUp(id, generation, "no login check of this CLI is known to detect a spent token")
		return false, nil
	}
	base, cleanup, err := r.CheckBase(ctx)
	if err != nil {
		release()
		return false, fmt.Errorf("prepare the login check: %w", err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	status, err := checkLeased(ctx, r.Store, r.Runner, rec.Lease, p, acc.Profile, base, r.log())
	if status != CheckOK {
		return false, fmt.Errorf("login check: %s: %w", status, err)
	}
	after, _, err := r.Store.Get(context.WithoutCancel(ctx), id)
	if err != nil {
		return false, err
	}
	return !after.Uncertain, nil
}

// reclaim stops the abandoned runs and collects the login files they left. survived is false when
// a run left none, so that nobody knows what its CLI did with the token. creds is nil when the
// files are the stored ones.
func (r *Recoverer) reclaim(ctx context.Context, rec *Recovery) (creds *Credentials, survived bool, err error) {
	next, changed := rec.Lease.Creds.Clone(), false
	survived = true
	for _, runID := range rec.Runs {
		files, err := r.Runner.Reclaim(ctx, runID)
		if err != nil {
			return nil, false, err
		}
		survived = survived && len(files) > 0
		for name, content := range files {
			// Only files that were lent, and never an empty one: a CLI killed while writing.
			if old, lent := next.Files[name]; lent && content != "" && content != string(old) {
				next.Files[name], changed = []byte(content), true
			}
		}
	}
	if !changed {
		return nil, survived, nil
	}
	return &next, survived, nil
}
