package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
)

// Runner is the part of *run.Runner a Pool uses.
type Runner interface {
	Run(ctx context.Context, req run.Request) (*run.Result, error)
	OneShot(ctx context.Context, req run.OneShotRequest) (*run.OneShotResult, error)
}

var _ Runner = (*run.Runner)(nil)

// Target is a profile and, optionally, a model a Pool may run a stateless call on. Accounts are
// matched through the profile's credential provider and the model.
type Target struct {
	Profile string
	Model   string
}

// Pool runs CLIs on accounts of a Store: it leases an account, runs, keeps a login the CLI
// refreshed, records cooldowns and quarantines a dead login. It owns waiting: a Store never
// blocks.
type Pool struct {
	Store  Store
	Runner Runner
	// Targets are the profile/model pairs OneShot tries, in order.
	Targets []Target
	// LeaseTTL defaults to DefaultLeaseTTL; the lease is renewed every LeaseTTL/4.
	LeaseTTL time.Duration
	// DefaultCooldown defaults to DefaultCooldown.
	DefaultCooldown time.Duration
	// Now is the clock (nil: time.Now). Sleep waits d or until ctx ends (nil: a timer); tests
	// replace it.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
	// Routing orders the accounts of a call made for a Subject (see Routing).
	Routing Routing
	// OnLease, if set, is called with each lease right after it is taken and before the CLI
	// starts, so a caller can register the lent credentials for redaction. It must not keep
	// the lease's credentials.
	OnLease func(*Lease)
}

func (p *Pool) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Pool) ttl() time.Duration {
	if p.LeaseTTL > 0 {
		return p.LeaseTTL
	}
	return DefaultLeaseTTL
}

func (p *Pool) cooldown() time.Duration {
	if p.DefaultCooldown > 0 {
		return p.DefaultCooldown
	}
	return DefaultCooldown
}

func (p *Pool) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// providerOf returns the credential provider of a profile ref.
func providerOf(ref string) (string, error) {
	prof, ok := profile.Lookup(ref)
	if !ok || prof.CredentialProvider == "" {
		return "", fmt.Errorf("%w: profile %q has no credential provider", run.ErrInvalidRequest, ref)
	}
	return prof.CredentialProvider, nil
}

// maxFailovers bounds how many accounts one OneShot call tries.
const maxFailovers = 16

// Wait between attempts when every account is busy: 100 ms doubling to 2 s, with +-20% jitter.
const (
	backoffStart = 100 * time.Millisecond
	backoffMax   = 2 * time.Second
)

