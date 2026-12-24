// Package dispatch carries out a routing.Plan on an account.Pool: it takes a login for a candidate,
// checks it once more, runs, and decides whether another candidate may be tried. It holds the only
// retry loop; package account owns the leases, the login files and the cooldowns.
package dispatch

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/internal/diag"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Defaults of a Dispatcher.
const (
	DefaultGrace = 5 * time.Second
	DefaultLimit = 16

	pollFirst = 50 * time.Millisecond
	pollMax   = 500 * time.Millisecond
)

// Models is what a dispatcher asks about aliases; *discovery.Service is one.
type Models interface {
	CheckAlias(ctx context.Context, accountID, alias, modelID string) error
	AliasMoved(ctx context.Context, login discovery.Login, version, alias string) error
}

// Dispatcher tries candidates. Pool and Models are required; it is safe for concurrent use.
type Dispatcher struct {
	Pool   *account.Pool
	Models Models
	// Grace is how long a call waits, in total per provider, while all its logins there are in use.
	// Limit is how many times a stateless call may start a CLI. Zero means the default.
	Grace time.Duration
	Limit int
	// Logger gets one record per started CLI, and one per provider that was passed over; nil discards.
	Logger *slog.Logger
	// Now and Sleep are for tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// Call is one plan to carry out.
type Call struct {
	Plan    routing.Plan
	Subject *account.Subject
	// Prefer names an account to take first among equals.
	Prefer string
	// Domain returns the credential provider that serves a routing provider.
	Domain func(provider string) string
	// Recheck runs on the lease, right before the CLI starts: is this still permitted? Its error ends
	// the call.
	Recheck func(ctx context.Context, c routing.Candidate, a account.Account) error
}

// Route is where a call ended up.
type Route struct {
	Candidate routing.Candidate
	Login     account.Login
	// Version is the CLI version that was asked for.
	Version string
	// Attempts are the starts of a CLI for the call, in order.
	Attempts []Attempt
	// Dispatches counts how many times a CLI was started for the call.
	Dispatches int
	// ReportedModel is what the CLI said it ran, if it did.
	ReportedModel string
}

// Attempt is one start of a CLI. Model is the CLI's name for it, and Reason why the attempt failed; it is
// empty for an answer.
type Attempt struct {
	Provider, Model string
	Login           account.Login
	Reason          routing.Kind
	Started         time.Time
	Elapsed         time.Duration
}

// attempt is one start of a CLI and what became of it. fatal ends the call; retry is why another
// candidate may be tried.
type attempt struct {
	retry      routing.Kind // KindQuotaExhausted or KindAuthFailed
	fatal      error
	retryAfter time.Time
	reported   string
	unstarted  bool // it failed before the CLI was started
}

type tried struct {
	account.Login
	provider, model, effort string
}

// state is the bookkeeping of one call.
type state struct {
	*Dispatcher
	call     Call
	grace    map[string]time.Duration // left, by provider
	tried    map[tried]bool
	attempts []Attempt
	idle     time.Time // when the call began to look for its next login
	last     error     // of the last failed attempt
	at       Route     // of the last attempt

	quota, auth, busy, down, noCatalog, gone bool
	retryAt                                  time.Time
}

func (d *Dispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Dispatcher) sleep(ctx context.Context, t time.Duration) error {
	if d.Sleep != nil {
		return d.Sleep(ctx, t)
	}
	timer := time.NewTimer(t)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Dispatcher) limit() int {
	if d.Limit > 0 {
		return d.Limit
	}
	return DefaultLimit
}

// start tries the candidates until one attempt is final. once means that nothing may follow a started
// CLI, whatever came of it.
func (d *Dispatcher) start(ctx context.Context, call Call, once bool, do func(ctx context.Context, l *account.Lease, c routing.Candidate) attempt) (Route, error) {
	s := &state{Dispatcher: d, call: call, grace: map[string]time.Duration{}, tried: map[tried]bool{}, idle: d.now()}
	list := call.Plan.Candidates
	for from := 0; from < len(list); {
		to := from + 1
		for to < len(list) && list[to].SameBlock(list[from]) {
			to++
		}
		// Quality is only given up because quota ran out, not because a login is in use.
		if list[from].Relaxed.Tier && (!s.quota || s.busy) {
			from = to
			continue
		}
		route, done, err := s.block(ctx, list[from:to], once, do)
		if done {
			route.Attempts, route.Dispatches = s.attempts, len(s.attempts)
			return route, err
		}
		from = to
	}
	route := s.at // the last attempt; empty when there was none
	route.Attempts, route.Dispatches = s.attempts, len(s.attempts)
	return route, s.exhausted()
}

// block tries the candidates between which nothing is given up: whatever is free first, then what gets
// free within the grace period.
func (s *state) block(ctx context.Context, block []routing.Candidate, once bool, do func(context.Context, *account.Lease, routing.Candidate) attempt) (Route, bool, error) {
	provider := block[0].Provider
	if _, ok := s.grace[provider]; !ok {
		s.grace[provider] = s.Grace
		if s.Grace == 0 {
			s.grace[provider] = DefaultGrace
		}
	}
	poll := pollFirst
	for {
		busy := false
		var over routing.Kind // why a login was not taken in this round
		for _, c := range block {
			for {
				if err := ctx.Err(); err != nil {
					return Route{}, true, ended(err)
				}
				lease, err := s.lease(ctx, c)
				var none *account.NoAccountError
				if errors.As(err, &none) {
					busy = busy || none.Busy
					over = cmp.Or(s.note(none), over)
					break
				}
				if err != nil {
					return Route{}, true, failure(ctx, err)
				}
				route := Route{Candidate: c, Login: account.Login{AccountID: lease.Account.ID, Generation: lease.Account.Generation}}
				skip, err := s.check(ctx, c, lease)
				over = cmp.Or(skip, over)
				if err != nil {
					s.release(ctx, lease)
					return route, true, err
				}
				s.tried[s.key(c, route.Login)] = true
				if skip != "" {
					s.release(ctx, lease)
					continue
				}
				if len(s.attempts) >= s.limit() {
					// Usually untried sees this coming, but it cannot tell when the store fails.
					s.release(ctx, lease)
					return s.at, true, tooMany()
				}
				began := s.now()
				a := do(ctx, lease, c)
				if a.unstarted {
					return route, true, a.fatal
				}
				s.attempted(ctx, c, lease, began, a.fatal)
				route.ReportedModel = a.reported
				s.at = route
				s.moved(ctx, c, lease, a.reported)
				if a.retry == "" || once {
					return route, true, a.fatal
				}
				s.last = a.fatal
				switch a.retry {
				case routing.KindQuotaExhausted:
					s.quota = true
					s.retry(a.retryAfter)
				default:
					s.auth = true
				}
				if len(s.attempts) >= s.limit() && s.untried(ctx) {
					return route, true, tooMany()
				}
			}
		}
		if !busy {
			s.passedOver(ctx, provider, over)
			return Route{}, false, nil
		}
		if s.grace[provider] <= 0 {
			s.busy = true
			s.passedOver(ctx, provider, routing.KindBusy)
			return Route{}, false, nil
		}
		wait := min(time.Duration(float64(poll)*(0.8+0.4*rand.Float64())), s.grace[provider])
		began := s.now()
		if err := s.sleep(ctx, wait); err != nil {
			return Route{}, true, ended(err)
		}
		// The clock decides, but a wait never counts for nothing.
		s.grace[provider] -= max(s.now().Sub(began), wait)
		poll = min(poll*2, pollMax)
	}
}

// attempted keeps and logs what became of a started CLI.
func (s *state) attempted(ctx context.Context, c routing.Candidate, l *account.Lease, began time.Time, err error) {
	a := Attempt{
		Provider: c.Provider, Model: c.Model, Login: account.Login{AccountID: l.Account.ID, Generation: l.Account.Generation},
		Reason: routing.KindOf(err), Started: began, Elapsed: s.now().Sub(began),
	}
	s.attempts = append(s.attempts, a)
	level := slog.LevelInfo
	attrs := []slog.Attr{
		slog.Int("attempt", len(s.attempts)), slog.String("provider", a.Provider), slog.String("model", a.Model),
		slog.String("cli_version", c.Version(l.Account.ID)), slog.String("account_id", l.Account.ID), slog.String("lease_id", l.ID),
		slog.Int64("duration_ms", a.Elapsed.Milliseconds()), slog.Int64("lease_wait_ms", began.Sub(s.idle).Milliseconds()),
	}
	if err != nil {
		level = slog.LevelWarn
		attrs = append(attrs, slog.String("reason", string(a.Reason)))
		var known *routing.Error
		if errors.As(err, &known) {
			attrs = append(attrs, slog.String("detail", known.Detail)) // a fixed sentence or SafeError
			if known.Err != nil {
				attrs = append(attrs, slog.Any("err", known.Err)) // from aicli, a store or the runtime
			}
		}
	}
	s.logger(ctx).LogAttrs(ctx, level, "dispatch: attempt", attrs...)
	s.idle = s.now()
}

// passedOver logs why a provider's logins were left without starting a CLI on them. There is nothing to
// say about those that were all tried.
func (s *state) passedOver(ctx context.Context, provider string, why routing.Kind) {
	if why != "" {
		s.logger(ctx).Info("dispatch: passed over", "provider", provider, "reason", string(why), "lease_wait_ms", s.now().Sub(s.idle).Milliseconds())
	}
}

func (d *Dispatcher) logger(ctx context.Context) *slog.Logger {
	if d.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return diag.Logger(ctx, d.Logger)
}

func tooMany() error {
	return routing.Fail(routing.KindAttemptsExhausted, "too many failed attempts, with choices left")
}

// lease takes one of the candidate's logins that this call has not tried it on.
func (s *state) lease(ctx context.Context, c routing.Candidate) (*account.Lease, error) {
	logins := []account.Login{}
	for _, l := range c.Logins {
		if login := loginOf(l); !s.tried[s.key(c, login)] {
			logins = append(logins, login)
		}
	}
	if len(logins) == 0 {
		return nil, &account.NoAccountError{}
	}
	return s.Pool.Lease(ctx, account.AcquireRequest{
		Provider: s.call.Domain(c.Provider), Model: c.Model, QuotaGroup: c.QuotaGroup, Among: logins, Subject: s.call.Subject, Prefer: s.call.Prefer,
	})
}

func loginOf(l routing.LoginRef) account.Login {
	return account.Login{AccountID: l.AccountID, Generation: l.Generation}
}

func (s *state) key(c routing.Candidate, l account.Login) tried {
	return tried{l, c.Provider, c.Model, c.CLIEffort}
}

// check looks once more at what may have changed since the plan was made. skip, if not empty, is why the
// login is dropped for this candidate without counting an attempt.
func (s *state) check(ctx context.Context, c routing.Candidate, l *account.Lease) (skip routing.Kind, err error) {
	if s.call.Recheck != nil {
		if err := s.call.Recheck(ctx, c, l.Account); err != nil {
			return "", err
		}
	}
	if c.Alias == "" {
		return "", nil
	}
	err = s.Models.CheckAlias(ctx, l.Account.ID, c.Alias, c.Model)
	switch {
	case errors.Is(err, discovery.ErrAliasMoved):
		s.gone = true
		return routing.KindModelUnavailable, nil
	case errors.Is(err, discovery.ErrCatalogUnavailable):
		s.noCatalog = true
		return routing.KindCatalogUnavailable, nil
	case err != nil:
		return "", failure(ctx, err)
	}
	return "", nil
}

// moved notes that an alias ran another model than the list says.
func (s *state) moved(ctx context.Context, c routing.Candidate, l *account.Lease, reported string) {
	if c.Alias == "" || reported == "" || reported == c.Model {
		return
	}
	login, ok := discovery.LoginOf(l.Account)
	if !ok {
		return
	}
	// The answer stands whatever comes of this; the next check of the alias fails closed.
	_ = s.Models.AliasMoved(context.WithoutCancel(ctx), login, c.Version(l.Account.ID), c.Alias)
}

func (s *state) release(ctx context.Context, l *account.Lease) {
	bg, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	if err := s.Pool.Store.Release(bg, l.Account.ID, l.ID, l.Account.Revision, "", account.Outcome{}); err != nil {
		s.logger(ctx).Warn("dispatch: a login that was not used could not be given back", "account_id", l.Account.ID, "err", err)
	}
}

// note keeps why no login was to be had, and returns it; it is empty when that says nothing.
func (s *state) note(none *account.NoAccountError) routing.Kind {
	switch none.Kind {
	case account.KindQuota:
		s.quota = true
		s.retry(none.RetryAfter)
		return routing.KindQuotaExhausted
	case account.KindUncertain:
		s.down = true
		return routing.KindLoginUnavailable
	}
	return ""
}

func (s *state) retry(at time.Time) {
	if !at.IsZero() && (s.retryAt.IsZero() || at.Before(s.retryAt)) {
		s.retryAt = at
	}
}

// untried reports whether some candidate could still be started, now or once a login is free.
func (s *state) untried(ctx context.Context) bool {
	accounts := map[string]*account.Account{}
	now := s.now()
	for _, c := range s.call.Plan.Candidates {
		if c.Relaxed.Tier && (!s.quota || s.busy) {
			continue
		}
		for _, ref := range c.Logins {
			l := loginOf(ref)
			if s.tried[s.key(c, l)] {
				continue
			}
			a, ok := accounts[l.AccountID]
			if !ok {
				if got, _, err := s.Pool.Store.Get(ctx, l.AccountID); err == nil {
					a = &got
				}
				accounts[l.AccountID] = a
			}
			if a != nil && a.Generation == l.Generation && !a.Disabled && !a.AuthInvalid && !a.Uncertain &&
				!now.Before(a.RestsUntil(c.Model, c.QuotaGroup)) && (len(a.Models) == 0 || slices.Contains(a.Models, c.Model)) {
				return true
			}
		}
	}
	return false
}

// exhausted is the reason when nothing is left to try, the most useful one first.
func (s *state) exhausted() error {
	skipped := func(k routing.Kind) bool { return slices.Contains(s.call.Plan.Skipped, k) }
	switch {
	case s.busy:
		return routing.Fail(routing.KindBusy, "every matching login is in use")
	case s.quota:
		return &routing.Error{Kind: routing.KindQuotaExhausted, Detail: "every matching login has reached its limit", RetryAfter: s.retryAt, Err: s.last}
	case s.auth:
		return &routing.Error{Kind: routing.KindAuthFailed, Detail: "no matching login works", Err: s.last}
	case s.down || skipped(routing.KindLoginUnavailable):
		return routing.Fail(routing.KindLoginUnavailable, "every matching login must sign in again")
	case s.noCatalog || skipped(routing.KindCatalogUnavailable):
		return routing.Fail(routing.KindCatalogUnavailable, "no trusted model list for the matching logins")
	case s.gone:
		return routing.Fail(routing.KindModelUnavailable, "the model is no longer offered")
	}
	return routing.Fail(routing.KindLoginUnavailable, "every matching login is disabled or must sign in again")
}

// ended turns the end of a context into the call's error.
func ended(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &routing.Error{Kind: routing.KindTimeout, Detail: "the deadline was reached", Err: err}
	}
	return &routing.Error{Kind: routing.KindCancelled, Detail: "the call was cancelled", Err: err}
}

