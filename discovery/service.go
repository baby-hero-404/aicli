package discovery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Defaults of Config.
const (
	DefaultInterval      = 24 * time.Hour
	DefaultRetryInterval = time.Hour
	DefaultLifetime      = 72 * time.Hour
)

const (
	// leaseMargin is what a lease lives beyond the probe itself: the version check, starting and
	// stopping the CLI, and storing its login.
	leaseMargin = 3 * time.Minute
	// storeTimeout bounds what is stored after a probe, even if the caller gave up.
	storeTimeout = 30 * time.Second
	// maxConflicts is how often a write is tried again because another worker was faster.
	maxConflicts = 10
)

// Errors of a Service.
var (
	// ErrBusy: a run holds the login, so the refresh is left for later.
	ErrBusy = errors.New("discovery: the login is in use")
	// ErrUnavailable: the login cannot be leased (disabled, signed out, uncertain or cooling down).
	ErrUnavailable = errors.New("discovery: the login cannot be used now")
	// ErrReplaced: someone signed in again during the refresh, whose result was dropped.
	ErrReplaced = errors.New("discovery: the login was replaced")
	// ErrNotStored: what came of a refresh, or the login it used, could not be stored or given back. The
	// probe's own *cli.ModelProbeError can be beside it.
	ErrNotStored = errors.New("discovery: the result could not be stored")
	// ErrInvalidConfig is a Config that New refuses.
	ErrInvalidConfig = errors.New("discovery: invalid configuration")
)

// Runner asks the CLIs; *run.Runner is one.
type Runner interface {
	CLIVersion(ctx context.Context, t run.CLITarget) (string, error)
	ModelEvidence(profileRef, version string) (cli.ModelEvidence, error)
	ListModels(ctx context.Context, req run.ModelsRequest) (*run.ModelsResult, error)
}

var _ Runner = (*run.Runner)(nil)

// StaticList is a list of models that the host verified by itself for one exact CLI version.
type StaticList struct {
	CLI     string
	Version string
	Models  []model.Entry
}

// Config configures a Service. Accounts, Cache and Runner are required.
type Config struct {
	Accounts account.Store
	Cache    ModelCacheStore
	Runner   Runner
	// Target says which CLI installation serves an account; nil means the runtime's default one. It
	// must be the one that runs of this account use, and it must keep the account's profile.
	Target func(account.Account) run.CLITarget
	// Rules classify models. A model without a rule is pending.
	Rules model.Rules

	// Interval is how old a list may get before it is refreshed and called stale (default 24 hours);
	// IntervalFor, if set, overrides it for an account when it returns a positive value.
	// RetryInterval is the wait after a failure (default 1 hour, at most the interval). Lifetime is
	// how long a live list may be used (default 72 hours).
	Interval      time.Duration
	IntervalFor   func(account.Account) time.Duration
	RetryInterval time.Duration
	Lifetime      time.Duration
	// Limits bound one probe.
	Limits run.ModelLimits
	// AllowUnverified also asks CLI versions for which no record says that asking is harmless to the
	// login and runs no model. The answer of such a version is never live.
	AllowUnverified bool

	// Static lists stand in when a login has no usable live list. They need a persistent Cache, so
	// that a model an account was seen without does not come back after a restart.
	Static []StaticList

	// Logger defaults to slog.Default(), Now to time.Now.
	Logger *slog.Logger
	Now    func() time.Time
}

// Service refreshes and reads model lists. It is safe for concurrent use.
type Service struct {
	cfg    Config
	static map[cliVersion][]model.Entry

	mu     sync.Mutex
	active map[probeKey]*probe
}

type cliVersion struct{ cli, version string }

type probeKey struct {
	Login
	version string
}

// probe is a refresh under way, shared by everyone who asks for the same key.
type probe struct {
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	err     error
}

