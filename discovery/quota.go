package discovery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// QuotaRunner is a Runner that can also read quotas; *run.Runner is one.
type QuotaRunner interface {
	QuotaVerified(profileRef, version string) (bool, error)
	ReadQuota(ctx context.Context, req run.ModelsRequest) (*run.QuotaResult, error)
}

var _ QuotaRunner = (*run.Runner)(nil)

// QuotaReport is what a CLI said about one login's quota.
type QuotaReport struct {
	AccountID string
	CLI       string
	Version   string
	// At is when the CLI was asked.
	At     time.Time
	Limits []cli.QuotaLimit
}

// Quota asks the account's CLI how much quota is used, now. Nothing is stored and nothing follows
// from the answer: no cooldown, no quarantine and no other order of selection. It does not wait for
// a login in use.
//
// Errors: account.ErrNotFound, cli.ErrUnsupported (this CLI or version cannot be asked; nothing was
// started), ErrBusy, ErrUnavailable, a *cli.ModelProbeError, or
// account.ErrCredentialWriteBack. Whether the caller may ask is for the host to check.
func (s *Service) Quota(ctx context.Context, accountID string) (QuotaReport, error) {
	acc, _, err := s.cfg.Accounts.Get(ctx, accountID)
	if err != nil {
		return QuotaReport{}, fmt.Errorf("discovery: %w", err)
	}
	login, ok := LoginOf(acc)
	runner, canRead := s.cfg.Runner.(QuotaRunner)
	if !ok || !canRead {
		return QuotaReport{}, fmt.Errorf("discovery: %w: the quota cannot be read", cli.ErrUnsupported)
	}
	// "" is no version: it only says whether the CLI has a reading at all.
	if _, err := runner.QuotaVerified(acc.Profile, ""); err != nil {
		return QuotaReport{}, fmt.Errorf("discovery: %w", err)
	}
	version, err := s.cfg.Runner.CLIVersion(ctx, s.target(acc))
	if err != nil {
		return QuotaReport{}, versionError(ctx, err)
	}
	verified, err := runner.QuotaVerified(acc.Profile, version)
	if err != nil {
		return QuotaReport{}, fmt.Errorf("discovery: %w", err)
	}
	if !verified {
		return QuotaReport{}, fmt.Errorf("discovery: %w: reading the quota is not verified for %s %s", cli.ErrUnsupported, login.CLI, version)
	}
	lease, err := s.lease(ctx, login, true)
	if err != nil {
		return QuotaReport{}, err
	}
	report := QuotaReport{AccountID: login.AccountID, CLI: login.CLI, Version: version, At: s.cfg.Now()}
	var readErr error
	err = account.UseLease(ctx, s.cfg.Accounts, s.cfg.Runner, lease, s.cfg.Logger, func(ctx context.Context) account.Use {
		var use account.Use
		if now, ok := LoginOf(lease.Account); !ok || now != login {
			readErr = ErrReplaced
			return use
		}
		var res *run.QuotaResult
		res, readErr = runner.ReadQuota(ctx, run.ModelsRequest{
			CLITarget: s.target(acc), LeaseID: lease.ID,
			CredentialFiles: lease.Creds.FileStrings(), CredentialEnv: lease.Creds.Env, Limits: s.cfg.Limits,
		})
		if res != nil {
			use.UpdatedFiles = res.UpdatedCredentialFiles
			report.Version, report.Limits = res.Version, res.Limits
		}
		// Even a login that the CLI calls dead is left alone: only a run or a check decides that.
		use.Outcome.Success = readErr == nil
		use.Outcome.Uncertain = errors.Is(readErr, sandbox.ErrNotStopped)
		return use
	})
	if err := errors.Join(err, readErr); err != nil {
		return QuotaReport{}, err
	}
	return report, nil
}

// lease takes the login of one account for a probe, without waiting for it.
func (s *Service) lease(ctx context.Context, login Login, inspect bool) (*account.Lease, error) {
	lease, err := s.cfg.Accounts.Acquire(ctx, account.AcquireRequest{
		Provider: login.Domain, AccountID: login.AccountID, LeaseTTL: s.cfg.Limits.Timeout + leaseMargin,
		Holder: s.holder(ctx), Inspect: inspect,
	})
	var none *account.NoAccountError
	switch {
	case errors.As(err, &none) && none.Busy:
		return nil, ErrBusy
	case errors.As(err, &none):
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	case err != nil:
		return nil, fmt.Errorf("discovery: %w", err)
	}
	return lease, nil
}
