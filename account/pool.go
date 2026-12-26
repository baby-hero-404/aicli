package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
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
	// Logger gets one record when a run changes the state of a login (a cooldown, a quarantine, a
	// login that is now Uncertain or was refreshed) or had to wait for one. A record holds IDs,
	// never credentials. nil discards.
	Logger *slog.Logger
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
	prof, ok := profileset.Lookup(ref)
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
// (with the earliest RetryAfter) if any target was cooling down, else uncertain, else auth.
func (p *Pool) acquire(ctx context.Context, targets []Target, o RunOptions) (*Lease, Target, error) {
	reqs := make([]AcquireRequest, len(targets))
	for i, t := range targets {
		provider, err := providerOf(t.Profile)
		if err != nil {
			return nil, Target{}, err
		}
		reqs[i] = AcquireRequest{
			Provider: provider, Model: t.Model, QuotaGroup: p.quotaGroup(t.Profile, t.Model), AccountID: o.AccountID, LeaseTTL: p.ttl(),
			Subject: o.Subject, Routing: p.Routing, Prefer: o.Prefer,
		}
	}
	holder := holderOf(ctx, p.Runner)
	for i := range reqs {
		reqs[i].Holder = holder
	}
	wait, start, waited := backoffStart, time.Now(), false
	for {
		var busy, uncertain bool
		var quota *NoAccountError
		for i, req := range reqs {
			lease, err := p.Store.Acquire(ctx, req)
			if err == nil {
				if waited {
					logWait(ctx, p.Logger, lease, time.Since(start))
				}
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
			case na.Kind == KindUncertain:
				uncertain = true
			}
		}
		if !busy {
			switch {
			case quota != nil:
				return nil, Target{}, quota
			case uncertain:
				return nil, Target{}, &NoAccountError{Kind: KindUncertain}
			}
			return nil, Target{}, &NoAccountError{Kind: KindAuth}
		}
		waited = true
		if err := p.sleep(ctx, jitter(wait)); err != nil {
			logWait(ctx, p.Logger, nil, time.Since(start))
			return nil, Target{}, err
		}
		wait = min(wait*2, backoffMax)
	}
}

// quotaGroup names the limit that the provider of a profile lets model share with others, if the runner
// knows it.
func (p *Pool) quotaGroup(profile, model string) string {
	r, ok := p.Runner.(interface {
		Adapter(profileRef string) cli.Adapter
	})
	if !ok || model == "" {
		return ""
	}
	return cli.PolicyOf(r.Adapter(profile), model).QuotaGroup
}

// holderOf returns where runner runs things, or the zero Holder when it cannot say; a crashed
// run's login then needs a new sign-in.
func holderOf(ctx context.Context, runner any) sandbox.Holder {
	r, ok := runner.(interface {
		Holder(ctx context.Context) (sandbox.Holder, error)
	})
	if !ok {
		return sandbox.Holder{}
	}
	h, err := r.Holder(ctx)
	if err != nil {
		return sandbox.Holder{}
	}
	return h
}

// leased is what one call on a lease reports back.
type leased struct {
	outcome Outcome
	updated map[string]string // login files the CLI rewrote, HOME-relative path -> content
	// wholeLogin: the CLI said that its limit is not only the model's.
	wholeLogin bool
}

// lend runs call with the lease's credentials, renewing the lease meanwhile. It then keeps a
// refreshed login and releases the lease with the call's outcome. A lost lease stops the call and
// is reported as ErrLeaseLost, and login files then become Uncertain. So they do when the call
// could not stop its process (sandbox.ErrNotStopped) or a refreshed login could not be stored.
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
		renewed := time.Now()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-tick.C:
				_, err := p.Store.Renew(runCtx, l.Account.ID, l.ID, p.ttl())
				if err == nil {
					renewed = time.Now()
					continue
				}
				// A store that cannot be reached for a moment costs nothing while the lease lasts.
				gone := errors.Is(err, ErrLeaseLost) || errors.Is(err, ErrNotFound)
				if runCtx.Err() == nil && (gone || time.Since(renewed) >= p.ttl()) {
					mu.Lock()
					lostErr = err
					mu.Unlock()
					cancel()
					return
				}
			}
		}
	}()

	res, callErr := call(runCtx, l.Creds.FileStrings(), l.Creds.Env)
	cancel()
	<-renewDone

	mu.Lock()
	lost := lostErr
	mu.Unlock()
	running := errors.Is(callErr, sandbox.ErrNotStopped)
	res.outcome.Uncertain = lost != nil || running
	if res.wholeLogin {
		model = ""
	}
	saveErr, relErr := finish(ctx, p.Store, p.Runner, p.Logger, ending{lease: l, model: model, outcome: res.outcome, files: res.updated, lost: lost != nil, running: running})
	switch {
	case lost != nil:
		return fmt.Errorf("%w: %v", ErrLeaseLost, lost)
	case callErr != nil:
		// The run failed anyway; a login that was not stored must still be reported.
		return errors.Join(callErr, saveErr, relErr)
	}
	return errors.Join(saveErr, relErr)
}

