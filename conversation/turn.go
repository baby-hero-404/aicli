package conversation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
)

const (
	writerBatch    = 32
	writerInterval = 100 * time.Millisecond
	storeTimeout   = 30 * time.Second
)

// writer persists a turn's events in batches and then hands them to live subscribers. Events
// are stored first so that anything a subscriber sees can also be replayed.
type writer struct {
	s              *Service
	conversationID string
	turnID         string
	log            *slog.Logger
	ch             chan Event
	done           chan struct{}

	mu     sync.Mutex // guards closed and the send on ch against close
	closed bool
	lost   bool // events could not be stored; read it after close
}

func (s *Service) newWriter(ctx context.Context, conversationID, turnID string) *writer {
	w := &writer{s: s, conversationID: conversationID, turnID: turnID, log: s.logger(ctx), ch: make(chan Event, 256), done: make(chan struct{})}
	go w.loop()
	return w
}

// emit queues an event. It blocks when the queue is full, which slows the CLI's output
// reader rather than losing events. An event emitted after close is dropped: a runtime that
// misbehaves and delivers output late must not be able to crash the host.
func (w *writer) emit(e Event) {
	e.TurnID = w.turnID
	e.Time = w.s.cfg.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.ch <- e
}

// close waits until everything queued has been stored. It is safe to call more than once.
func (w *writer) close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.ch)
	}
	w.mu.Unlock()
	<-w.done
}