// New checks cfg and returns a Service.
func New(cfg Config) (*Service, error) {
	if cfg.Accounts == nil || cfg.Cache == nil || cfg.Runner == nil {
		return nil, fmt.Errorf("%w: Accounts, Cache and Runner are required", ErrInvalidConfig)
	}
	if cfg.Interval < 0 || cfg.RetryInterval < 0 || cfg.Lifetime < 0 {
		return nil, fmt.Errorf("%w: negative duration", ErrInvalidConfig)
	}
	if len(cfg.Static) > 0 && !cfg.Cache.Persistent() {
		return nil, fmt.Errorf("%w: a static list needs a cache that survives a restart", ErrInvalidConfig)
	}
	s := &Service{cfg: cfg, static: map[cliVersion][]model.Entry{}, active: map[probeKey]*probe{}}
	for _, l := range cfg.Static {
		k := cliVersion{l.CLI, l.Version}
		if l.CLI == "" || l.Version == "" {
			return nil, fmt.Errorf("%w: a static list needs a CLI and its exact version", ErrInvalidConfig)
		}
		if _, dup := s.static[k]; dup {
			return nil, fmt.Errorf("%w: two static lists for %s %s", ErrInvalidConfig, l.CLI, l.Version)
		}
		listing := model.Listing{Source: model.SourceStatic, Models: l.Models}
		if err := listing.Validate(); err != nil {
			return nil, fmt.Errorf("%w: static list for %s %s: %w", ErrInvalidConfig, l.CLI, l.Version, err)
		}
		s.static[k] = listing.Clone().Models
	}
	c := &s.cfg
	c.Limits = c.Limits.WithDefaults()
	if c.Interval == 0 {
		c.Interval = DefaultInterval
	}
	if c.RetryInterval == 0 {
		c.RetryInterval = DefaultRetryInterval
	}
	if c.Lifetime == 0 {
		c.Lifetime = DefaultLifetime
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return s, nil
}

func (s *Service) interval(a account.Account) time.Duration {
	if s.cfg.IntervalFor != nil {
		if d := s.cfg.IntervalFor(a); d > 0 {
			return d
		}
	}
	return s.cfg.Interval
}

func (s *Service) target(a account.Account) run.CLITarget {
	if s.cfg.Target == nil {
		return run.CLITarget{Profile: a.Profile}
	}
	t := s.cfg.Target(a)
	t.Profile = a.Profile
	return t
}

// SignedIn records that an account got a new login: lists of earlier ones are dropped and a refresh
// is due. Call it after every sign-in, or use Watch. Without the call the login is refreshed all the
// same, but no static list is ever offered to it before its first live list.
func (s *Service) SignedIn(ctx context.Context, accountID string) error {
	acc, _, err := s.cfg.Accounts.Get(ctx, accountID)
	if err != nil {
		return fmt.Errorf("discovery: %w", err)
	}
	login, ok := LoginOf(acc)
	if !ok {
		return s.cfg.Cache.Invalidate(ctx, accountID, "")
	}
	_, err = s.cfg.Cache.Put(ctx, Record{Login: login, History: History{State: NeverDiscovered}})
	if errors.Is(err, ErrConflict) {
		err = nil // a refresh was faster
	}
	return errors.Join(err, s.cfg.Cache.Invalidate(ctx, accountID, login.Generation))
}

// Removed deletes everything kept about an account.
func (s *Service) Removed(ctx context.Context, accountID string) error {
	return s.cfg.Cache.Invalidate(ctx, accountID, "")
}

// Refresh asks the CLI of an account for its models now. Callers that ask while a refresh of the same
// login is under way share it. A failed probe is a *cli.ModelProbeError and leaves the last list as it
// is; ErrBusy, ErrUnavailable and ErrReplaced say why there was none. A nil error does not mean that
// the list is live: see View.
//
// When ctx ends, Refresh waits until a CLI that nobody else waits for has stopped and its login is
// stored.
func (s *Service) Refresh(ctx context.Context, accountID string) error {
	acc, _, err := s.cfg.Accounts.Get(ctx, accountID)
	if err != nil {
		return fmt.Errorf("discovery: %w", err)
	}
	login, ok := LoginOf(acc)
	if !ok {
		return cli.ModelProbeFailure(cli.ModelProbeUnsupported, "the account's profile is unknown")
	}
	version, err := s.cfg.Runner.CLIVersion(ctx, s.target(acc))
	if err != nil {
		return versionError(ctx, err)
	}
	return s.refresh(ctx, acc, login, version)
}

func versionError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &cli.ModelProbeError{Class: cli.ModelProbeFailed, Detail: "the CLI's version is unknown", Err: err}
}

