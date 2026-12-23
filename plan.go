package aicli

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/internal/diag"
	"github.com/baby-hero-404/aicli/internal/dispatch"
	"github.com/baby-hero-404/aicli/routing"
)

type planRequest struct {
	sel  routing.Selection
	need routing.Features
	// conversation is the layer of a conversation's own defaults, if there is one.
	conversation *routing.Settings
	// only, unless it is empty, and except limit the logins.
	only, except []account.Login
}

// plan decides the candidates of a call for whoever calls.
func (c *Client) plan(ctx context.Context, r planRequest) (dispatch.Call, routing.Plan, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	settings, err := c.settings(ctx, who, r.conversation)
	if err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	logins, err := c.logins(ctx, who, r.need)
	if err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	if logins, err = limit(logins, r.only, r.except); err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	in := routing.Input{Selection: r.sel, Settings: settings.Effective, Permissions: who.perms, Need: r.need, Logins: logins, Rotation: &c.rotation}
	plan, err := routing.New(in)
	c.planned(ctx, plan, err)
	if err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	return c.call(who, plan), plan, nil
}

// planned logs what there was to choose from.
func (c *Client) planned(ctx context.Context, plan routing.Plan, err error) {
	attrs := []slog.Attr{slog.Int("candidates", len(plan.Candidates)), slog.Any("fallbacks", plan.Fallbacks), slog.Any("skipped", plan.Skipped)}
	if err != nil {
		attrs = []slog.Attr{slog.String("reason", string(routing.KindOf(err)))}
	}
	diag.Logger(ctx, c.cfg.Logger).LogAttrs(ctx, slog.LevelDebug, "routing: planned", attrs...)
}

func (c *Client) call(who caller, plan routing.Plan) dispatch.Call {
	return dispatch.Call{Plan: plan, Subject: &who.subject, Domain: c.domain, Recheck: c.recheck(who.subject)}
}

func limit(all []routing.Login, only, except []account.Login) ([]routing.Login, error) {
	in := func(list []account.Login, l routing.Login) bool {
		return slices.Contains(list, account.Login{AccountID: l.AccountID, Generation: l.Generation})
	}
	out := slices.DeleteFunc(all, func(l routing.Login) bool { return len(only) > 0 && !in(only, l) || in(except, l) })
	if len(only) > 0 && len(out) == 0 {
		return nil, routing.Fail(routing.KindLoginUnavailable, "the login is not available to you now")
	}
	return out, nil
}

// recheck asks again who calls and what they may do, right before a CLI starts.
func (c *Client) recheck(planned account.Subject) func(context.Context, routing.Candidate, account.Account) error {
	return func(ctx context.Context, cand routing.Candidate, a account.Account) error {
		now, err := c.caller(ctx)
		if err != nil {
			return err
		}
		if now.subject.UserID != planned.UserID || !now.subject.CanUse(a) || !now.perms.Permits(cand) {
			return routing.Fail(routing.KindForbidden, "the permission was withdrawn")
		}
		return nil
	}
}

// domain returns the credential provider of a CLI.
func (c *Client) domain(provider string) string {
	p, _ := c.provider(provider)
	for _, ref := range []string{p.Text, p.Agent} {
		if prof, ok := profileset.Lookup(ref); ok {
			return prof.CredentialProvider
		}
	}
	return ""
}

// logins describes the caller's logins to the planner.
func (c *Client) logins(ctx context.Context, who caller, need routing.Features) ([]routing.Login, error) {
	catalogs, err := c.cfg.Models.List(ctx, &who.subject)
	if err != nil {
		return nil, fmt.Errorf("aicli: model lists: %w", err)
	}
	accounts, err := c.cfg.Accounts.List(ctx, account.Filter{})
	if err != nil {
		return nil, fmt.Errorf("aicli: accounts: %w", err)
	}
	var out []routing.Login
	for _, cat := range catalogs {
		p, ok := c.provider(cat.Login.CLI)
		i := slices.IndexFunc(accounts, func(a account.Account) bool {
			return a.ID == cat.Login.AccountID && a.Generation == cat.Login.Generation
		})
		if !ok || i < 0 || accounts[i].Provider != c.domain(p.Name) {
			continue
		}
		a := accounts[i]
		out = append(out, routing.Login{
			Provider: p.Name, AccountID: a.ID, Generation: a.Generation, Version: cat.Version,
			Usable: !a.Disabled && !a.AuthInvalid && !a.Uncertain,
			Listed: cat.Available(), AliasOnly: cat.AliasOnly,
			Features: c.features(p, cat.Version, a.FileLogin, need), Models: modelsOf(cat),
		})
	}
	return out, nil
}

// features returns what is recorded for the profile that would serve the call, with the kind of login
// that it would run on.
func (c *Client) features(p Provider, version string, fileLogin bool, need routing.Features) routing.Features {
	if need.Text {
		prof, ok := profileset.Lookup(p.Text)
		if !ok || !prof.NoTools {
			return routing.Features{}
		}
		e := c.cfg.Runner.Evidence(p.Text, version)
		if !fileLogin && !e.APIKey {
			return routing.Features{}
		}
		return routing.Features{Text: e.Text, AnyModel: e.AnyModel, Schema: e.Schema && prof.OutputSchemaFlag != ""}
	}
	prof, ok := profileset.Lookup(p.Agent)
	if !ok {
		return routing.Features{}
	}
	// Without the flag a schema would be dropped in silence, whatever was recorded or is allowed.
	schema := prof.OutputSchemaFlag != ""
	if c.cfg.AllowUnverifiedJobs && version != "" {
		return routing.Features{Agent: true, AnyModel: true, Stream: true, Schema: schema, Resume: true}
	}
	e := c.cfg.Runner.Evidence(p.Agent, version)
	if !fileLogin && !e.APIKey {
		return routing.Features{}
	}
	return routing.Features{Agent: e.Agent, AnyModel: e.AnyModel, Stream: e.Stream, Schema: e.Schema && schema, Resume: e.Resume}
}

func modelsOf(cat discovery.Catalog) []routing.Model {
	out := make([]routing.Model, 0, len(cat.Models))
	for _, m := range cat.Models {
		aliases := slices.DeleteFunc(slices.Clone(m.Aliases), func(a string) bool { return slices.Contains(m.MovedAliases, a) })
		out = append(out, routing.Model{
			ID: m.ID, Class: m.Class, Hidden: m.Hidden, Restricted: m.Restricted,
			Efforts: m.Efforts, RawEfforts: m.Entry.Efforts.Value, Aliases: aliases,
		})
	}
	return out
}
