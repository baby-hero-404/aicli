package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Checker runs a profile's auth check; *run.Runner is one.
type Checker interface {
	Check(ctx context.Context, req run.Request) (*run.CheckResult, error)
}

var _ Checker = (*run.Runner)(nil)

// CheckStatus is the conclusion of Check.
type CheckStatus string

// Values of CheckStatus.
const (
	CheckOK          CheckStatus = "ok"
	CheckAuthInvalid CheckStatus = "auth_invalid"
	CheckError       CheckStatus = "error"
	CheckBusy        CheckStatus = "busy"
	CheckDisabled    CheckStatus = "disabled"
	CheckUncertain   CheckStatus = "uncertain"
)

var errUncertain = errors.New("a run did not account for this login, so its token may be spent: log in again")

// DefaultCheckBusyWait is how long Check waits for a run to free the account.
const DefaultCheckBusyWait = 30 * time.Second

// CheckRequest asks Check to test one account's login.
type CheckRequest struct {
	AccountID string
	// Profile is the profile whose auth check runs; "" means the account's Profile. It must
	// belong to the account's provider and have an auth check command.
	Profile string
	// Base carries where the check runs (Workspace, Image, TaskID, NetworkMode). Check sets
	// the profile, command, auth check and credentials. An API-key check gets bridge networking
	// when Base.NetworkMode is empty: it talks to the provider.
	Base run.Request
	// BusyWait bounds the wait while a run holds the account (default DefaultCheckBusyWait).
	BusyWait time.Duration
	// Sleep replaces the wait between attempts (tests).
	Sleep func(ctx context.Context, d time.Duration) error
	// Logger gets what the check changed about the login (see Pool.Logger); nil discards.
	Logger *slog.Logger
}

// Check leases the account (a check can refresh an OAuth token, so it must never run beside a
// real run), runs the profile's auth check, keeps a refreshed login and releases the lease with
// the outcome. Only a vendor-confirmed logout quarantines the account, and a check never clears
// a quarantine.
//
// A non-empty status means the check reached a conclusion; the error then explains any status
// other than CheckOK. An empty status means the request itself is wrong (unknown account:
// ErrNotFound; unusable profile: run.ErrInvalidRequest) or the store failed.
func Check(ctx context.Context, s Store, c Checker, req CheckRequest) (CheckStatus, error) {
	acc, _, err := s.Get(ctx, req.AccountID)
	if err != nil {
		return "", err
	}
	ref := req.Profile
	if ref == "" {
		ref = acc.Profile
	}
	p, ok := profileset.Lookup(ref)
	switch {
	case !ok:
		return "", fmt.Errorf("%w: unknown profile %q", run.ErrInvalidRequest, ref)
	case p.CredentialProvider != acc.Provider:
		return "", fmt.Errorf("%w: profile %q does not belong to the account's provider %s", run.ErrInvalidRequest, ref, acc.Provider)
	case p.AuthCheckCommand == "":
		return "", fmt.Errorf("%w: profile %q has no auth check command", run.ErrInvalidRequest, ref)
	}
	if acc.Disabled {
		return CheckDisabled, errors.New("the account is disabled")
	}
	if acc.AuthInvalid {
		return CheckAuthInvalid, errors.New("the account is quarantined: log in again")
	}
	if acc.Uncertain {
		return CheckUncertain, errUncertain
	}

	lease, status, err := acquireForCheck(ctx, s, acc, req, holderOf(ctx, c))
	if lease == nil {
		return status, err
	}
	return checkLeased(ctx, s, c, lease, p, ref, req.Base, req.Logger)
}

// checkLeased runs the auth check of profile p (ref) on a leased login, keeps a refreshed login
// and releases the lease with the outcome.
func checkLeased(ctx context.Context, s Store, c Checker, lease *Lease, p profile.Profile, ref string, base run.Request, log *slog.Logger) (CheckStatus, error) {
	r := base
	r.Profile, r.Command, r.AuthCheckCommand = ref, p.Command, p.AuthCheckCommand
	r.CredentialFiles, r.CredentialEnv, r.LeaseID = lease.Creds.FileStrings(), lease.Creds.Env, lease.ID
	if len(lease.Creds.Env) > 0 && r.NetworkMode == "" {
		r.NetworkMode = sandbox.NetworkModeBridge
	}
	var status CheckStatus
	var verdict error
	err := UseLease(ctx, s, c, lease, log, func(ctx context.Context) Use {
		res, checkErr := c.Check(ctx, r)
		var use Use
		if res != nil {
			use.UpdatedFiles = res.UpdatedCredentialFiles
		}
		switch {
		case checkErr != nil:
			use.Outcome.Uncertain = errors.Is(checkErr, sandbox.ErrNotStopped)
			status, verdict = CheckError, fmt.Errorf("the check could not run: %w", checkErr)
		case res.OK():
			use.Outcome.Success = true
			status = CheckOK
		case res.AuthInvalid:
			use.Outcome.AuthInvalidConfirmed = res.AuthInvalidConfirmed
			status, verdict = CheckAuthInvalid, errors.New("the login is not authenticated")
		default:
			status, verdict = CheckError, fmt.Errorf("the auth check was inconclusive (exit status %d)", res.ExitCode)
		}
		return use
	})
	switch {
	case errors.Is(err, ErrCredentialWriteBack):
		return CheckError, fmt.Errorf("the refreshed login could not be stored, so the account must log in again: %w", err)
	case err != nil:
		return CheckError, fmt.Errorf("the check could not be recorded: %w", errors.Join(err, verdict))
	}
	return status, verdict
}

// acquireForCheck leases acc, waiting while a run holds it. On failure the lease is nil and the
// status says why ("" for a store error).
func acquireForCheck(ctx context.Context, s Store, acc Account, req CheckRequest, holder sandbox.Holder) (*Lease, CheckStatus, error) {
	wait := req.BusyWait
	if wait <= 0 {
		wait = DefaultCheckBusyWait
	}
	sleep := req.Sleep
	if sleep == nil {
		sleep = (&Pool{}).sleep
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		lease, err := s.Acquire(ctx, AcquireRequest{Provider: acc.Provider, AccountID: acc.ID, LeaseTTL: DefaultLeaseTTL, Holder: holder})
		var na *NoAccountError
		switch {
		case err == nil:
			return lease, "", nil
		case errors.As(err, &na) && na.Busy:
			if err := sleep(waitCtx, 250*time.Millisecond); err != nil {
				if ctx.Err() != nil {
					return nil, "", ctx.Err()
				}
				return nil, CheckBusy, fmt.Errorf("a run has held the account for %s", wait)
			}
		case errors.As(err, &na) && na.Kind == KindUncertain:
			return nil, CheckUncertain, errUncertain
		case errors.As(err, &na):
			return nil, CheckError, fmt.Errorf("the account cannot be leased now (%v)", na)
		default:
			return nil, "", err
		}
	}
}