// refresh joins or starts the probe of a key.
func (s *Service) refresh(ctx context.Context, acc account.Account, login Login, version string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := probeKey{login, version}
	s.mu.Lock()
	p := s.active[key]
	if p == nil {
		pctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		p = &probe{cancel: cancel, done: make(chan struct{})}
		s.active[key] = p
		go func() {
			defer func() {
				if r := recover(); r != nil {
					p.err = fmt.Errorf("discovery: refresh panicked: %v", r)
				}
				cancel()
				s.mu.Lock()
				if s.active[key] == p {
					delete(s.active, key)
				}
				s.mu.Unlock()
				close(p.done)
			}()
			p.err = s.probe(pctx, acc, login, version)
		}()
	}
	p.waiters++
	s.mu.Unlock()

	select {
	case <-p.done:
		return p.err
	case <-ctx.Done():
	}
	s.mu.Lock()
	p.waiters--
	last := p.waiters == 0
	if last && s.active[key] == p {
		delete(s.active, key) // nobody may join a probe that is being cancelled
	}
	s.mu.Unlock()
	if last {
		p.cancel()
		<-p.done
	}
	return ctx.Err()
}

// probe asks the CLI once and stores what came of it.
func (s *Service) probe(ctx context.Context, acc account.Account, login Login, version string) error {
	started := s.cfg.Now()
	evidence, err := s.cfg.Runner.ModelEvidence(acc.Profile, version)
	switch {
	case errors.Is(err, cli.ErrUnsupported):
		return s.failed(ctx, login, version, started, &cli.ModelProbeError{Class: cli.ModelProbeUnsupported, Err: err})
	case err != nil:
		return fmt.Errorf("discovery: %w", err)
	case !evidence.Safe && !s.cfg.AllowUnverified:
		// Decided before the login is touched.
		return s.failed(ctx, login, version, started, cli.ModelProbeFailure(cli.ModelProbeUnverified, "listing models is not verified for this CLI version"))
	}
	before, err := s.load(ctx, login)
	if err != nil {
		return err
	}
	lease, err := s.lease(ctx, login, false)
	if err != nil {
		return err
	}

	var res *run.ModelsResult
	var probeErr error
	err = account.UseLease(ctx, s.cfg.Accounts, s.cfg.Runner, lease, s.cfg.Logger, func(ctx context.Context) account.Use {
		var use account.Use
		if now, ok := LoginOf(lease.Account); !ok || now != login {
			probeErr = ErrReplaced
			return use
		}
		res, probeErr = s.cfg.Runner.ListModels(ctx, run.ModelsRequest{
			CLITarget: s.target(acc), LeaseID: lease.ID,
			CredentialFiles: lease.Creds.FileStrings(), CredentialEnv: lease.Creds.Env,
			AllowUnverified: s.cfg.AllowUnverified, Limits: s.cfg.Limits,
		})
		if res != nil {
			use.UpdatedFiles = res.UpdatedCredentialFiles
			use.Outcome.AuthInvalidConfirmed = res.AuthInvalidConfirmed
		}
		use.Outcome.Success = probeErr == nil
		use.Outcome.Uncertain = errors.Is(probeErr, sandbox.ErrNotStopped)
		return use
	})
	var pe *cli.ModelProbeError
	switch {
	case errors.Is(err, account.ErrLeaseLost) && errors.Is(s.unchanged(ctx, login), ErrReplaced):
		return ErrReplaced // the lease ended with the login it was for
	case err != nil:
		// The login is in doubt, so nothing learned with it is published.
		return errors.Join(fmt.Errorf("%w: %w", ErrNotStored, err), s.failed(ctx, login, version, started, cli.ModelProbeFailure(cli.ModelProbeFailed, "the login could not be stored or given back")))
	case errors.As(probeErr, &pe):
		return s.failed(ctx, login, version, started, probeErr)
	case probeErr != nil:
		return probeErr
	case res.Version != version:
		return s.failed(ctx, login, version, started, cli.ModelProbeFailure(cli.ModelProbeVersion, "the CLI was replaced during the refresh"))
	}
	if err := res.Listing.Validate(); err != nil {
		return s.failed(ctx, login, version, started, &cli.ModelProbeError{Class: cli.ModelProbeMalformed, Err: err})
	}
	// Records are kept per generation, so a list that arrives after this check is still never shown
	// for the new login.
	if err := s.unchanged(ctx, login); err != nil {
		return err
	}
	return s.succeeded(ctx, before, version, started, res.Listing)
}

