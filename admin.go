package aicli

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
)

// Settings is what applies to a caller, and what they may change.
type Settings struct {
	routing.Effective
	// Own is the layer that was asked for (the administrator's or the caller's own) and Revision what
	// an update of it must name.
	Own      routing.Settings
	Revision uint64
	// Editable are the fields of Own that the caller may change.
	Editable []routing.Field

	policyRevision uint64
}

// settings merges the layers that apply to who.
func (c *Client) settings(ctx context.Context, who caller, conversation *routing.Settings) (Settings, error) {
	host := routing.Layer{Source: routing.SourceHost, Settings: c.cfg.Settings}
	if c.cfg.Policy == nil {
		return Settings{Effective: routing.Resolve(append(conversationLayer(conversation), host)...)}, nil
	}
	// A layer that cannot be read may be a restriction, so the call stops.
	unread := func(err error) error {
		return &routing.Error{Kind: routing.KindInternal, Detail: "the settings cannot be read", Err: err}
	}
	admin, err := c.cfg.Policy.Load(ctx, routing.Scope{})
	if err != nil {
		return Settings{}, unread(err)
	}
	layers := conversationLayer(conversation)
	out := Settings{policyRevision: admin.Revision}
	if who.subject.UserID != "" {
		own, err := c.cfg.Policy.Load(ctx, routing.Scope{Subject: who.subject.UserID})
		if err != nil {
			return Settings{}, unread(err)
		}
		own.Settings = who.perms.Saved(own.Settings)
		out.Own, out.Revision = own.Settings, own.Revision
		layers = append(layers, routing.Layer{Source: routing.SourcePersonal, Settings: own.Settings})
	}
	out.Effective = routing.Resolve(append(layers, routing.Layer{Source: routing.SourceAdmin, Settings: admin.Settings}, host)...)
	return out, nil
}

func conversationLayer(s *routing.Settings) []routing.Layer {
	if s == nil {
		return nil
	}
	return []routing.Layer{{Source: routing.SourceConversation, Settings: *s}}
}

// Preferences returns the caller's own saved choices and what follows from them.
func (c *Client) Preferences(ctx context.Context) (Settings, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return Settings{}, err
	}
	s, err := c.settings(ctx, who, nil)
	if err != nil {
		return Settings{}, err
	}
	if c.cfg.Policy != nil && who.subject.UserID != "" {
		s.Editable = who.perms.Preferences
		if s.Editable == nil {
			s.Editable = routing.DefaultPreferences()
		}
	}
	return s, nil
}

// UpdatePreferences changes the caller's own saved choices; revision is the one Preferences returned.
func (c *Client) UpdatePreferences(ctx context.Context, patch routing.Patch, revision uint64) (Settings, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return Settings{}, err
	}
	if c.cfg.Policy == nil || who.subject.UserID == "" {
		return Settings{}, routing.Fail(routing.KindForbidden, "preferences cannot be saved here")
	}
	if err := who.perms.CheckPreferences(patch); err != nil {
		return Settings{}, err
	}
	if err := c.save(ctx, who, routing.Scope{Subject: who.subject.UserID}, patch, revision); err != nil {
		return Settings{}, err
	}
	return c.Preferences(ctx)
}

// Policy returns the administrator's settings and what follows from them for a caller without
// preferences.
func (c *Client) Policy(ctx context.Context) (Settings, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return Settings{}, err
	}
	out := Settings{Effective: routing.Resolve(routing.Layer{Source: routing.SourceHost, Settings: c.cfg.Settings})}
	if c.cfg.Policy == nil {
		return out, nil
	}
	admin, err := c.cfg.Policy.Load(ctx, routing.Scope{})
	if err != nil {
		return Settings{}, &routing.Error{Kind: routing.KindInternal, Detail: "the settings cannot be read", Err: err}
	}
	out.Effective = routing.Resolve(routing.Layer{Source: routing.SourceAdmin, Settings: admin.Settings}, routing.Layer{Source: routing.SourceHost, Settings: c.cfg.Settings})
	out.Own, out.Revision, out.policyRevision = admin.Settings, admin.Revision, admin.Revision
	if canEditPolicy(who) {
		out.Editable = routing.Fields()
	}
	return out, nil
}

