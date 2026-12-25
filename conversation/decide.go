package conversation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/routing"
)

// stepKind is what a message does to the binding.
type stepKind int

const (
	stay   stepKind = iota // the bound login
	begin                  // the first login
	move                   // another login of the provider, with the session
	change                 // another provider or, if asked for, another login, with a new session
)

// step is how a message is going to run.
type step struct {
	kind stepKind
	plan routing.Plan
	// sel is what a changed conversation is bound to from now on, or nil to keep what binds it.
	sel *routing.Selection
	// login means that a change keeps the provider and everything that binds the conversation.
	login bool
}

// decide finds the way for the next message. It starts nothing; the only thing it may save is that a
// requested switch is no longer permitted.
func (s *Service) decide(ctx context.Context, p Principal, c Conversation, r *RouteState, sel routing.Selection) (step, error) {
	if r.Switch != nil && r.Switch.Login {
		return s.decideLogin(ctx, c, r, sel)
	}
	if r.Switch != nil {
		return s.decideSwitch(ctx, p, c, r, sel)
	}
	b := r.Binding
	q, err := query(*r, sel)
	if err != nil {
		return step{}, err
	}
	if b.Login == (account.Login{}) {
		plan, err := s.routing.Dispatch.Plan(ctx, q)
		return step{kind: begin, plan: plan}, boundError(err, sel)
	}
	if b.SessionID == "" && b.Answered {
		return step{}, routing.Fail(routing.KindUnsupportedCapability, "the CLI gave no session that could be continued")
	}

	a, _, err := s.routing.Accounts.Get(ctx, b.Login.AccountID)
	if errors.Is(err, account.ErrNotFound) {
		return step{}, routing.Fail(routing.KindLoginUnavailable, "the login of this conversation was deleted")
	}
	if err != nil {
		return step{}, &routing.Error{Kind: routing.KindInternal, Detail: "the login cannot be read", Err: err}
	}
	// A limit of the usual model says nothing about another one that the message names.
	model := b.RawModel
	if namesModel(sel) {
		model = ""
	}
	stop := s.obstacle(a, b, model)
	if stop == nil {
		q.Only = []account.Login{b.Login}
		plan, err := s.routing.Dispatch.Plan(ctx, q)
		if routing.KindOf(err) == routing.KindNoEligibleRoute && !names(sel) {
			if to := s.routing.Replace[b.Provider][b.RawModel]; to != "" {
				return s.replaceModel(ctx, r, q, to)
			}
		}
		if err != nil {
			return step{}, boundError(err, sel)
		}
		if plan, err = s.resumable(plan, b, sel); err != nil {
			return step{}, err
		}
		if stop = s.limited(a, plan); stop == nil {
			return step{kind: stay, plan: plan}, nil
		}
		q.Only = nil
	}
	if !stop.moves {
		return step{}, stop.err
	}
	// The bound login does not come back by waiting a moment. Another login of the provider comes first,
	// then another provider.
	if next, ok, err := s.decideMove(ctx, *r, q, sel); ok || err != nil {
		return next, err
	}
	next, ok, err := s.decideAutomatic(ctx, p, c, *r, q, sel, stop.kind)
	if err != nil {
		return step{}, err
	}
	if ok {
		return next, nil
	}
	return step{}, stop.err
}

// names reports whether a message names a model or an effort.
func names(sel routing.Selection) bool { return namesModel(sel) || namesEffort(sel) }

func namesModel(sel routing.Selection) bool {
	return sel.Model != "" || sel.RawModel != "" || sel.Tier != ""
}

func namesEffort(sel routing.Selection) bool { return sel.Effort != "" || sel.RawEffort != "" }

