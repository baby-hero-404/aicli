package conversation

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

const (
	reasonInterrupted = "the turn was cut short; the CLI may not remember it, but changes it made to files may remain"
	reasonNoSession   = "the CLI did not continue its session"
)

var errNotSaved = errors.New("conversation: the confirmed session could not be saved")

// routedTurn carries out one claimed turn of a routed conversation.
type routedTurn struct {
	s       *Service
	p       Principal
	c       Conversation
	turn    Turn
	step    step
	message string
	w       *writer

	cancel context.CancelCauseFunc
	prompt string
	target account.Login
	dir    string
	next   Binding // of a change
	told   handover

	mu        sync.Mutex // OnSession comes from the output goroutine
	state     RouteState
	confirmed bool
	saveErr   error
	// before is what a confirmed change replaced; acted means that the CLI used a tool.
	before RouteState
	acted  bool
}

func (t *routedTurn) execute(ctx context.Context, usage *turnUsage) outcome {
	s := t.s
	ctx, t.cancel = context.WithCancelCause(ctx)
	defer t.cancel(nil)
	s.stopSummary(ctx, t.c.ID)

	res, at, err := t.start(ctx, usage)
	usage.sessionID = sessionOf(res)
	out := t.outcome(ctx, res, err)
	if at.Login != (account.Login{}) && t.dir != "" {
		out.route, out.history = turnRoute(at.Candidate, at.ReportedModel), t.told.history
	}
	t.settle(ctx, out.status == TurnCompleted, failedStart(ctx, res, err))
	return out
}

func (t *routedTurn) start(ctx context.Context, usage *turnUsage) (*run.Result, Attempt, error) {
	base, err := t.s.workspace(ctx, t.p, t.c)
	if err != nil {
		return nil, Attempt{}, err
	}
	t.prompt = t.message
	if t.step.kind == change {
		if t.told, err = t.s.transfer(ctx, t.c, t.state); err != nil {
			return nil, Attempt{}, err
		}
		t.prompt = t.told.text + t.message
	}
	base.OnEvent = func(e stream.Event) {
		if e.Tool != nil {
			t.mu.Lock()
			t.acted = true
			t.mu.Unlock()
		}
		forward(t.w, e, usage)
	}
	base.OnSession = t.confirm
	return t.s.routing.Dispatch.Start(ctx, t.step.plan, func(c routing.Candidate, a account.Account) (run.Request, error) {
		req := base
		if t.step.kind == change && !t.step.login {
			// The grant was asked for when the turn was planned, and a summary can take minutes.
			if err := t.s.granted(ctx, t.p, t.c, c.Provider); err != nil {
				return run.Request{}, err
			}
		}
		if err := t.prepare(ctx, c, a, &req); err != nil {
			return run.Request{}, err
		}
		usage.resumed = req.ResumeSessionID != ""
		return req, nil
	})
}

// prepare runs on the lease. What it saves says, at every moment, which session survives a crash.
func (t *routedTurn) prepare(ctx context.Context, c routing.Candidate, a account.Account, req *run.Request) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.target = account.Login{AccountID: a.ID, Generation: a.Generation}
	b := &t.state.Binding
	from := *b
	if err := t.used(ctx, c.Provider); err != nil {
		return err
	}
	t.dir = b.Dir
	fresh := t.step.kind != stay
	if fresh {
		id, err := t.s.cfg.NewID()
		if err != nil {
			return err
		}
		t.dir = id
	}
	switch t.step.kind {
	case begin:
		b.Login, b.Dir = t.target, t.dir
	case move, change:
		t.state.Pending = &Pending{State: PendingPrepared, Login: t.target, Dir: t.dir}
	}
	if t.step.kind == change {
		t.next = bindingOf(c, routing.Selection{})
		if t.step.sel != nil {
			t.next.RawEffort = t.step.sel.RawEffort
		}
		if t.step.login {
			t.next = from
			t.next.SessionID, t.next.Answered = "", false
		}
	}
	if err := t.save(ctx); err != nil {
		return err
	}
	home := filepath.Join(t.s.sessionPath(t.c.ID, t.dir), homeDir)
	if fresh {
		var err error
		if home, err = t.s.makeSession(t.c.ID, t.dir, t.target); err != nil {
			return err
		}
	}
	if t.step.kind == move && from.SessionID != "" {
		if err := t.copy(ctx, from, home); err != nil {
			return err
		}
	}
	if t.state.Pending != nil {
		t.state.Pending.State = PendingLaunched
		if err := t.save(ctx); err != nil {
			return err
		}
	}
	// On stdin: a CLI that reads a prompt file shows it, history of the conversation and all.
	req.SessionDir, req.Prompt, req.PromptViaStdin = home, t.prompt, true
	if t.step.kind != change {
		req.ResumeSessionID = from.SessionID
	}
	return nil
}

