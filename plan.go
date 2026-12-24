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
	op  routing.Operation
	sel routing.Selection
	// schema means that the answer must follow a schema.
	schema bool
	// conversation is the layer of a conversation's own defaults, if there is one.
	conversation *routing.Settings
	// only, unless it is empty, and except limit the logins.
	only, except []account.Login
	// view is what this call has read already, if anything.
	view *view
}

// view is what one call knows: who calls, the settings that apply, the accounts and their model lists. A
// call reads it once and decides everything on it. It lives no longer than the call, and it is no
// permission: right before a CLI starts, recheck asks again who calls and what they may do.
type view struct {
	who      caller
	settings Settings
	catalogs []discovery.Catalog
	accounts []account.Account
}

func (c *Client) view(ctx context.Context, conversation *routing.Settings) (*view, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return nil, err
	}
	v := &view{who: who}
	if v.settings, err = c.settings(ctx, who, conversation); err != nil {
		return nil, err
	}
	if v.catalogs, err = c.cfg.Models.List(ctx, &who.subject); err != nil {
		return nil, fmt.Errorf("aicli: model lists: %w", err)
	}
	if v.accounts, err = c.cfg.Accounts.List(ctx, account.Filter{}); err != nil {
		return nil, fmt.Errorf("aicli: accounts: %w", err)
	}
	return v, nil
}

// plan decides the candidates of a call for whoever calls.
func (c *Client) plan(ctx context.Context, r planRequest) (dispatch.Call, routing.Plan, error) {
	need, err := r.op.Needs()
	if err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	need.Schema = r.schema
	v := r.view
	if v == nil {
		if v, err = c.view(ctx, r.conversation); err != nil {
			return dispatch.Call{}, routing.Plan{}, err
		}
	}
	var logins []routing.Login
	for _, l := range c.logins(v, r.op) {
		logins = append(logins, l.Login)
	}
	if logins, err = limit(logins, r.only, r.except); err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	in := routing.Input{Selection: r.sel, Settings: v.settings.Effective, Permissions: v.who.perms, Need: need, Logins: logins, Rotation: &c.rotation}
	plan, err := routing.New(in)
	c.planned(ctx, plan, err)
	if err != nil {
		return dispatch.Call{}, routing.Plan{}, err
	}
	return c.call(v.who, plan), plan, nil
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

// listedLogin is one login as the planner sees it, with the list that its models come from.
type listedLogin struct {
	routing.Login
	catalog discovery.Catalog
}

// logins describes the caller's logins to the planner.
func (c *Client) logins(v *view, op routing.Operation) []listedLogin {
	accounts := v.accounts
	var out []listedLogin
	for _, cat := range v.catalogs {
		p, ok := c.provider(cat.Login.CLI)
		i := slices.IndexFunc(accounts, func(a account.Account) bool {
			return a.ID == cat.Login.AccountID && a.Generation == cat.Login.Generation
		})
		if !ok || i < 0 || accounts[i].Provider != c.domain(p.Name) {
			continue
		}
		a := accounts[i]
		out = append(out, listedLogin{catalog: cat, Login: routing.Login{
			Provider: p.Name, AccountID: a.ID, Generation: a.Generation, Version: cat.Version,
			Usable: !a.Disabled && !a.AuthInvalid && !a.Uncertain,
			Listed: cat.Available(), AliasOnly: cat.AliasOnly,
			Features: c.features(p, cat.Version, a.FileLogin, op), Models: modelsOf(cat),
		}})
	}
	return out
}

// features returns what is recorded for the profile that would serve the call, with the kind of login
// that it would run on.
func (c *Client) features(p Provider, version string, fileLogin bool, op routing.Operation) routing.Features {
	if op == routing.OpAsk {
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
			ID: m.ID, Class: m.Class, Hidden: m.Hidden, Restricted: m.Restricted, OnlyNamed: m.OnlyNamed, QuotaGroup: m.QuotaGroup,
			Efforts: m.Efforts, RawEfforts: m.Entry.Efforts.Value, Aliases: aliases,
		})
	}
	return out
}