// query turns what a message names, over the conversation's defaults, into a request for routes on the
// bound provider.
func query(r RouteState, sel routing.Selection) (Query, error) {
	b, no := r.Binding, false
	if err := sel.Validate(); err != nil {
		return Query{}, err
	}
	for _, name := range []string{sel.Provider, sel.RawProvider} {
		if name != "" && name != b.Provider {
			return Query{}, routing.Fail(routing.KindSelectionConflict, "the conversation is with another provider; switch it first")
		}
	}
	if err := unlocked(r, sel); err != nil {
		return Query{}, err
	}
	q := Query{Selection: sel, Effort: b.Effort}
	q.Selection.ProviderFallback = &no
	if namesModel(sel) {
		q.Selection.Provider = b.Provider
		return q, nil
	}
	// The conversation keeps its model whatever the settings prefer or permit.
	q.Selection.Provider, q.Selection.RawProvider, q.Selection.RawModel, q.Selection.ModelFallback = "", b.Provider, b.RawModel, &no
	if !namesEffort(sel) {
		q.Selection.RawEffort = b.RawEffort
	}
	return q, nil
}

// unlocked refuses a message that names what the conversation keeps from being overridden.
func unlocked(r RouteState, sel routing.Selection) error {
	if namesModel(sel) && slices.Contains(r.Locks, routing.FieldModel) {
		return routing.Fail(routing.KindSelectionConflict, "the model of this conversation is locked")
	}
	if namesEffort(sel) && slices.Contains(r.Locks, routing.FieldEffort) {
		return routing.Fail(routing.KindSelectionConflict, "the effort of this conversation is locked")
	}
	return nil
}

// boundError says of a model that a conversation is bound to that it is gone, not that it is unknown.
func boundError(err error, sel routing.Selection) error {
	if routing.KindOf(err) == routing.KindNoEligibleRoute && !namesModel(sel) {
		return &routing.Error{Kind: routing.KindModelUnavailable, Detail: "the model of this conversation is no longer offered to you", Err: err}
	}
	return err
}

// obstacle is why the bound login cannot serve now.
type obstacle struct {
	err  error
	kind routing.Kind
	// moves means that it is one of the confirmed reasons to leave the login.
	moves bool
}

// obstacle looks at the limit of the whole login, and at the one of model unless it is empty.
func (s *Service) obstacle(a account.Account, b Binding, model string) *obstacle {
	now := s.cfg.Now()
	down := func(detail string) error { return routing.Fail(routing.KindLoginUnavailable, detail) }
	switch {
	case a.Generation != b.Login.Generation:
		return &obstacle{err: down("someone signed in again to the login of this conversation"), kind: routing.KindLoginUnavailable, moves: true}
	case a.Disabled:
		return &obstacle{err: down("the login of this conversation is disabled")}
	case a.Uncertain:
		return &obstacle{err: down("the login of this conversation is being recovered or must sign in again")}
	case a.AuthInvalid:
		return &obstacle{err: down("the login of this conversation must sign in again"), kind: routing.KindAuthFailed, moves: true}
	}
	group := cli.PolicyOf(s.routing.Dispatch.Adapter(b.Provider), model).QuotaGroup
	if until := a.RestsUntil(model, group); now.Before(until) {
		return exhausted(until)
	}
	return nil
}

func exhausted(until time.Time) *obstacle {
	return &obstacle{
		err:  &routing.Error{Kind: routing.KindQuotaExhausted, Detail: "the login of this conversation has reached its limit", RetryAfter: until},
		kind: routing.KindQuotaExhausted, moves: true,
	}
}

// limited is the obstacle when every model of plan has reached its limit on the login.
func (s *Service) limited(a account.Account, plan routing.Plan) *obstacle {
	var first time.Time
	for _, c := range plan.Candidates {
		until := a.RestsUntil(c.Model, c.QuotaGroup)
		if !s.cfg.Now().Before(until) {
			return nil
		}
		if first.IsZero() || until.Before(first) {
			first = until
		}
	}
	return exhausted(first)
}

// keep returns plan with only the logins that ok accepts.
func keep(plan routing.Plan, ok func(routing.Candidate, routing.LoginRef) bool) routing.Plan {
	out := plan
	out.Candidates = nil
	for _, c := range plan.Candidates {
		all := c.Logins
		c.Logins = nil
		for _, l := range all {
			if ok(c, l) {
				c.Logins = append(c.Logins, l)
			}
		}
		if len(c.Logins) > 0 {
			out.Candidates = append(out.Candidates, c)
		}
	}
	return out
}