func jitter(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// acquire tries each target in order and returns the first lease it gets, so an idle account of a
// later target is used while an earlier one is busy. When every target is busy it waits and tries
// again until ctx ends. Otherwise it fails at once with the most useful *NoAccountError: quota
// (with the earliest RetryAfter) if any target was cooling down, else auth.
func (p *Pool) acquire(ctx context.Context, targets []Target, o RunOptions) (*Lease, Target, error) {
	reqs := make([]AcquireRequest, len(targets))
	for i, t := range targets {
		provider, err := providerOf(t.Profile)
		if err != nil {
			return nil, Target{}, err
		}
		reqs[i] = AcquireRequest{
			Provider: provider, Model: t.Model, AccountID: o.AccountID, LeaseTTL: p.ttl(),
			Subject: o.Subject, Routing: p.Routing, Prefer: o.Prefer,
		}
	}
	wait := backoffStart
	for {
		var busy bool
		var quota *NoAccountError
		for i, req := range reqs {
			lease, err := p.Store.Acquire(ctx, req)
			if err == nil {
				return lease, targets[i], nil
			}
			var na *NoAccountError
			if !errors.As(err, &na) {
				return nil, Target{}, err
			}
			switch {
			case na.Busy:
				busy = true
			case na.Kind == KindQuota && (quota == nil || na.RetryAfter.Before(quota.RetryAfter)):
				quota = na
			}
		}
		if !busy {
			if quota != nil {
				return nil, Target{}, quota
			}
			return nil, Target{}, &NoAccountError{Kind: KindAuth}
		}
		if err := p.sleep(ctx, jitter(wait)); err != nil {
			return nil, Target{}, err
		}
		wait = min(wait*2, backoffMax)
	}
}

// leased is what one call on a lease reports back.
type leased struct {
	outcome Outcome
	updated map[string]string // login files the CLI rewrote, HOME-relative path -> content
}

// lend runs call with the lease's credentials, renewing the lease meanwhile. It then keeps a
// refreshed login and releases the lease with the call's outcome. A lost lease stops the call
// and is reported as ErrLeaseLost: the state of the login is unknown, so nothing is saved.
func (p *Pool) lend(ctx context.Context, l *Lease, model string, call func(ctx context.Context, files map[string]string, env map[string]string) (leased, error)) error {
	if p.OnLease != nil {
		p.OnLease(l)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu      sync.Mutex
		lostErr error
	)
	renewDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		tick := time.NewTicker(p.ttl() / 4)
		defer tick.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-tick.C:
				if _, err := p.Store.Renew(runCtx, l.Account.ID, l.ID, p.ttl()); err != nil && runCtx.Err() == nil {
					mu.Lock()
					lostErr = err
					mu.Unlock()
					cancel()
					return
				}
			}
		}
	}()

	files := make(map[string]string, len(l.Creds.Files))
	for k, v := range l.Creds.Files {
		files[k] = string(v)
	}
	res, callErr := call(runCtx, files, l.Creds.Env)
	cancel()
	<-renewDone

	mu.Lock()
	lost := lostErr
	mu.Unlock()
	// Storing and releasing must happen even when the caller gave up: the CLI may have redeemed
	// the old token already.
	bg, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	if lost != nil {
		_ = p.Store.Release(bg, l.Account.ID, l.ID, l.Account.Revision, model, res.outcome)
		return fmt.Errorf("%w: %v", ErrLeaseLost, lost)
	}
	rev := l.Account.Revision
	var saveErr error
	if len(res.updated) > 0 {
		creds := l.Creds.Clone()
		if creds.Files == nil {
			creds.Files = map[string][]byte{}
		}
		for k, v := range res.updated {
			creds.Files[k] = []byte(v)
		}
		if newRev, err := p.Store.SaveCredentials(bg, l.Account.ID, l.ID, rev, creds); err != nil {
			res.outcome.CredentialWriteBackFailed = true
			saveErr = fmt.Errorf("%w: %v", ErrCredentialWriteBack, err)
		} else {
			rev = newRev
		}
	}
	relErr := p.Store.Release(bg, l.Account.ID, l.ID, rev, model, res.outcome)
	switch {
	case callErr != nil:
		return callErr
	case saveErr != nil:
		return saveErr
	case relErr != nil:
		return fmt.Errorf("account: release lease: %w", relErr)
	}
	return nil
}

// OneShotRequest is a stateless text call; the profile and model come from Pool.Targets.
type OneShotRequest struct {
	Prompt         string
	OutputSchema   json.RawMessage
	Env            map[string]string
	Timeout        time.Duration // the budget of the whole call including waits and failovers
	MaxOutputBytes int64
	// Effort is the reasoning effort (run.OneShotRequest.Effort); every target's profile must
	// accept it.
	Effort string
	// Subject, when set, limits the call to the accounts it may use (see AcquireRequest).
	Subject *Subject
}

