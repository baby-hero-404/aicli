package aicli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
)

func (c *Client) newConversations(cfg conversation.Config) (*conversation.Service, error) {
	if cfg.Routing == nil || c.cfg.Workspace == nil {
		return nil, routing.Fail(routing.KindInvalidRequest, "conversations need Routing.StateRoot and a Workspace")
	}
	r := *cfg.Routing
	r.Dispatch, r.Accounts, r.Workspace = conversationDispatch{c}, c.cfg.Accounts, c.workspaceOf
	cfg.Routing = &r
	if cfg.Authorizer == nil {
		cfg.Authorizer = conversation.OwnerOnly{}
	}
	if cfg.Now == nil {
		cfg.Now = c.cfg.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = c.cfg.Logger
	}
	s, err := conversation.NewService(cfg)
	if err != nil {
		return nil, fmt.Errorf("aicli: %w", err)
	}
	return s, nil
}

func (c *Client) workspaceOf(ctx context.Context, _ conversation.Principal, conv conversation.Conversation) (run.Request, error) {
	t, err := c.task(ctx, conv.Task, conv.ID)
	if err != nil {
		return run.Request{}, err
	}
	if t.ReadOnly {
		return run.Request{}, routing.Fail(routing.KindUnsupportedCapability, "a read-only task runs once and cannot be a conversation")
	}
	return run.Request{Workspace: t.Workspace, Image: t.Image, NetworkMode: t.NetworkMode, Timeout: t.Timeout, IdleTimeout: t.IdleTimeout}, nil
}

// conversationDispatch lets conversations use the client's planner and dispatcher.
type conversationDispatch struct{ c *Client }

var _ conversation.Dispatcher = conversationDispatch{}

func (d conversationDispatch) Plan(ctx context.Context, q conversation.Query) (routing.Plan, error) {
	r := planRequest{op: routing.OpChat, sel: q.Selection, only: q.Only, except: q.Except}
	if q.Effort != "" {
		r.conversation = &routing.Settings{Effort: &q.Effort}
	}
	_, plan, err := d.c.plan(ctx, r)
	if err != nil {
		return routing.Plan{}, planError(ctx, err)
	}
	return plan, nil
}

func (d conversationDispatch) Start(ctx context.Context, plan routing.Plan, request func(routing.Candidate, account.Account) (run.Request, error)) (*run.Result, conversation.Attempt, error) {
	who, err := d.c.caller(ctx)
	if err != nil {
		return nil, conversation.Attempt{}, err
	}
	res, route, err := d.c.dispatch.Job(ctx, d.c.call(who, plan), func(cand routing.Candidate, a account.Account) (run.Request, error) {
		req, err := request(cand, a)
		p, _ := d.c.provider(cand.Provider)
		return withProfile(req, p.Agent), err
	})
	return res, conversation.Attempt{Candidate: route.Candidate, Login: route.Login, ReportedModel: route.ReportedModel}, err
}

func (d conversationDispatch) Ask(ctx context.Context, provider, prompt string) (string, error) {
	res, err := d.c.Ask(ctx, prompt, WithProvider(provider), WithProviderFallback(false))
	return res.Text, err
}