// resumable drops routes that would change what the CLI is not known to change in an open session.
func (s *Service) resumable(plan routing.Plan, b Binding, sel routing.Selection) (routing.Plan, error) {
	if b.SessionID == "" {
		return plan, nil
	}
	out := keep(plan, func(c routing.Candidate, l routing.LoginRef) bool {
		e := s.routing.Dispatch.Evidence(c.Provider, l.Version)
		return (e.ResumeModel || c.Model == b.RawModel) && (e.ResumeEffort || !namesEffort(sel))
	})
	if len(out.Candidates) == 0 {
		return out, routing.Fail(routing.KindUnsupportedCapability, "this CLI version is not known to change the model or effort of an open conversation")
	}
	return out, nil
}

// replaceModel goes on with the model that the host named for one that is gone.
func (s *Service) replaceModel(ctx context.Context, r *RouteState, q Query, to string) (step, error) {
	b := r.Binding
	q.Selection.RawModel = to
	plan, err := s.routing.Dispatch.Plan(ctx, q)
	if err != nil {
		return step{}, boundError(err, routing.Selection{})
	}
	if plan, err = s.resumable(plan, b, routing.Selection{}); err != nil {
		return step{}, err
	}
	c := plan.Candidates[0]
	if c.OnlyNamed {
		return step{}, routing.Fail(routing.KindModelUnavailable, "the model that takes over runs only when a message names it")
	}
	r.Binding.Model, r.Binding.RawModel, r.Binding.Tier = c.Canonical, c.Model, c.Tier
	return step{kind: stay, plan: plan}, nil
}

// decideMove looks for another login of the bound provider that can continue the session.
func (s *Service) decideMove(ctx context.Context, r RouteState, q Query, sel routing.Selection) (step, bool, error) {
	b := r.Binding
	if !s.routing.MoveLogins {
		return step{}, false, nil
	}
	keeper, _ := s.routing.Dispatch.Adapter(b.Provider).(cli.SessionKeeper)
	q.Except = append([]account.Login{b.Login}, r.Refused...)
	plan, err := s.routing.Dispatch.Plan(ctx, q)
	if err != nil {
		return step{}, false, ignore(err)
	}
	if plan, err = s.resumable(plan, b, sel); err != nil {
		return step{}, false, nil
	}
	ready, err := s.ready(ctx)
	if err != nil {
		return step{}, false, err
	}
	plan = keep(plan, func(c routing.Candidate, l routing.LoginRef) bool {
		// Without a confirmed session there is nothing to take along.
		known := b.SessionID == "" || (keeper != nil && s.routing.Dispatch.Evidence(c.Provider, l.Version).ResumeOtherLogin)
		_, free := ready(l, c)
		return known && free
	})
	return step{kind: move, plan: plan}, len(plan.Candidates) > 0, nil
}

// ignore keeps errors of the machinery and drops the ones that say that there is no route.
func ignore(err error) error {
	switch routing.KindOf(err) {
	case routing.KindInternal, routing.KindUnauthenticated, routing.KindCancelled, routing.KindTimeout:
		return err
	}
	return nil
}

// ready returns a check whether a login could take a run of a candidate but for being in use. If only its
// limit is in the way, the check says until when.
func (s *Service) ready(ctx context.Context) (func(routing.LoginRef, routing.Candidate) (time.Time, bool), error) {
	accounts, err := s.routing.Accounts.List(ctx, account.Filter{})
	if err != nil {
		return nil, &routing.Error{Kind: routing.KindInternal, Detail: "the logins cannot be read", Err: err}
	}
	now := s.cfg.Now()
	return func(l routing.LoginRef, c routing.Candidate) (time.Time, bool) {
		i := slices.IndexFunc(accounts, func(a account.Account) bool { return a.ID == l.AccountID && a.Generation == l.Generation })
		if i < 0 || accounts[i].Disabled || accounts[i].AuthInvalid || accounts[i].Uncertain {
			return time.Time{}, false
		}
		if until := accounts[i].RestsUntil(c.Model, c.QuotaGroup); now.Before(until) {
			return until, false
		}
		return time.Time{}, true
	}, nil
}

