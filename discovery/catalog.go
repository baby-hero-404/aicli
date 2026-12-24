package discovery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
)

// Errors about aliases, for a CLI version that accepts nothing else.
var (
	// ErrCatalogUnavailable: there is no usable live list to check an alias against.
	ErrCatalogUnavailable = errors.New("discovery: no usable model list")
	// ErrAliasMoved: the alias no longer stands for the planned model.
	ErrAliasMoved = errors.New("discovery: the alias names another model")
)

// Catalog is what is known about the models of one login. It describes; it grants nothing: account
// health, quota and permissions are checked elsewhere.
type Catalog struct {
	Login   Login
	Version string
	// Source is model.SourceLive or model.SourceStatic. It is empty when the catalog is unavailable,
	// and Models is then empty too. An available catalog can have no models.
	Source model.Source
	// SnapshotID changes with every live list. LiveAt is when the list was taken and ExpiresAt when
	// it stops being usable. Stale means that it is older than the refresh interval.
	SnapshotID        string
	LiveAt, ExpiresAt time.Time
	Stale             bool
	Models            []CatalogModel
	// AliasOnly means that this CLI version takes only aliases (see Service.CheckAlias).
	AliasOnly bool

	// LastAttempt and LastError are about the latest probe. Weak is an answer that proves nothing:
	// show it as such and never offer it as a choice.
	LastAttempt time.Time
	LastError   cli.ModelProbeClass
	Weak        *Observation
}

// Available reports whether the catalog can be used.
func (c Catalog) Available() bool { return c.Source != "" }

// CatalogModel is one model of a Catalog. Names and aliases are untrusted labels.
type CatalogModel struct {
	model.Entry
	// Class is nil when no reviewed rule names the model. It is then pending, unless OnlyNamed.
	Class *model.Class
	// Efforts maps the canonical levels this model supports to the CLI's spelling. A level is missing
	// when the model does not have it, or nobody verified what the CLI's level means.
	Efforts map[model.Effort]string
	// Restricted means the account's own model list leaves this model out.
	Restricted bool
	// OnlyNamed models run only when a call names them: their provider says so, and then they need no
	// rule, or a rule does. QuotaGroup is cli.ModelPolicy.QuotaGroup.
	OnlyNamed  bool
	QuotaGroup string
	// MovedAliases are aliases of this model that were seen to run another one.
	MovedAliases []string
}

// Routable reports whether automatic selection may consider the model.
func (m CatalogModel) Routable() bool {
	return m.Class != nil && !m.Hidden && !m.Restricted && !m.OnlyNamed
}

// View returns the catalog of one account as it is stored. It never asks for a new list, but it needs
// the exact CLI version, which the runner may have to look up once per installation.
func (s *Service) View(ctx context.Context, accountID string) (Catalog, error) {
	acc, _, err := s.cfg.Accounts.Get(ctx, accountID)
	if err != nil {
		return Catalog{}, fmt.Errorf("discovery: %w", err)
	}
	return s.view(ctx, acc, s.versions())
}

// List returns the catalog of every enabled account that subject may use; nil means all of them. A
// login whose list cannot be read is returned as unavailable.
func (s *Service) List(ctx context.Context, subject *account.Subject) ([]Catalog, error) {
	accs, err := s.cfg.Accounts.List(ctx, account.Filter{})
	if err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	var out []Catalog
	versions := s.versions()
	for _, acc := range accs {
		if acc.Corrupt || (subject != nil && !subject.CanUse(acc)) {
			continue
		}
		c, err := s.view(ctx, acc, versions)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.cfg.Logger.Warn("discovery: the catalog of an account is unavailable", "account_id", acc.ID, "err", err)
		}
		out = append(out, c)
	}
	return out, nil
}