// OneShotRequest is a stateless text call; the profile and model come from Pool.Targets.
type OneShotRequest struct {
	Prompt         string
	OutputSchema   json.RawMessage
	Env            map[string]string
	Timeout        time.Duration // the budget of the whole call including waits and failovers
	MaxOutputBytes int64
	// InputImages are pictures that an image profile starts from (run.OneShotRequest.InputImages).
	InputImages [][]byte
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
		res, err := p.OneShotOn(ctx, lease, target.Model, run.OneShotRequest{
			Profile: target.Profile, Prompt: req.Prompt, Model: target.Model, Effort: req.Effort, OutputSchema: req.OutputSchema, InputImages: req.InputImages,
			Env: req.Env, Timeout: time.Until(deadline), MaxOutputBytes: req.MaxOutputBytes,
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

// Lease takes a login for req without waiting. The pool fills in LeaseTTL, Holder and Routing; the
// caller must hand the lease to OneShotOn or RunOn, or release it.
func (p *Pool) Lease(ctx context.Context, req AcquireRequest) (*Lease, error) {
	req.LeaseTTL, req.Holder, req.Routing = p.ttl(), holderOf(ctx, p.Runner), p.Routing
	return p.Store.Acquire(ctx, req)
}

// OneShotOn runs one stateless call on a lease and ends the lease. It tries once. model is the name
// that the account's limits and cooldowns go by, whatever the CLI is told in req.Model. The account
// supplies the credentials.
func (p *Pool) OneShotOn(ctx context.Context, lease *Lease, model string, req run.OneShotRequest) (*run.OneShotResult, error) {
	var res *run.OneShotResult
	err := p.lend(ctx, lease, model, func(ctx context.Context, files, env map[string]string) (leased, error) {
		var callErr error
		req.CredentialFiles, req.CredentialEnv, req.LeaseID = files, env, lease.ID
		res, callErr = p.Runner.OneShot(ctx, req)
		if res == nil {
			return leased{}, callErr
		}
		out := p.oneShotOutcome(res)
		if res.QuotaScope == cli.QuotaScopeGroup {
			out.QuotaGroup = p.quotaGroup(req.Profile, model)
		}
		return leased{outcome: out, updated: res.UpdatedCredentialFiles, wholeLogin: res.QuotaScope == cli.QuotaScopeLogin}, callErr
	})
	return res, err
}

// RunOn runs one agentic turn on a lease and ends the lease. See OneShotOn for model.
func (p *Pool) RunOn(ctx context.Context, lease *Lease, model string, req run.Request) (*run.Result, error) {
	var res *run.Result
	err := p.lend(ctx, lease, model, func(ctx context.Context, files, env map[string]string) (leased, error) {
		req.CredentialFiles, req.CredentialEnv, req.LeaseID = files, env, lease.ID
		var callErr error
		res, callErr = p.Runner.Run(ctx, req)
		if res == nil {
			return leased{}, callErr
		}
		out := Outcome{Success: res.Success, QuotaExceeded: res.QuotaExceeded, AuthInvalidConfirmed: res.AuthInvalidConfirmed, Quota: quotaSnapshot(res.RateLimit, p.now())}
		if res.QuotaExceeded {
			wait := res.QuotaCooldown
			if wait <= 0 {
				wait = p.cooldown()
			}
			out.CooldownUntil = p.now().Add(wait)
			if res.QuotaScope == cli.QuotaScopeGroup {
				out.QuotaGroup = p.quotaGroup(req.Profile, model)
			}
		}
		return leased{outcome: out, updated: res.UpdatedCredentialFiles, wholeLogin: res.QuotaScope == cli.QuotaScopeLogin}, callErr
	})
	return res, err
}

// oneShotOutcome translates a call's result into what the account should record.
func (p *Pool) oneShotOutcome(res *run.OneShotResult) Outcome {
	out := Outcome{Success: res.Success, Quota: quotaSnapshot(res.RateLimit, p.now())}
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

func quotaSnapshot(rl *stream.RateLimit, now time.Time) *QuotaSnapshot {
	if rl == nil {
		return nil
	}
	snap := &QuotaSnapshot{
		ObservedAt:  now.UTC(),
		Status:      rl.Status,
		Type:        rl.Type,
		Utilization: rl.Utilization,
	}
	if rl.ResetsAt > 0 {
		snap.ResetsAt = time.Unix(rl.ResetsAt, 0).UTC()
	}
	if len(rl.Windows) > 0 {
		snap.Windows = make(map[string]QuotaWindow, len(rl.Windows))
		for k, w := range rl.Windows {
			qw := QuotaWindow{ObservedAt: snap.ObservedAt, Status: w.Status, Utilization: w.Utilization}
			if w.ResetsAt > 0 {
				qw.ResetsAt = time.Unix(w.ResetsAt, 0).UTC()
			}
			snap.Windows[k] = qw
		}
	}
	return snap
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
	case errors.As(err, &na) && na.Kind == KindUncertain:
		res.ErrorKind, res.SafeError = run.ErrorKindAuth, "the account must sign in again: a run did not account for its login"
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
	res, err := p.RunOn(ctx, lease, req.Model, req)
	return res, lease.Account.ID, err
}