func (t *routedTurn) copy(ctx context.Context, from Binding, home string) error {
	secrets, err := t.s.scrubber(ctx, t.state)
	if err != nil {
		return err
	}
	keeper, ok := t.s.routing.Dispatch.Adapter(from.Provider).(cli.SessionKeeper)
	if !ok {
		return routing.Fail(routing.KindUnsupportedCapability, "this CLI does not say which files are a session")
	}
	err = copySession(filepath.Join(t.s.sessionPath(t.c.ID, from.Dir), homeDir), home, from.SessionID, keeper, secrets)
	if errors.Is(err, errUnsafeCopy) {
		t.state.Refused = append(t.state.Refused, t.target)
		return &routing.Error{Kind: routing.KindTransferRefused, Detail: "the session cannot be handed to another login safely", Err: err}
	}
	return err
}

// used records the login's current revision.
func (t *routedTurn) used(ctx context.Context, provider string) error {
	a, creds, err := t.s.routing.Accounts.Get(ctx, t.target.AccountID)
	if err != nil {
		return fmt.Errorf("conversation: read login: %w", err)
	}
	if a.Generation != t.target.Generation {
		return nil // replaced by another sign-in, which this conversation has not run with
	}
	t.state.used(LoginUse{
		Login: t.target, Provider: provider, Revision: a.Revision,
		Covered: cli.SecretsCovered(t.s.routing.Dispatch.Adapter(provider), creds.FileStrings(), creds.Env),
	})
	return nil
}

func (t *routedTurn) save(ctx context.Context) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer stop()
	saved, err := t.s.routes.SaveRoute(ctx, t.c.ID, t.turn.ID, t.state)
	if err != nil {
		return &routing.Error{Kind: routing.KindInternal, Detail: "the conversation could not be saved", Err: err}
	}
	t.state = saved
	return nil
}

// confirm takes the session ID that the CLI reported. This is the moment, and the only one, at which the
// conversation changes over. If that cannot be saved the run is stopped.
func (t *routedTurn) confirm(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.state.Binding
	if t.confirmed && b.SessionID == id || t.step.kind == stay && b.SessionID == id || t.saveErr != nil {
		t.confirmed = true
		return
	}
	switch first := !t.confirmed; {
	case first && t.step.kind == move:
		b.Login, b.Dir = t.target, t.dir
		b.Revision++
	case first && t.step.kind == change:
		t.before = t.state.Clone()
		t.state.Leaving = b.Dir
		next := t.next
		next.Revision, next.Login, next.Dir = b.Revision+1, t.target, t.dir
		b = next
		t.state.Switch, t.state.Refused = nil, nil
		if t.step.sel != nil {
			t.state.Selection = *t.step.sel
		}
	}
	b.SessionID = id
	t.state.Binding, t.state.Pending = b, nil
	t.state.Sessions = appendNew(t.state.Sessions, id)
	if err := t.save(context.Background()); err != nil {
		t.saveErr = err
		t.cancel(errNotSaved)
		return
	}
	t.confirmed = true
}