func (d conversationDispatch) Providers(ctx context.Context) ([]string, error) {
	who, err := d.c.caller(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range who.perms.Providers {
		out = append(out, p.Name)
	}
	return out, nil
}

func (d conversationDispatch) AutoSwitch(ctx context.Context) (bool, error) {
	who, err := d.c.caller(ctx)
	if err != nil {
		return false, err
	}
	s, err := d.c.settings(ctx, who, nil)
	if err != nil {
		return false, err
	}
	v := s.Settings.AutoSwitch
	return v != nil && *v && !who.perms.ForbidProviderFallback, nil
}

func (d conversationDispatch) Evidence(provider, version string) cli.Evidence {
	p, _ := d.c.provider(provider)
	e := d.c.cfg.Runner.Evidence(p.Agent, version)
	if d.c.cfg.AllowUnverifiedJobs {
		// Not ResumeOtherLogin: that hands a session to another account.
		e.ResumeModel, e.ResumeEffort = true, true
	}
	return e
}

func (d conversationDispatch) Adapter(provider string) cli.Adapter {
	p, _ := d.c.provider(provider)
	return d.c.cfg.Runner.Adapter(p.Agent)
}

// ConversationSettings is what a new conversation gets besides its route.
type ConversationSettings struct {
	Title string
	// Task is the key that Config.Workspace knows the work by.
	Task string
	// LockModel and LockEffort keep single messages from choosing others.
	LockModel, LockEffort bool
}

// Conversation is a handle. It holds no rights: every method looks up the caller again.
type Conversation struct {
	c  *Client
	id string
}

// ID returns what OpenConversation takes.
func (h *Conversation) ID() string { return h.id }

// ConversationInfo is what a caller may know about a conversation.
type ConversationInfo struct {
	conversation.Conversation
	Route conversation.RouteView
}

// service returns the conversations and who is calling.
func (c *Client) service(ctx context.Context) (*conversation.Service, conversation.Principal, error) {
	if c.convs == nil {
		return nil, "", routing.Fail(routing.KindUnsupportedCapability, "conversations are not enabled")
	}
	who, err := c.caller(ctx)
	return c.convs, conversation.Principal(who.subject.UserID), err
}

// NewConversation starts a conversation on the best route that the options allow. What they name binds the
// conversation. No login is taken until the first message.
func (c *Client) NewConversation(ctx context.Context, set ConversationSettings, opts ...Option) (*Conversation, error) {
	s, p, err := c.service(ctx)
	if err != nil {
		return nil, err
	}
	sel, err := c.conversationChoices(ctx, opts)
	if err != nil {
		return nil, err
	}
	in := conversation.RoutedInput{Title: set.Title, Task: set.Task, Selection: sel}
	if set.LockModel {
		in.Locks = append(in.Locks, routing.FieldModel)
	}
	if set.LockEffort {
		in.Locks = append(in.Locks, routing.FieldEffort)
	}
	conv, err := s.CreateRouted(ctx, p, in)
	if err != nil {
		return nil, ConversationError(ctx, err)
	}
	return &Conversation{c, conv.ID}, nil
}

func (c *Client) conversationChoices(ctx context.Context, opts []Option) (routing.Selection, error) {
	ch, err := c.collect(ctx, opts)
	if err == nil {
		err = c.constrain(&ch, routing.OpChat)
	}
	if err == nil && len(ch.schema) > 0 {
		err = routing.Fail(routing.KindInvalidRequest, "a conversation takes no schema")
	}
	return ch.sel, err
}

// Conversation returns a handle without looking whether there is such a conversation.
func (c *Client) Conversation(id string) *Conversation { return &Conversation{c, id} }

// OpenConversation returns a conversation that the caller may read.
func (c *Client) OpenConversation(ctx context.Context, id string) (*Conversation, error) {
	h := c.Conversation(id)
	if _, err := h.Info(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

// Conversations lists the caller's conversations, newest first, and the cursor of the next page.
func (c *Client) Conversations(ctx context.Context, cursor string, limit int) ([]conversation.Conversation, string, error) {
	s, p, err := c.service(ctx)
	if err != nil {
		return nil, "", err
	}
	list, next, err := s.List(ctx, p, cursor, limit)
	return list, next, ConversationError(ctx, err)
}

// ConversationService is the service behind the client's conversations, for the janitor (RecoverStale and
// CleanSessions); nil when there are none.
func (c *Client) ConversationService() *conversation.Service { return c.convs }

// Info returns the conversation and its route.
func (h *Conversation) Info(ctx context.Context) (ConversationInfo, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return ConversationInfo{}, err
	}
	conv, err := s.Get(ctx, p, h.id)
	if err != nil {
		return ConversationInfo{}, ConversationError(ctx, err)
	}
	route, err := s.Route(ctx, p, h.id)
	if err != nil {
		return ConversationInfo{}, ConversationError(ctx, err)
	}
	return ConversationInfo{Conversation: conv, Route: route}, nil
}

// Send starts a turn and returns as soon as it is recorded. clientMessageID makes the call safe to repeat:
// a message that was sent before returns its turn and true. The options are for this turn only, on the
// conversation's provider.
func (h *Conversation) Send(ctx context.Context, prompt, clientMessageID string, opts ...Option) (conversation.Turn, bool, error) {
	ctx = withRunID(ctx) // the turn keeps it
	s, p, err := h.c.service(ctx)
	if err != nil {
		return conversation.Turn{}, false, err
	}
	t, dup, err := s.SendRouted(ctx, p, h.id, conversation.RoutedMessage{
		Text: prompt, ClientMessageID: clientMessageID,
		Choose: func(ctx context.Context) (routing.Selection, error) { return h.c.conversationChoices(ctx, opts) },
	})
	return t, dup, ConversationError(ctx, err)
}

// SwitchProvider asks that the next message go to another provider, in a new session that is told the
// history (see conversation.Transfer) and gets nothing of the old one. The options must name the provider.
func (h *Conversation) SwitchProvider(ctx context.Context, opts ...Option) (conversation.RouteView, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return conversation.RouteView{}, err
	}
	sel, err := h.c.conversationChoices(ctx, opts)
	if err != nil {
		return conversation.RouteView{}, err
	}
	v, err := s.SwitchProvider(ctx, p, h.id, sel)
	return v, ConversationError(ctx, err)
}

// SwitchLogin asks that the next message go to another login of the conversation's provider, in a new session
// that is told the history. accountID names the login; "" leaves the choice to the client. It is an ID of
// the account store, so do not take it from someone who may not know the accounts.
func (h *Conversation) SwitchLogin(ctx context.Context, accountID string) (conversation.RouteView, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return conversation.RouteView{}, err
	}
	v, err := s.SwitchLogin(ctx, p, h.id, accountID)
	return v, ConversationError(ctx, err)
}