// view returns what it could find out beside an error.
func (s *Service) view(ctx context.Context, acc account.Account, versions func(context.Context, account.Account) (string, error)) (Catalog, error) {
	login, ok := LoginOf(acc)
	if !ok {
		return Catalog{Login: Login{Domain: acc.Provider, AccountID: acc.ID, Generation: acc.Generation}, LastError: cli.ModelProbeUnsupported}, nil
	}
	c := Catalog{Login: login}
	version, err := versions(ctx, acc)
	if err != nil {
		return c, versionError(ctx, err)
	}
	c.Version = version
	evidence, err := s.cfg.Runner.ModelEvidence(acc.Profile, version)
	if err != nil && !errors.Is(err, cli.ErrUnsupported) {
		return c, fmt.Errorf("discovery: %w", err)
	}
	c.AliasOnly = evidence.AliasOnly
	// load turns a missing or corrupt record into one with an unknown history, which allows no static
	// list.
	rec, err := s.load(ctx, login)
	if err != nil {
		return c, err
	}
	st := rec.Versions[version]
	c.LastAttempt, c.LastError, c.Weak = st.LastAttempt, st.LastError, st.Weak

	var models []model.Entry
	if snap := st.Snapshot; snap != nil {
		c.LiveAt, c.ExpiresAt = snap.LiveAt, snap.LiveAt.Add(s.cfg.Lifetime)
		if now := s.cfg.Now(); now.Before(c.ExpiresAt) {
			c.Source, c.SnapshotID, models = model.SourceLive, snap.ID, snap.Models
			c.Stale = !now.Before(snap.LiveAt.Add(s.interval(acc)))
		}
	}
	if c.Source == "" {
		if list, ok := s.staticFor(login.CLI, version, rec.History); ok {
			c.Source, models = model.SourceStatic, list
			for i, e := range models {
				if meta, ok := evidence.Models[e.ID]; ok {
					models[i] = e.Supplement(meta)
				}
			}
		}
	}
	for _, e := range models {
		c.Models = append(c.Models, s.describe(acc, login.CLI, evidence, st, e))
	}
	return c, nil
}

// staticFor returns the static models a login with this history may be offered.
func (s *Service) staticFor(cliName, version string, h History) ([]model.Entry, bool) {
	list, ok := s.static[cliVersion{cliName, version}]
	if !ok {
		return nil, false
	}
	list = model.Listing{Models: list}.Clone().Models
	switch h.State {
	case NeverDiscovered:
		return list, true
	case Discovered:
		return h.restrict(list), true
	}
	return nil, false
}

func (s *Service) describe(acc account.Account, cliName string, evidence cli.ModelEvidence, st VersionState, e model.Entry) CatalogModel {
	m := CatalogModel{Entry: e, Restricted: len(acc.Models) > 0 && !slices.Contains(acc.Models, e.ID)}
	if r, ok := s.cfg.Runner.(interface {
		Adapter(profileRef string) cli.Adapter
	}); ok {
		policy := cli.PolicyOf(r.Adapter(acc.Profile), e.ID)
		m.OnlyNamed, m.QuotaGroup = policy.OnlyNamed, policy.QuotaGroup
	}
	if class, ok := s.cfg.Rules.Classify(cliName, e.ID); ok {
		m.Class = &class
		m.OnlyNamed = m.OnlyNamed || class.OnlyNamed
	}
	for _, level := range e.Efforts.Value {
		if canonical, ok := evidence.Efforts[level]; ok && canonical.Valid() {
			if m.Efforts == nil {
				m.Efforts = map[model.Effort]string{}
			}
			m.Efforts[canonical] = level
		}
	}
	for _, a := range e.Aliases {
		if slices.Contains(st.MovedAliases, a) {
			m.MovedAliases = append(m.MovedAliases, a)
		}
	}
	return m
}

// CheckAlias is for a CLI version that takes only aliases. Call it just before launching alias for the
// planned model modelID: ErrCatalogUnavailable when there is no usable live list, ErrAliasMoved when
// the alias names another model or was seen to run one. Whether the host permits aliases at all is not
// checked here.
func (s *Service) CheckAlias(ctx context.Context, accountID, alias, modelID string) error {
	c, err := s.View(ctx, accountID)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrCatalogUnavailable, err)
	}
	if c.Source != model.SourceLive {
		return ErrCatalogUnavailable
	}
	for _, m := range c.Models {
		if m.ID == modelID && slices.Contains(m.Aliases, alias) && !slices.Contains(m.MovedAliases, alias) {
			return nil
		}
	}
	return ErrAliasMoved
}

// AliasMoved records that alias ran another model than the list says. CheckAlias refuses the alias for
// this login until the next complete live list, for which a refresh is queued.
func (s *Service) AliasMoved(ctx context.Context, login Login, version, alias string) error {
	if !model.ValidID(alias) {
		return fmt.Errorf("%w: alias", ErrInvalidRecord)
	}
	return s.update(ctx, login, version, func(_ *Record, st *VersionState) bool {
		if !slices.Contains(st.MovedAliases, alias) {
			st.MovedAliases = append(st.MovedAliases, alias)
		}
		st.QueuedAt = s.cfg.Now()
		return true
	})
}