func appendNew(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// failedStart reports whether the CLI itself said that the turn failed, for example because the input is
// too long. Anything cut short or unclear is not that.
func failedStart(ctx context.Context, res *run.Result, err error) bool {
	if ctx.Err() != nil || res == nil || res.Success {
		return false
	}
	switch routing.KindOf(err) {
	case routing.KindCLIFailed, routing.KindQuotaExhausted, routing.KindAuthFailed:
	default:
		return false
	}
	switch res.ErrorKind {
	case run.ErrorKindExit, run.ErrorKindTurnFailed, run.ErrorKindQuota, run.ErrorKindAuth:
		return true
	}
	return false
}

// settle clears what an unconfirmed change left behind and notes a login that was refreshed. CLIs name
// their session before the model has seen the input, so a confirmed change is undone if the first turn
// then fails without having used a tool.
func (t *routedTurn) settle(ctx context.Context, completed, failedStart bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer stop()
	log := t.s.logger(ctx).With("conversation_id", t.c.ID, "turn_id", t.turn.ID)
	if t.saveErr != nil {
		// What is stored is what counts, not what could not be saved.
		stored, err := t.s.routes.LoadRoute(ctx, t.c.ID)
		if err != nil {
			log.Error("conversation: reload route", "err", err)
			return
		}
		t.state = stored
	}
	if t.step.kind == change && t.confirmed && failedStart && !t.acted {
		t.state.Binding, t.state.Selection, t.state.Refused = t.before.Binding, t.before.Selection, t.before.Refused
	}
	t.state.Pending, t.state.Leaving = nil, ""
	if t.step.kind == change {
		t.state.Switch = nil
	}
	if t.dir != "" {
		provider := t.state.Binding.Provider
		if t.step.kind == change {
			provider = t.next.Provider
		}
		if err := t.used(ctx, provider); err != nil {
			log.Warn("conversation: note the login", "err", err)
		}
		if completed && t.state.Binding.Dir == t.dir {
			t.state.Binding.Answered = true
		}
	}
	if err := t.save(ctx); err != nil {
		log.Error("conversation: save route", "err", err)
		return
	}
	if _, err := t.s.cleanSessions(ctx, t.c.ID); err != nil {
		log.Warn("conversation: an old session directory stays for now", "err", err)
	}
}

// outcome says how the turn ended, in the kinds that every interface reports.
func (t *routedTurn) outcome(ctx context.Context, res *run.Result, err error) outcome {
	t.mu.Lock()
	saveErr := t.saveErr
	t.mu.Unlock()
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errUserCancel):
		return outcome{status: TurnCancelled, resumable: true}
	case errors.Is(cause, errShutdown), errors.Is(cause, errLostClaim):
		return outcome{status: TurnFailed, failure: FailInterrupted, reason: reasonInterrupted, resumable: true}
	case saveErr != nil:
		err = saveErr
	case res != nil && res.SessionMismatch:
		err = routing.Fail(routing.KindCLIFailed, reasonNoSession)
	}
	if err == nil {
		return outcome{status: TurnCompleted, resumable: true}
	}
	t.s.logger(ctx).Error("conversation: turn failed", "conversation_id", t.c.ID, "turn_id", t.turn.ID, "kind", string(routing.KindOf(err)))
	out := outcome{status: TurnFailed, failure: FailureCode(routing.KindOf(err)), reason: "the turn could not be carried out", resumable: true}
	var known *routing.Error
	if errors.As(err, &known) {
		out.reason = known.Detail
		if !known.RetryAfter.IsZero() {
			out.retryAfter = max(known.RetryAfter.Sub(t.s.cfg.Now()), time.Second)
		}
	}
	return out
}

// recoverRoute drops what a lost turn had not confirmed. The session it would have left stays, and so do
// its files until their login is accounted for.
func (s *Service) recoverRoute(ctx context.Context, conversationID, turnID string) error {
	if s.routing == nil {
		return errors.New("conversation: routed conversations are not enabled")
	}
	for try := 0; ; try++ {
		r, err := s.routes.LoadRoute(ctx, conversationID)
		if err != nil {
			return err
		}
		r.abandon()
		// Saved even when nothing changes: with a new revision the lost worker can no longer save its own.
		_, err = s.routes.SaveRoute(ctx, conversationID, turnID, r)
		if !errors.Is(err, ErrRouteChanged) || try == maxClaimAttempts {
			return err
		}
	}
}