// decideAutomatic switches the provider without being asked, where the host, the settings and the
// conversation's own choices allow it and no login of the bound provider is left.
func (s *Service) decideAutomatic(ctx context.Context, p Principal, c Conversation, r RouteState, q Query, sel routing.Selection, why routing.Kind) (step, bool, error) {
	t, b, pins := s.routing.Transfer, r.Binding, r.Selection
	yes := func(v *bool) bool { return v != nil && *v }
	// What this message says about the provider binds like what the conversation was created with.
	if sel.ProviderFallback != nil && !*sel.ProviderFallback || (sel.Provider != "" || sel.RawProvider != "") && !yes(sel.ProviderFallback) {
		return step{}, false, nil
	}
	if t == nil || !slices.Contains(t.Automatic, why) || names(sel) ||
		(pins.Provider != "" || pins.RawProvider != "") && !yes(pins.ProviderFallback) || pins.RawModel != "" && !yes(pins.ModelFallback) {
		return step{}, false, nil
	}
	if on, err := s.routing.Dispatch.AutoSwitch(ctx); err != nil || !on {
		return step{}, false, err
	}
	ready, err := s.ready(ctx)
	if err != nil {
		return step{}, false, err
	}
	free := func(plan routing.Plan) routing.Plan {
		return keep(plan, func(c routing.Candidate, l routing.LoginRef) bool { _, ok := ready(l, c); return ok })
	}
	// A login that only strict binding keeps the conversation from is still a reason to stay.
	q.Except = append([]account.Login{b.Login}, r.Refused...)
	switch plan, err := s.routing.Dispatch.Plan(ctx, q); {
	case err == nil && len(free(plan).Candidates) > 0:
		return step{}, false, nil
	case err != nil && ignore(err) != nil:
		return step{}, false, err
	}
	providers, err := s.routing.Dispatch.Providers(ctx)
	if err != nil {
		return step{}, false, err
	}
	for _, name := range providers {
		if name == b.Provider || s.granted(ctx, p, c, name) != nil {
			continue
		}
		to := routing.Selection{Provider: name, Effort: pins.Effort, EffortFallback: pins.EffortFallback, TierFallback: pins.TierFallback}
		if pins.Model != "" && !yes(pins.ModelFallback) {
			to.Model = pins.Model
		} else {
			to.Tier = b.Tier
		}
		plan, err := s.routing.Dispatch.Plan(ctx, Query{Selection: destination(to), Effort: b.Effort})
		if err != nil {
			if ignore(err) != nil {
				return step{}, false, err
			}
			continue
		}
		if plan = free(plan); len(plan.Candidates) > 0 {
			// Nobody named this provider, so a prohibition that comes before the CLI starts must stop it.
			for i := range plan.Candidates {
				plan.Candidates[i].Relaxed.Provider = true
				plan.Candidates[i].Relaxed.Model = plan.Candidates[i].Relaxed.Model || to.Model == "" && (pins.Model != "" || pins.RawModel != "")
			}
			return step{kind: change, plan: plan}, true, nil
		}
	}
	return step{}, false, nil
}