// failure turns an error of the machinery into the call's error.
func failure(ctx context.Context, err error) error {
	var known *routing.Error
	switch {
	case errors.As(err, &known):
		return err
	case errors.Is(err, account.ErrLeaseLost), errors.Is(err, account.ErrCredentialWriteBack), errors.Is(err, sandbox.ErrNotStopped):
		return &routing.Error{Kind: routing.KindInternal, Detail: "the login could not be kept safe", Err: err}
	case ctx.Err() != nil:
		return ended(ctx.Err())
	case errors.Is(err, run.ErrVersionMismatch):
		return &routing.Error{Kind: routing.KindUnsupportedCapability, Detail: "the CLI is another version now", Err: err}
	case errors.Is(err, context.DeadlineExceeded):
		return ended(err)
	case errors.Is(err, run.ErrInvalidRequest):
		return &routing.Error{Kind: routing.KindInternal, Detail: "the call could not be prepared", Err: err}
	}
	return &routing.Error{Kind: routing.KindCLIFailed, Detail: "the CLI could not run", Err: err}
}

// Text runs one stateless call. It returns a result only for an answer.
func (d *Dispatcher) Text(ctx context.Context, call Call, request func(routing.Candidate, account.Account) run.OneShotRequest) (*run.OneShotResult, Route, error) {
	var answer *run.OneShotResult
	var version string
	route, err := d.start(ctx, call, false, func(ctx context.Context, l *account.Lease, c routing.Candidate) attempt {
		req := request(c, l.Account)
		req.Model, req.Effort, req.EffortListed, req.CLIVersion = c.Name(), c.CLIEffort, c.CLIEffort != "", c.Version(l.Account.ID)
		if deadline, ok := ctx.Deadline(); ok {
			req.Timeout = time.Until(deadline)
		}
		version = req.CLIVersion
		res, err := d.Pool.OneShotOn(ctx, l, c.Model, req)
		a := attempt{}
		if res != nil {
			a.reported = res.ReportedModel
		}
		switch {
		case err != nil:
			a.fatal = failure(ctx, err)
		case res.Success:
			answer = res
		case res.ErrorKind == run.ErrorKindQuota:
			a.retry, a.retryAfter = routing.KindQuotaExhausted, res.RetryAfter
			if a.retryAfter.IsZero() {
				a.retryAfter = d.now().Add(account.DefaultCooldown)
			}
			a.fatal = &routing.Error{Kind: a.retry, Detail: res.SafeError, RetryAfter: a.retryAfter}
		case res.ErrorKind == run.ErrorKindAuth:
			a.fatal = routing.Fail(routing.KindAuthFailed, res.SafeError)
			if res.AuthInvalidConfirmed {
				a.retry = routing.KindAuthFailed
			}
		case res.ErrorKind == run.ErrorKindTimeout:
			a.fatal = routing.Fail(routing.KindTimeout, res.SafeError)
		case res.TooLarge:
			a.fatal = routing.Fail(routing.KindOutputLimit, res.SafeError)
		default:
			a.fatal = routing.Fail(routing.KindCLIFailed, res.SafeError)
		}
		return a
	})
	route.Version = version
	return answer, route, err
}