// unchanged returns ErrReplaced when the account has another login now, or is gone.
func (s *Service) unchanged(ctx context.Context, login Login) error {
	now, _, err := s.cfg.Accounts.Get(context.WithoutCancel(ctx), login.AccountID)
	if errors.Is(err, account.ErrNotFound) {
		return ErrReplaced
	} else if err != nil {
		return fmt.Errorf("discovery: %w", err)
	}
	if l, ok := LoginOf(now); !ok || l != login {
		return ErrReplaced
	}
	return nil
}

func (s *Service) holder(ctx context.Context) sandbox.Holder {
	if h, ok := s.cfg.Runner.(interface {
		Holder(ctx context.Context) (sandbox.Holder, error)
	}); ok {
		if holder, err := h.Holder(ctx); err == nil {
			return holder
		}
	}
	return sandbox.Holder{}
}

// failed records why a probe failed and returns that error.
func (s *Service) failed(ctx context.Context, login Login, version string, started time.Time, probeErr error) error {
	class := cli.ModelProbeClassOf(probeErr)
	var previous cli.ModelProbeClass
	err := s.update(ctx, login, version, func(_ *Record, st *VersionState) bool {
		previous = st.LastError
		if st.LastAttempt.After(started) {
			return false
		}
		st.LastAttempt, st.LastError = started, class
		return true
	})
	if class != previous {
		s.cfg.Logger.Warn("discovery: the models of an account could not be listed", "account_id", login.AccountID, "cli", login.CLI, "version", version, "class", class)
	}
	if err != nil {
		return errors.Join(probeErr, fmt.Errorf("%w: %w", ErrNotStored, err))
	}
	return probeErr
}

// succeeded stores a list. before is the record as it was when the probe started: whatever another
// worker published since then is newer and stays.
func (s *Service) succeeded(ctx context.Context, before Record, version string, started time.Time, l model.Listing) error {
	old := before.Versions[version]
	return s.update(ctx, before.Login, version, func(rec *Record, st *VersionState) bool {
		if snapshotID(st.Snapshot) != snapshotID(old.Snapshot) {
			return false
		}
		st.LastAttempt, st.LastError = started, ""
		if l.Source != model.SourceLive {
			st.Weak = &Observation{At: started, Listing: l.Clone()}
			return true
		}
		snap := &Snapshot{ID: rand.Text(), LiveAt: started, Models: l.Clone().Models}
		st.Snapshot, st.Weak = snap, nil
		if rec.History.SnapshotID == before.History.SnapshotID {
			rec.History = historyOf(snap)
		}
		// An alias reported while the probe ran may have moved after the CLI answered.
		st.MovedAliases = slices.DeleteFunc(st.MovedAliases, func(a string) bool { return slices.Contains(old.MovedAliases, a) })
		if st.QueuedAt.Equal(old.QueuedAt) {
			st.QueuedAt = time.Time{}
		}
		return true
	})
}

func snapshotID(s *Snapshot) string {
	if s == nil {
		return ""
	}
	return s.ID
}