func (w *writer) loop() {
	defer close(w.done)
	tick := time.NewTicker(writerInterval)
	defer tick.Stop()
	var batch []Event
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		stored, err := w.s.cfg.Store.AppendEvents(ctx, w.conversationID, batch)
		if err != nil {
			w.lost = true
			w.log.Error("conversation: store events", "conversation_id", w.conversationID, "turn_id", w.turnID, "err", err)
		} else {
			w.s.broker.publish(w.conversationID, stored)
		}
		batch = batch[:0]
	}
	for {
		select {
		case e, ok := <-w.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, e)
			if len(batch) >= writerBatch {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

// outcome is how a turn ended.
type outcome struct {
	status     TurnStatus
	failure    FailureCode
	retryAfter time.Duration
	sessionID  string // CLI session to remember ("" keeps the stored one)
	resumable  bool

	credsNotSaved bool
	accountID     string // with Config.Accounts
	// reason, route and history (MetaHistory) are for routed conversations.
	reason  string
	route   *TurnRoute
	history string
}

// runTurn carries out a claimed turn with execute and records how it ended. parent only supplies the
// values of its context, such as the ID of the request that sent the message; it is never cancelled.
func (s *Service) runTurn(parent context.Context, p Principal, c Conversation, t Turn, w *writer, execute func(ctx context.Context, usage *turnUsage) outcome) {
	defer s.wg.Done()
	defer s.release(p)

	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	defer context.AfterFunc(s.baseCtx, func() { cancel(context.Cause(s.baseCtx)) })()
	s.mu.Lock()
	s.running[t.ID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, t.ID)
		s.mu.Unlock()
	}()

	watchCtx, stopWatch := context.WithCancel(parent)
	var watchDone sync.WaitGroup
	watchDone.Add(1)
	go func() { defer watchDone.Done(); s.watch(watchCtx, t, cancel) }()

	var usage turnUsage
	out := execute(ctx, &usage)
	credsNotSaved, accountID := out.credsNotSaved, out.accountID
	s.remember(c.ID, accountID)

	stopWatch()
	watchDone.Wait()

	t.Status, t.Failure, t.RetryAfter, t.CredentialsNotSaved = out.status, out.failure, out.retryAfter, credsNotSaved
	t.AccountID, t.Reason, t.Route = accountID, out.reason, out.route
	t.FinishedAt = s.cfg.Now()
	if !s.stillOwned(parent, t.ID) {
		// RecoverStale took the turn, and says how it ended.
		w.close()
		s.logger(ctx).Warn("conversation: the turn was recovered while it ran", "conversation_id", c.ID, "turn_id", t.ID)
		s.auditEnd(ctx, p, t, false)
		return
	}
	final := Event{Kind: kindOf(out.status), Meta: map[string]string{}}
	maps.Copy(final.Meta, s.usageMeta(ctx, c.ID, usage))
	if out.failure != "" {
		final.Meta["failure"] = string(out.failure)
	}
	if out.retryAfter > 0 {
		final.Meta["retry_after_seconds"] = strconv.Itoa(int(out.retryAfter.Seconds()))
	}
	if credsNotSaved {
		final.Meta["credentials_not_saved"] = "true"
	}
	if accountID != "" {
		final.Meta["account_id"] = accountID
	}
	if out.reason != "" {
		final.Meta["reason"] = out.reason
	}
	if out.history != "" {
		final.Meta[MetaHistory] = out.history
	}
	if r := out.route; r != nil {
		for k, v := range map[string]string{"provider": r.Provider, "model": r.Model, "raw_model": r.RawModel, "tier": string(r.Tier), "effort": r.RawEffort, "reported_model": r.ReportedModel} {
			if v != "" {
				final.Meta[k] = v
			}
		}
	}
	w.emit(final)
	w.close() // the terminal event is stored before the conversation becomes idle

	fctx, fcancel := context.WithTimeout(context.Background(), storeTimeout)
	defer fcancel()
	err := s.cfg.Store.FinishTurn(fctx, t, out.sessionID, out.resumable)
	if err != nil {
		s.logger(ctx).Error("conversation: finish turn", "conversation_id", c.ID, "turn_id", t.ID, "err", err)
	}
	s.auditEnd(ctx, p, t, err == nil && !w.lost)
	if c.Routed() && out.status == TurnCompleted {
		s.summarizeLater(context.WithoutCancel(parent), c)
	}
}

// auditEnd records how a turn ended and, apart from that, whether its end and all its events were stored.
func (s *Service) auditEnd(ctx context.Context, p Principal, t Turn, stored bool) {
	more := []any{"stored", stored}
	if t.Failure != "" {
		more = append(more, "failure", string(t.Failure))
	}
	s.audit(ctx, p, ActionSend, t.ConversationID, t.ID, string(t.Status), more...)
}

// stillOwned renews the lease once more, so that nobody can recover the turn between its terminal event
// and FinishTurn. It is false when somebody already did.
func (s *Service) stillOwned(ctx context.Context, turnID string) bool {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	err := s.cfg.Store.RenewLease(ctx, turnID, s.cfg.Now().Add(s.cfg.LeaseDuration))
	if errors.Is(err, ErrTurnNotRunning) {
		return false
	}
	if err != nil {
		// Not a reason to lose the answer: FinishTurn asks the store again.
		s.logger(ctx).Warn("conversation: renew lease", "turn_id", turnID, "err", err)
	}
	return true
}

func kindOf(s TurnStatus) stream.Kind {
	switch s {
	case TurnCompleted:
		return stream.KindTurnCompleted
	case TurnCancelled:
		return stream.KindTurnCancelled
	}
	return stream.KindTurnFailed
}

// watch renews the turn's lease and applies cancel requests recorded by any instance.
func (s *Service) watch(ctx context.Context, t Turn, cancel context.CancelCauseFunc) {
	renew := time.NewTicker(s.cfg.LeaseDuration / 4)
	defer renew.Stop()
	poll := time.NewTicker(s.cfg.CancelPoll)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-renew.C:
			err := s.cfg.Store.RenewLease(ctx, t.ID, s.cfg.Now().Add(s.cfg.LeaseDuration))
			if errors.Is(err, ErrTurnNotRunning) {
				// Someone took this instance for dead and closed the turn.
				cancel(errLostClaim)
				return
			}
			if err != nil && ctx.Err() == nil {
				s.logger(ctx).Warn("conversation: renew lease", "turn_id", t.ID, "err", err)
			}
		case <-poll.C:
			ids, err := s.cfg.Store.CancelRequested(ctx, []string{t.ID})
			if err != nil {
				if ctx.Err() == nil {
					s.logger(ctx).Warn("conversation: poll cancel", "turn_id", t.ID, "err", err)
				}
				continue
			}
			if len(ids) > 0 {
				cancel(errUserCancel)
				return
			}
		}
	}
}

// execute resolves and runs the turn and works out how it ended. It also reports whether
// refreshed credentials could not be saved, and the account used (with Config.Accounts).
func (s *Service) execute(ctx context.Context, p Principal, c Conversation, t Turn, message string, w *writer, usage *turnUsage) outcome {
	out, credsNotSaved, accountID := s.executeProfile(ctx, p, c, t, message, w, usage)
	out.credsNotSaved, out.accountID = credsNotSaved, accountID
	usage.sessionID = out.sessionID
	return out
}