// canEditPolicy needs both an administrator and the host's switch.
func canEditPolicy(who caller) bool { return who.subject.IsAdmin && who.perms.EditPolicy }

// UpdatePolicy changes the administrator's settings; revision is the one Policy returned. The host's own
// configuration does not change, and shows again where a setting is reset.
func (c *Client) UpdatePolicy(ctx context.Context, patch routing.Patch, revision uint64) (Settings, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return Settings{}, err
	}
	if c.cfg.Policy == nil || !canEditPolicy(who) {
		return Settings{}, routing.Fail(routing.KindForbidden, "the policy is read-only for you")
	}
	if err := c.save(ctx, who, routing.Scope{}, patch, revision); err != nil {
		return Settings{}, err
	}
	return c.Policy(ctx)
}

func (c *Client) save(ctx context.Context, who caller, scope routing.Scope, patch routing.Patch, revision uint64) error {
	cur, err := c.cfg.Policy.Load(ctx, scope)
	if err != nil {
		return &routing.Error{Kind: routing.KindInternal, Detail: "the settings cannot be read", Err: err}
	}
	conflict := routing.Fail(routing.KindConflict, "the settings were changed meanwhile")
	if cur.Revision != revision {
		return conflict
	}
	next, err := patch.Apply(cur.Settings)
	if err != nil {
		return err
	}
	if err := patch.Set.Validate(who.perms); err != nil {
		return err
	}
	if _, err := c.cfg.Policy.Save(ctx, scope, next, revision); errors.Is(err, routing.ErrConflict) {
		return conflict
	} else if err != nil {
		return &routing.Error{Kind: routing.KindInternal, Detail: "the settings could not be saved", Err: err}
	}
	return nil
}

// Catalog is what a caller can choose from. It names no accounts.
type Catalog struct {
	// Revision changes with the model lists, the policy, the caller's preferences and permissions.
	Revision  string            `json:"revision"`
	Providers []CatalogProvider `json:"providers"`
}

// CatalogProvider is one provider of a Catalog, in the order in which a call that names none tries
// them.
type CatalogProvider struct {
	Name string `json:"name"`
	// Unavailable says why there is no choice here now; empty when there is.
	Unavailable routing.Kind `json:"unavailable,omitempty"`
	// Stale means that some of the lists are due for a refresh. LiveAt is when the oldest was taken.
	Stale  bool      `json:"stale,omitempty"`
	LiveAt time.Time `json:"live_at,omitzero"`
	// Static means that some of the models come from a list the host configured.
	Static bool           `json:"static,omitempty"`
	Models []CatalogModel `json:"models"`
}

// CatalogModel is one model that at least one of the caller's logins offers.
type CatalogModel struct {
	// ID is the canonical ID, empty for a hidden model that nobody reviewed, and RawID the CLI's.
	ID    string `json:"id,omitempty"`
	RawID string `json:"raw_id"`
	// Name is the CLI's label: text, not markup.
	Name string     `json:"name,omitempty"`
	Tier model.Tier `json:"tier,omitempty"`
	// Efforts are the canonical levels; RawEfforts the CLI's own that the host permits.
	Efforts    []model.Effort `json:"efforts"`
	RawEfforts []string       `json:"raw_efforts,omitempty"`
	// Hidden models are only reached by their raw ID.
	Hidden bool `json:"hidden,omitempty"`
}