// decideSwitch carries out a requested switch, if it is still permitted.
func (s *Service) decideSwitch(ctx context.Context, p Principal, c Conversation, r *RouteState, sel routing.Selection) (step, error) {
	want := cloneSelection(r.Switch.Selection)
	if err := s.granted(ctx, p, c, want.Provider); err != nil {
		return step{}, s.cancelSwitch(ctx, c, r, err)
	}
	if err := sel.Validate(); err != nil {
		return step{}, err
	}
	for _, name := range []string{sel.Provider, sel.RawProvider} {
		if name != "" && name != want.Provider {
			return step{}, routing.Fail(routing.KindSelectionConflict, "the conversation is about to go to another provider")
		}
	}
	if err := unlocked(*r, sel); err != nil {
		return step{}, err
	}
	run := want
	switch {
	case namesModel(sel):
		run = sel
		run.Provider = want.Provider
	case namesEffort(sel): // for the model that the switch asked for
		run.Effort, run.RawEffort, run.EffortFallback = sel.Effort, "", sel.EffortFallback
	}
	// Under another model the effort of the switch is a default, as in query.
	plan, err := s.routing.Dispatch.Plan(ctx, Query{Selection: destination(run), Effort: want.Effort})
	return step{kind: change, plan: plan, sel: &want}, err
}

// cancelSwitch drops a request that is no longer permitted, and returns why.
func (s *Service) cancelSwitch(ctx context.Context, c Conversation, r *RouteState, why error) error {
	r.Switch = nil
	if _, err := s.routes.SaveRoute(ctx, c.ID, "", *r); err != nil && !errors.Is(err, ErrRouteChanged) && !errors.Is(err, ErrTurnInProgress) {
		return fmt.Errorf("conversation: cancel switch: %w", err)
	}
	return why
}

// decideLogin carries out a requested change to another login. The message may name a model or an effort for
// itself, as on the login that is left.
func (s *Service) decideLogin(ctx context.Context, c Conversation, r *RouteState, sel routing.Selection) (step, error) {
	plan, err := s.otherLogin(ctx, *r, sel, r.Switch.AccountID)
	if routing.KindOf(err) == routing.KindForbidden {
		return step{}, s.cancelSwitch(ctx, c, r, err)
	}
	return step{kind: change, plan: plan, login: true}, err
}

// otherLogin plans a message that names sel on the logins that the conversation is not bound to, or only on
// the named one, as far as they could take it now.
func (s *Service) otherLogin(ctx context.Context, r RouteState, sel routing.Selection, accountID string) (routing.Plan, error) {
	bound := r.Binding.Login
	if t := s.routing.Transfer; t == nil || !t.Logins {
		return routing.Plan{}, routing.Fail(routing.KindForbidden, "this conversation may not go to another login")
	}
	none := routing.Fail(routing.KindLoginUnavailable, "no other login of this provider can take the conversation")
	q, err := query(r, sel)
	if err != nil {
		return routing.Plan{}, err
	}
	q.Except = []account.Login{bound}
	if accountID != "" {
		a, _, err := s.routing.Accounts.Get(ctx, accountID)
		switch {
		case errors.Is(err, account.ErrNotFound):
			return routing.Plan{}, none
		case err != nil:
			return routing.Plan{}, &routing.Error{Kind: routing.KindInternal, Detail: "the login cannot be read", Err: err}
		}
		named := account.Login{AccountID: a.ID, Generation: a.Generation}
		if named == bound {
			return routing.Plan{}, routing.Fail(routing.KindSelectionConflict, "the conversation already uses this login")
		}
		q.Only = []account.Login{named}
	}
	plan, err := s.routing.Dispatch.Plan(ctx, q)
	if routing.KindOf(err) == routing.KindNoEligibleRoute && !names(sel) {
		return routing.Plan{}, none
	}
	if err != nil {
		return routing.Plan{}, err
	}
	ready, err := s.ready(ctx)
	if err != nil {
		return routing.Plan{}, err
	}
	var rests time.Time
	out := keep(plan, func(c routing.Candidate, l routing.LoginRef) bool {
		until, ok := ready(l, c)
		if !until.IsZero() && (rests.IsZero() || until.Before(rests)) {
			rests = until
		}
		return ok
	})
	switch {
	case len(out.Candidates) > 0:
		return out, nil
	case rests.IsZero():
		return routing.Plan{}, none
	}
	return routing.Plan{}, &routing.Error{Kind: routing.KindQuotaExhausted, Detail: "the other logins of this provider have reached their limits", RetryAfter: rests}
}