func (s *Service) executeProfile(ctx context.Context, p Principal, c Conversation, t Turn, message string, w *writer, usage *turnUsage) (outcome, bool, string) {
	prof, ok := profileset.Lookup(c.Profile)
	if !ok {
		s.logger(ctx).Error("conversation: unknown profile", "conversation_id", c.ID, "profile", c.Profile)
		return failed(FailRunFailed, c), false, ""
	}
	base, err := s.cfg.Resolver.Resolve(ctx, p, c)
	if err != nil {
		s.logger(ctx).Error("conversation: resolve", "conversation_id", c.ID, "turn_id", t.ID, "err", err)
		return failed(FailRunFailed, c), false, ""
	}
	// Everything the client could influence is set here, over whatever the resolver returned.
	// The model and effort were checked against the allowlist when the turn was accepted.
	base.Profile, base.Command, base.Args, base.ExtraArgs = c.Profile, prof.Command, prof.Args, nil
	base.Prompt, base.ResumeSessionID = message, c.SessionID
	base.PromptViaStdin = true // a CLI that reads a prompt file shows it among its tool calls
	usage.resumed = c.SessionID != ""
	if t.Model != "" {
		base.Model = t.Model
	}
	if t.Effort != "" {
		base.Effort = t.Effort
	}
	var output atomic.Int64 // assistant text and tool calls seen, for RetryBeforeOutput
	base.OnEvent = func(e stream.Event) {
		if e.Kind == stream.KindAssistantText || e.Kind == stream.KindToolUse {
			output.Add(1)
		}
		forward(w, e, usage)
	}
	if s.cfg.Accounts != nil {
		return s.executeOnAccount(ctx, p, c, t, base, &output)
	}

	res, runErr := s.cfg.Runner.Run(ctx, base)

	credsNotSaved := false
	if res != nil && len(res.UpdatedCredentialFiles) > 0 {
		sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
		if err := s.cfg.Resolver.SaveCredentials(sctx, p, c, res.UpdatedCredentialFiles); err != nil {
			credsNotSaved = true
			s.logger(ctx).Error("conversation: save refreshed credentials", "conversation_id", c.ID, "turn_id", t.ID, "err", err)
		}
		scancel()
	}
	return s.classify(ctx, c, res, runErr), credsNotSaved, ""
}

// executeOnAccount runs the turn through the account pool: the principal's accounts only, the
// previous turn's account first. The pool keeps refreshed logins and records cooldowns and
// quarantines itself.
func (s *Service) executeOnAccount(ctx context.Context, p Principal, c Conversation, t Turn, base run.Request, output *atomic.Int64) (outcome, bool, string) {
	acc := s.cfg.Accounts
	if len(base.CredentialFiles) > 0 || len(base.CredentialEnv) > 0 {
		s.logger(ctx).Error("conversation: the resolver returned credentials while accounts are configured", "conversation_id", c.ID, "turn_id", t.ID)
		return failed(FailRunFailed, c), false, ""
	}
	subj, err := acc.Subject(ctx, p)
	if err != nil {
		s.logger(ctx).Error("conversation: account subject", "conversation_id", c.ID, "turn_id", t.ID, "err", err)
		return failed(FailRunFailed, c), false, ""
	}
	prefer := s.preferred(c.ID)
	for attempt := 0; ; attempt++ {
		res, accountID, runErr := acc.Pool.RunWith(ctx, base, account.RunOptions{Prefer: prefer, Subject: &subj})
		retry := acc.RetryBeforeOutput && runErr == nil && res != nil &&
			(res.QuotaExceeded || res.AuthInvalidConfirmed) && output.Load() == 0 &&
			attempt < maxAccountRetries && ctx.Err() == nil
		if retry {
			s.logger(ctx).Info("conversation: retry on another account", "conversation_id", c.ID, "turn_id", t.ID, "account_id", accountID)
			prefer = ""
			continue
		}
		var na *account.NoAccountError
		switch {
		case errors.As(runErr, &na) && context.Cause(ctx) == nil:
			if na.Kind == account.KindQuota {
				var wait time.Duration
				if !na.RetryAfter.IsZero() {
					wait = max(na.RetryAfter.Sub(s.cfg.Now()), 0)
				}
				return outcome{status: TurnFailed, failure: FailQuotaExceeded, retryAfter: wait, resumable: c.Resumable}, false, ""
			}
			return failed(FailNoAccount, c), false, ""
		case errors.Is(runErr, account.ErrCredentialWriteBack) && res != nil:
			s.logger(ctx).Error("conversation: save refreshed credentials", "conversation_id", c.ID, "turn_id", t.ID, "account_id", accountID, "err", runErr)
			return s.classify(ctx, c, res, nil), true, accountID
		}
		return s.classify(ctx, c, res, runErr), false, accountID
	}
}

// forward passes a decoded CLI event to the writer. The turn's own start and end events are
// produced by the service from run.Result, which is authoritative; the CLI's are only mined
// for usage numbers.
func forward(w *writer, e stream.Event, usage *turnUsage) {
	switch e.Kind {
	case stream.KindTurnStarted:
	case stream.KindTurnCompleted, stream.KindTurnFailed:
		if len(e.Meta) > 0 {
			usage.take(e.Meta)
		}
	default:
		w.emit(Event{Kind: e.Kind, Text: e.Text, Tool: e.Tool, Meta: e.Meta})
	}
}