// Job runs one job with tools. Nothing follows a CLI that was started: what it did is not undone. The
// result can be non-nil beside an error.
func (d *Dispatcher) Job(ctx context.Context, call Call, request func(routing.Candidate, account.Account) (run.Request, error)) (*run.Result, Route, error) {
	var res *run.Result
	var version string
	route, err := d.start(ctx, call, true, func(ctx context.Context, l *account.Lease, c routing.Candidate) attempt {
		req, err := request(c, l.Account)
		if err != nil {
			(&state{Dispatcher: d}).release(ctx, l)
			return attempt{fatal: failure(ctx, err), unstarted: true}
		}
		req.Model, req.Effort, req.EffortListed, req.CLIVersion = c.Name(), c.CLIEffort, c.CLIEffort != "", c.Version(l.Account.ID)
		version = req.CLIVersion
		res, err = d.Pool.RunOn(ctx, l, c.Model, req)
		a := attempt{}
		if res != nil {
			a.reported = res.ReportedModel
		}
		if err != nil {
			a.fatal = failure(ctx, err)
		} else {
			a.fatal = JobError(res, d.now())
		}
		return a
	})
	route.Version = version
	return res, route, err
}

// JobError returns why a finished job failed, or nil.
func JobError(res *run.Result, now time.Time) error {
	if res.Success {
		return nil
	}
	e := routing.Fail(routing.KindCLIFailed, res.SafeError)
	switch {
	case res.QuotaExceeded:
		e.Kind = routing.KindQuotaExhausted
		if res.QuotaCooldown > 0 {
			e.RetryAfter = now.Add(res.QuotaCooldown)
		}
	case res.AuthInvalid:
		e.Kind = routing.KindAuthFailed
	case res.IdleTimeoutHit:
		e.Kind = routing.KindTimeout
	case res.OutputLimitExceeded:
		e.Kind = routing.KindOutputLimit
	}
	return e
}