// load returns the record of a login; a new one when there is none that can be used.
func (s *Service) load(ctx context.Context, login Login) (Record, error) {
	rec, err := s.cfg.Cache.Get(ctx, login)
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrCorrupt):
		return Record{Login: login}, nil
	case err != nil:
		return Record{}, fmt.Errorf("discovery: read the model cache: %w", err)
	}
	return rec, nil
}

// update changes the state of one version; change returns false to leave the record as it is.
func (s *Service) update(ctx context.Context, login Login, version string, change func(*Record, *VersionState) bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	for range maxConflicts {
		rec, err := s.load(ctx, login)
		if err != nil {
			return err
		}
		st := rec.Versions[version]
		if !change(&rec, &st) {
			return nil
		}
		if rec.Versions == nil {
			rec.Versions = map[string]VersionState{}
		}
		rec.Versions[version] = st
		cutoff := s.cfg.Now().Add(-s.cfg.Lifetime)
		maps.DeleteFunc(rec.Versions, func(v string, old VersionState) bool { return v != version && old.LastAttempt.Before(cutoff) })
		if _, err = s.cfg.Cache.Put(ctx, rec); !errors.Is(err, ErrConflict) {
			if err != nil {
				return fmt.Errorf("discovery: write the model cache: %w", err)
			}
			return nil
		}
	}
	return fmt.Errorf("discovery: write the model cache: %w", ErrConflict)
}

// RefreshDue refreshes every usable login whose list is due, one after the other, and returns how many
// probes succeeded. A login in use is left for the next pass. Failed probes are recorded and logged;
// the error is about the stores or the runtime.
func (s *Service) RefreshDue(ctx context.Context) (int, error) {
	accs, err := s.cfg.Accounts.List(ctx, account.Filter{})
	if err != nil {
		return 0, fmt.Errorf("discovery: %w", err)
	}
	n := 0
	var errs []error
	versions := s.versions()
	for _, acc := range accs {
		login, ok := LoginOf(acc)
		if !ok || acc.Corrupt || acc.AuthInvalid || acc.Uncertain {
			continue
		}
		if err := ctx.Err(); err != nil {
			return n, errors.Join(append(errs, err)...)
		}
		version, err := versions(ctx, acc)
		if err != nil {
			errs = append(errs, fmt.Errorf("discovery: version of %s: %w", login.CLI, err))
			continue
		}
		rec, err := s.load(ctx, login)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !s.due(acc, rec.Versions[version]) {
			continue
		}
		err = s.refresh(ctx, acc, login, version)
		var pe *cli.ModelProbeError
		switch {
		case err == nil:
			n++
		case errors.As(err, &pe), errors.Is(err, ErrBusy), errors.Is(err, ErrUnavailable), errors.Is(err, ErrReplaced):
		default:
			errs = append(errs, fmt.Errorf("refresh %s: %w", acc.ID, err))
		}
	}
	return n, errors.Join(errs...)
}

func (s *Service) due(acc account.Account, st VersionState) bool {
	wait := s.interval(acc)
	switch {
	case st.LastAttempt.IsZero(), st.QueuedAt.After(st.LastAttempt):
		return true
	case st.LastError != "":
		wait = min(wait, s.cfg.RetryInterval)
	}
	return !s.cfg.Now().Before(st.LastAttempt.Add(wait))
}

// versions returns a lookup of CLI versions that asks once per installation.
func (s *Service) versions() func(context.Context, account.Account) (string, error) {
	type answer struct {
		version string
		err     error
	}
	seen := map[string]answer{}
	return func(ctx context.Context, acc account.Account) (string, error) {
		t := s.target(acc)
		key := fmt.Sprintf("%q %q %q %q", t.Profile, t.Image, t.NetworkMode, t.ToolVersions) // maps print sorted
		a, ok := seen[key]
		if !ok {
			a.version, a.err = s.cfg.Runner.CLIVersion(ctx, t)
			seen[key] = a
		}
		return a.version, a.err
	}
}