func failed(code FailureCode, c Conversation) outcome {
	return outcome{status: TurnFailed, failure: code, resumable: c.Resumable}
}

func (s *Service) classify(ctx context.Context, c Conversation, res *run.Result, runErr error) outcome {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errUserCancel):
		return outcome{status: TurnCancelled, resumable: c.Resumable, sessionID: sessionOf(res)}
	case errors.Is(cause, errShutdown), errors.Is(cause, errLostClaim):
		return failed(FailInterrupted, c)
	}
	if runErr != nil {
		s.logger(ctx).Error("conversation: run failed", "conversation_id", c.ID, "err", runErr)
		return failed(FailRunFailed, c)
	}
	switch {
	case res.SessionMismatch:
		// The CLI started a new session for an ID it no longer knows. Its ID is discarded.
		return outcome{status: TurnFailed, failure: FailSessionExpired, resumable: false}
	case res.QuotaExceeded:
		return outcome{status: TurnFailed, failure: FailQuotaExceeded, retryAfter: res.QuotaCooldown, resumable: c.Resumable, sessionID: res.SessionID}
	case res.AuthInvalid:
		return outcome{status: TurnFailed, failure: FailAuthInvalid, resumable: c.Resumable, sessionID: res.SessionID}
	case res.AwaitingInput:
		return outcome{status: TurnFailed, failure: FailAwaitingInput, resumable: c.Resumable, sessionID: res.SessionID}
	case !res.Success:
		return outcome{status: TurnFailed, failure: FailRunFailed, resumable: c.Resumable, sessionID: res.SessionID}
	}
	return outcome{status: TurnCompleted, resumable: true, sessionID: res.SessionID}
}

func sessionOf(res *run.Result) string {
	if res == nil || res.SessionMismatch {
		return ""
	}
	return res.SessionID
}

// RecoverStale marks turns whose owner went away (lease expired) as interrupted, so the
// conversation can be used again. Call it at startup and periodically. It returns how many
// turns it recovered. A turn whose recovery fails halfway is tried again once the lease of the
// attempt has ended.
func (s *Service) RecoverStale(ctx context.Context) (int, error) {
	stale, err := s.cfg.Store.StaleTurns(ctx, s.cfg.Now())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, t := range stale {
		s.mu.Lock()
		_, local := s.running[t.ID]
		s.mu.Unlock()
		if local {
			continue
		}
		switch err := s.recoverTurn(ctx, t.ID); {
		case err == nil:
			n++
		case errors.Is(err, ErrTurnNotRunning):
			// Its worker finished or renewed it since it was listed, or another instance recovers it.
		default:
			s.logger(ctx).Error("conversation: recover", "turn_id", t.ID, "err", err)
		}
	}
	return n, nil
}

func (s *Service) recoverTurn(ctx context.Context, id string) error {
	now := s.cfg.Now()
	t, err := s.cfg.Store.ClaimStaleTurn(ctx, id, now, now.Add(s.cfg.LeaseDuration))
	if err != nil {
		return fmt.Errorf("claim: %w", err)
	}
	// From here on the worker that lost the turn can neither renew nor finish it.
	c, err := s.cfg.Store.GetConversation(ctx, t.ConversationID)
	if err != nil {
		return fmt.Errorf("load conversation: %w", err)
	}
	ev := Event{TurnID: t.ID, Time: now, Kind: stream.KindTurnFailed, Meta: map[string]string{"failure": string(FailInterrupted)}}
	if c.Routed() {
		t.Reason = reasonInterrupted
		ev.Meta["reason"] = reasonInterrupted
		if err := s.recoverRoute(ctx, c.ID, t.ID); err != nil {
			return fmt.Errorf("route: %w", err)
		}
	}
	stored, err := s.cfg.Store.AppendEvents(ctx, t.ConversationID, []Event{ev})
	if err != nil {
		return fmt.Errorf("store event: %w", err)
	}
	s.broker.publish(t.ConversationID, stored)
	t.Status, t.Failure, t.FinishedAt = TurnFailed, FailInterrupted, now
	if err := s.cfg.Store.FinishTurn(ctx, t, "", c.Resumable); err != nil {
		return fmt.Errorf("finish turn: %w", err)
	}
	s.audit(ctx, Principal(""), ActionSend, t.ConversationID, t.ID, "recovered", "stored", true)
	return nil
}