// OneShot runs one stateless call on the first target that has an account, and on quota or a
// confirmed dead login moves on to the next healthy account and then the next target, all inside
// one deadline (Timeout, default run.DefaultOneShotTimeout). It never retries a timeout, a
// cancel, a lost lease or any other failure. Exhaustion is a result, not an error: quota (with
// RetryAfter) beats auth; a deadline while waiting is ErrorKind timeout.
func (p *Pool) OneShot(ctx context.Context, req OneShotRequest) (*run.OneShotResult, error) {
	if len(p.Targets) == 0 {
		return nil, fmt.Errorf("%w: the pool has no targets", run.ErrInvalidRequest)
	}
	budget := req.Timeout
	if budget <= 0 {
		budget = run.DefaultOneShotTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	start := p.now()

	for attempt := 1; ; attempt++ {
		lease, target, err := p.acquire(ctx, p.Targets, RunOptions{Subject: req.Subject})
		if err != nil {
			return p.exhausted(ctx, err, start)
		}
		var res *run.OneShotResult
		err = p.lend(ctx, lease, target.Model, func(ctx context.Context, files, env map[string]string) (leased, error) {
			var callErr error
			res, callErr = p.Runner.OneShot(ctx, run.OneShotRequest{
				Profile: target.Profile, Prompt: req.Prompt, Model: target.Model, Effort: req.Effort, OutputSchema: req.OutputSchema,
				CredentialFiles: files, CredentialEnv: env, Env: req.Env,
				Timeout: time.Until(deadline), MaxOutputBytes: req.MaxOutputBytes,
			})
			if res == nil {
				return leased{}, callErr
			}
			return leased{outcome: p.oneShotOutcome(res), updated: res.UpdatedCredentialFiles}, callErr
		})
		if err != nil {
			if errors.Is(err, ErrLeaseLost) {
				return &run.OneShotResult{ErrorKind: run.ErrorKindError, SafeError: "the account lease was lost"}, err
			}
			return res, err
		}
		retry := res.ErrorKind == run.ErrorKindQuota || (res.ErrorKind == run.ErrorKindAuth && res.AuthInvalidConfirmed)
		// The cap guards against a store whose cooldowns end at once (a reset time already
		// past): without it the same account would be tried again until the deadline.
		if !retry || attempt >= maxFailovers {
			return res, nil
		}
	}
}

// oneShotOutcome translates a call's result into what the account should record.
func (p *Pool) oneShotOutcome(res *run.OneShotResult) Outcome {
	out := Outcome{Success: res.Success}
	switch res.ErrorKind {
	case run.ErrorKindQuota:
		out.QuotaExceeded = true
		out.CooldownUntil = res.RetryAfter
		if out.CooldownUntil.IsZero() {
			out.CooldownUntil = p.now().Add(p.cooldown())
		}
	case run.ErrorKindAuth:
		out.AuthInvalidConfirmed = res.AuthInvalidConfirmed
	}
	return out
}

// exhausted turns a failure to get a lease into OneShot's result.
func (p *Pool) exhausted(ctx context.Context, err error, start time.Time) (*run.OneShotResult, error) {
	res := &run.OneShotResult{Duration: p.now().Sub(start)}
	var na *NoAccountError
	switch {
	case errors.Is(err, context.Canceled):
		res.ErrorKind, res.SafeError = run.ErrorKindTimeout, "cancelled"
		return res, context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		res.ErrorKind, res.SafeError = run.ErrorKindTimeout, "timed out waiting for an account"
		return res, nil
	case errors.As(err, &na) && na.Kind == KindQuota:
		res.ErrorKind, res.SafeError, res.RetryAfter = run.ErrorKindQuota, "every matching account has reached its limit", na.RetryAfter
		return res, nil
	case errors.As(err, &na):
		res.ErrorKind, res.SafeError = run.ErrorKindAuth, "no account with a working login"
		return res, nil
	}
	return nil, err
}

// Run is RunWith pinned to accountID ("" lets the pool choose).
func (p *Pool) Run(ctx context.Context, req run.Request, accountID string) (*run.Result, string, error) {
	return p.RunWith(ctx, req, RunOptions{AccountID: accountID})
}

// RunOptions chooses the account of a RunWith call.
type RunOptions struct {
	// AccountID pins one account (an explicit choice, or the owner of a session being resumed).
	AccountID string
	// Prefer is taken first when it is eligible, else the pool chooses (a sticky preference).
	Prefer string
	// Subject limits the call to the accounts it may use; nil means no limit.
	Subject *Subject
}

// RunWith runs one agentic or resumed turn on an account. It leases once and never replays a
// started turn on another account or model: whatever the CLI did on the first one is not undone.
// Request.CredentialFiles and CredentialEnv must be empty: the account supplies them. With no
// account to lease it returns a *NoAccountError. It returns the ID of the account used.
func (p *Pool) RunWith(ctx context.Context, req run.Request, o RunOptions) (*run.Result, string, error) {
	if len(req.CredentialFiles) > 0 || len(req.CredentialEnv) > 0 {
		return nil, "", fmt.Errorf("%w: the pool supplies the credentials", run.ErrInvalidRequest)
	}
	lease, _, err := p.acquire(ctx, []Target{{Profile: req.Profile, Model: req.Model}}, o)
	if err != nil {
		return nil, "", err
	}
	var res *run.Result
	err = p.lend(ctx, lease, req.Model, func(ctx context.Context, files, env map[string]string) (leased, error) {
		r := req
		r.CredentialFiles, r.CredentialEnv = files, env
		var callErr error
		res, callErr = p.Runner.Run(ctx, r)
		if res == nil {
			return leased{}, callErr
		}
		out := Outcome{Success: res.Success, QuotaExceeded: res.QuotaExceeded, AuthInvalidConfirmed: res.AuthInvalidConfirmed}
		if res.QuotaExceeded {
			wait := res.QuotaCooldown
			if wait <= 0 {
				wait = p.cooldown()
			}
			out.CooldownUntil = p.now().Add(wait)
		}
		return leased{outcome: out, updated: res.UpdatedCredentialFiles}, callErr
	})
	return res, lease.Account.ID, err
}