// Catalog returns the choices for a prompt (jobs false) or a job. It never asks a CLI for a new list.
func (c *Client) Catalog(ctx context.Context, jobs bool) (Catalog, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return Catalog{}, err
	}
	settings, err := c.settings(ctx, who, nil)
	if err != nil {
		return Catalog{}, err
	}
	catalogs, err := c.cfg.Models.List(ctx, &who.subject)
	if err != nil {
		return Catalog{}, planError(ctx, err)
	}
	need := routing.Features{Text: !jobs, Agent: jobs, Stream: jobs}
	logins, err := c.logins(ctx, who, need)
	if err != nil {
		return Catalog{}, planError(ctx, err)
	}
	var out Catalog
	// What is listed must itself be available, whatever fallback the settings allow.
	no := false
	exactly := func(sel routing.Selection) routing.Selection {
		sel.ProviderFallback, sel.ModelFallback, sel.EffortFallback, sel.TierFallback = &no, &no, &no, &no
		return sel
	}
	parts := []string{"policy", strconv.FormatUint(settings.policyRevision, 10), "own", strconv.FormatUint(settings.Revision, 10)}
	for _, perm := range who.perms.Providers {
		p := CatalogProvider{Name: perm.Name, Models: []CatalogModel{}}
		// Asking the planner keeps the choices and the calls from disagreeing.
		for _, l := range logins {
			if l.Provider != perm.Name {
				continue
			}
			i := slices.IndexFunc(catalogs, func(x discovery.Catalog) bool {
				return x.Login.AccountID == l.AccountID && x.Login.Generation == l.Generation
			})
			if i < 0 {
				continue
			}
			cat := catalogs[i]
			for _, m := range l.Models {
				id := exactly(routing.Selection{RawProvider: l.Provider, RawModel: m.ID})
				one := routing.Input{Selection: id, Settings: settings.Effective, Permissions: who.perms, Need: need, Logins: []routing.Login{l}}
				if _, err := routing.New(one); err != nil {
					continue
				}
				p.add(perm, m, cat)
				// An account's own restrictions change without a new login or list.
				parts = append(parts, "model", m.ID, strconv.FormatBool(m.Hidden))
				if cat.Source == model.SourceStatic {
					p.Static = true
				} else if p.LiveAt.IsZero() || cat.LiveAt.Before(p.LiveAt) {
					p.LiveAt = cat.LiveAt
				}
				p.Stale = p.Stale || cat.Stale
			}
			parts = append(parts, l.AccountID, l.Generation, l.Version, cat.SnapshotID, strconv.FormatBool(l.Usable))
		}
		if len(p.Models) == 0 {
			sel := exactly(routing.Selection{Provider: perm.Name})
			_, err := routing.New(routing.Input{Selection: sel, Settings: settings.Effective, Permissions: who.perms, Need: need, Logins: logins})
			p.Unavailable = routing.KindOf(err)
		}
		slices.SortFunc(p.Models, func(a, b CatalogModel) int { return strings.Compare(a.RawID, b.RawID) })
		out.Providers = append(out.Providers, p)
	}
	out.Revision = fingerprint(who, parts)
	return out, nil
}

// add merges one login's view of a model into p.
func (p *CatalogProvider) add(perm routing.ProviderPermission, m routing.Model, cat discovery.Catalog) {
	i := slices.IndexFunc(p.Models, func(x CatalogModel) bool { return x.RawID == m.ID })
	if i < 0 {
		x := CatalogModel{RawID: m.ID, Hidden: m.Hidden}
		if m.Class != nil {
			x.ID, x.Tier = m.Class.Canonical, m.Class.Tier
		}
		if j := slices.IndexFunc(cat.Models, func(e discovery.CatalogModel) bool { return e.ID == m.ID }); j >= 0 {
			x.Name = cat.Models[j].Name
		}
		p.Models, i = append(p.Models, x), len(p.Models)
	}
	x := &p.Models[i]
	// The planner judges it per login, so one that shows the model can run it.
	x.Hidden = x.Hidden && m.Hidden
	if !cat.AliasOnly { // an alias route takes no effort
		known := maps.Clone(m.Efforts)
		for _, e := range x.Efforts {
			if known == nil {
				known = map[model.Effort]string{}
			}
			known[e] = ""
		}
		x.Efforts = slices.DeleteFunc(model.Efforts(), func(e model.Effort) bool { _, ok := known[e]; return !ok })
		for _, raw := range m.RawEfforts {
			if slices.Contains(perm.RawEfforts[m.ID], raw) && !slices.Contains(x.RawEfforts, raw) {
				x.RawEfforts = append(x.RawEfforts, raw)
			}
		}
	}
	if x.Efforts == nil {
		x.Efforts = []model.Effort{}
	}
}