// Cancel asks a running turn to stop.
func (h *Conversation) Cancel(ctx context.Context, turnID string) error {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return err
	}
	return ConversationError(ctx, s.Cancel(ctx, p, h.id, turnID))
}

// Turn returns one turn.
func (h *Conversation) Turn(ctx context.Context, turnID string) (conversation.Turn, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return conversation.Turn{}, err
	}
	t, err := s.Turn(ctx, p, h.id, turnID)
	return t, ConversationError(ctx, err)
}

// Wait returns a turn once it is finished. TurnError says whether it failed.
func (h *Conversation) Wait(ctx context.Context, turnID string) (conversation.Turn, error) {
	for pause := 5 * time.Millisecond; ; pause = min(pause*2, 250*time.Millisecond) {
		t, err := h.Turn(ctx, turnID)
		if err != nil || t.Status.Finished() {
			return t, err
		}
		select {
		case <-ctx.Done():
			return t, ConversationError(ctx, ctx.Err())
		case <-time.After(pause):
		}
	}
}

// Events returns a page of the history.
func (h *Conversation) Events(ctx context.Context, afterSeq int64, limit int) ([]conversation.Event, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.Events(ctx, p, h.id, afterSeq, limit)
	return list, ConversationError(ctx, err)
}

// Subscribe follows the history, see conversation.Service.Subscribe.
func (h *Conversation) Subscribe(ctx context.Context, afterSeq int64) (<-chan conversation.Event, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return nil, err
	}
	events, err := s.Subscribe(ctx, p, h.id, afterSeq)
	return events, ConversationError(ctx, err)
}

// Export renders the history, see conversation.Service.Export.
func (h *Conversation) Export(ctx context.Context, format, turnID string) (conversation.Exported, error) {
	s, p, err := h.c.service(ctx)
	if err != nil {
		return conversation.Exported{}, err
	}
	out, err := s.Export(ctx, p, h.id, format, turnID)
	return out, ConversationError(ctx, err)
}

// TurnError returns why a finished turn failed as an *routing.Error, or nil when it completed.
func TurnError(t conversation.Turn) error {
	switch t.Status {
	case conversation.TurnCancelled:
		return routing.Fail(routing.KindCancelled, "the turn was cancelled")
	case conversation.TurnFailed:
		e := routing.Fail(routing.Kind(t.Failure), t.Reason)
		if t.RetryAfter > 0 {
			e.RetryAfter = t.FinishedAt.Add(t.RetryAfter)
		}
		return e
	}
	return nil
}

// ConversationError gives an error of package conversation its kind.
func ConversationError(ctx context.Context, err error) error {
	var known *routing.Error
	if err == nil || errors.As(err, &known) {
		return err
	}
	for _, x := range []struct {
		is     error
		kind   routing.Kind
		detail string
	}{
		{conversation.ErrNotFound, routing.KindNotFound, "no such conversation or turn"},
		{conversation.ErrForbidden, routing.KindForbidden, "you may not do this"},
		{conversation.ErrTurnInProgress, routing.KindConflict, "a turn is running"},
		{conversation.ErrRouteChanged, routing.KindConflict, "the conversation was changed meanwhile"},
		{conversation.ErrTurnNotRunning, routing.KindConflict, "the turn is not running"},
		{conversation.ErrTooManyTurns, routing.KindRateLimited, "too many turns are running"},
		{conversation.ErrInvalidArgument, routing.KindInvalidRequest, "the message, title or page is malformed or too large"},
		{conversation.ErrMessageTooLarge, routing.KindInvalidRequest, "the message is too large"},
		{conversation.ErrInvalidCursor, routing.KindInvalidRequest, "the cursor is unknown"},
	} {
		if errors.Is(err, x.is) {
			return &routing.Error{Kind: x.kind, Detail: x.detail, Err: err}
		}
	}
	return planError(ctx, err)
}