// managed returns an account whose details the caller may see.
func (c *Client) managed(ctx context.Context, accountID string) error {
	who, err := c.caller(ctx)
	if err != nil {
		return err
	}
	a, _, err := c.cfg.Accounts.Get(ctx, accountID)
	unknown := routing.Fail(routing.KindNotFound, "no such account")
	switch {
	case errors.Is(err, account.ErrNotFound):
		return unknown
	case err != nil:
		return &routing.Error{Kind: routing.KindInternal, Detail: "the account cannot be read", Err: err}
	case who.subject.CanManage(a):
		return nil
	case who.subject.CanUse(a):
		return routing.Fail(routing.KindForbidden, "you may use this account but not manage it")
	}
	return unknown
}

// Refresh asks the CLI of one account for its models now. The caller must manage the account.
func (c *Client) Refresh(ctx context.Context, accountID string) error {
	if err := c.managed(ctx, accountID); err != nil {
		return err
	}
	return probeError(ctx, c.cfg.Models.Refresh(ctx, accountID))
}

// Quota asks the CLI of one account how much of its quota is used. The caller must manage the account.
// Nothing else calls it, and no later call is affected by the answer.
func (c *Client) Quota(ctx context.Context, accountID string) (discovery.QuotaReport, error) {
	if err := c.managed(ctx, accountID); err != nil {
		return discovery.QuotaReport{}, err
	}
	report, err := c.cfg.Models.Quota(ctx, accountID)
	return report, probeError(ctx, err)
}

// probeError gives an error of package discovery its kind.
func probeError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	fail := func(kind routing.Kind, detail string) error {
		return &routing.Error{Kind: kind, Detail: detail, Err: err}
	}
	var pe *cli.ModelProbeError
	switch {
	case errors.Is(err, account.ErrCredentialWriteBack):
		return fail(routing.KindInternal, "the login could not be stored")
	case errors.Is(err, discovery.ErrNotStored):
		return fail(routing.KindInternal, "the login or its model list could not be stored")
	case ctx.Err() != nil:
		return planError(ctx, err)
	case errors.Is(err, account.ErrNotFound):
		return fail(routing.KindNotFound, "no such account")
	case errors.Is(err, discovery.ErrBusy):
		return fail(routing.KindBusy, "the login is in use")
	case errors.Is(err, discovery.ErrUnavailable):
		return fail(routing.KindLoginUnavailable, "the login cannot be used now")
	case errors.Is(err, discovery.ErrReplaced):
		return fail(routing.KindConflict, "someone signed in again meanwhile")
	case errors.Is(err, cli.ErrUnsupported):
		return fail(routing.KindUnsupportedCapability, "this CLI version cannot be asked")
	case errors.As(err, &pe):
		switch pe.Class {
		case cli.ModelProbeUnsupported, cli.ModelProbeUnverified:
			return fail(routing.KindUnsupportedCapability, "this CLI version cannot be asked")
		case cli.ModelProbeTimeout:
			return fail(routing.KindTimeout, "the CLI did not answer in time")
		}
		return fail(routing.KindCLIFailed, "the CLI gave no usable answer")
	}
	return fail(routing.KindInternal, "the CLI could not be asked")
}
