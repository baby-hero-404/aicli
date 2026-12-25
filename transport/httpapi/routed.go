package httpapi

import (
	"cmp"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

// StatusOf returns the HTTP status of an error kind. KindCancelled and KindInterrupted have none: the
// caller of the one has gone, and only a turn reports the other.
func StatusOf(k routing.Kind) int {
	switch k {
	case routing.KindInvalidRequest:
		return http.StatusBadRequest
	case routing.KindUnauthenticated:
		return http.StatusUnauthorized
	case routing.KindForbidden:
		return http.StatusForbidden
	case routing.KindNotFound, routing.KindNoEligibleRoute:
		return http.StatusNotFound
	case routing.KindChoiceExpired, routing.KindConflict, routing.KindModelUnavailable, routing.KindLoginUnavailable:
		return http.StatusConflict
	case routing.KindSelectionConflict, routing.KindUnsupportedCapability, routing.KindUnsupportedEffort, routing.KindTransferRefused:
		return http.StatusUnprocessableEntity
	case routing.KindRateLimited, routing.KindQuotaExhausted:
		return http.StatusTooManyRequests
	case routing.KindBusy, routing.KindCatalogUnavailable, routing.KindSummaryUnavailable, routing.KindAttemptsExhausted:
		return http.StatusServiceUnavailable
	case routing.KindAuthFailed, routing.KindCLIFailed, routing.KindOutputLimit:
		return http.StatusBadGateway
	case routing.KindTimeout:
		return http.StatusGatewayTimeout
	}
	return http.StatusInternalServerError
}

// routed adds the endpoints of an aicli.Client to mux.
func (a *api) routed(mux *http.ServeMux) {
	mux.HandleFunc("GET /models", a.route(a.models))
	mux.HandleFunc("POST /ask", a.route(a.ask))
	mux.HandleFunc("POST /runs", a.route(a.runTask))
	mux.HandleFunc("GET /routing/preferences", a.route(a.preferences))
	mux.HandleFunc("PATCH /routing/preferences", a.route(a.patchPreferences))
	mux.HandleFunc("GET /routing/policy", a.route(a.policy))
	mux.HandleFunc("PATCH /routing/policy", a.route(a.patchPolicy))
	if a.svc == nil {
		return
	}
	mux.HandleFunc("POST /conversations", a.route(a.createRouted))
	mux.HandleFunc("GET /conversations", a.route(a.listRouted))
	mux.HandleFunc("GET /conversations/{id}", a.route(a.getRouted))
	mux.HandleFunc("POST /conversations/{id}/messages", a.route(a.sendRouted))
	mux.HandleFunc("POST /conversations/{id}/switch", a.route(a.switchRoute))
}

// clientError answers with the kind and the safe sentence of a *routing.Error.
func (a *api) clientError(w http.ResponseWriter, err error) { a.failedCall(w, err, nil) }

// failedCall is clientError for a call that may have started CLIs.
func (a *api) failedCall(w http.ResponseWriter, err error, attempts []aicli.Attempt) {
	var e *routing.Error
	if !errors.As(err, &e) {
		e = &routing.Error{Kind: routing.KindInternal, Err: err}
	}
	if e.Kind == routing.KindInternal {
		httpx.Logger(w, a.log).Error("httpapi: internal error", "err", err)
	}
	if wait := e.RetryAfter.Sub(a.cfg.Now()); !e.RetryAfter.IsZero() && wait > 0 && e.Kind != routing.KindAttemptsExhausted {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	}
	a.json(w, StatusOf(e.Kind), errorDTO{httpx.NewErrorBody(w, string(e.Kind), e.Detail), toAttempts(attempts)})
}

// errorDTO is the error of a call, with what it started before it failed.
type errorDTO struct {
	httpx.ErrorBody
	Attempts []attemptDTO `json:"attempts,omitempty"`
}

// selectionDTO holds the keys that GET /models gave out, by what they choose.
type selectionDTO struct {
	Provider  string   `json:"provider"`
	Model     string   `json:"model"`
	Tier      string   `json:"tier"`
	Effort    string   `json:"effort"`
	RawEffort string   `json:"rawEffort"`
	Fallbacks []string `json:"fallbacks"`
}

// options is everything that a client may say about a route: keys, and the name of a profile.
func (s selectionDTO) options(profile string) []aicli.Option {
	var keys []string
	for _, k := range append([]string{s.Provider, s.Model, s.Tier, s.Effort, s.RawEffort}, s.Fallbacks...) {
		if k != "" {
			keys = append(keys, k)
		}
	}
	var out []aicli.Option
	if len(keys) > 0 {
		out = append(out, aicli.WithChoices(keys...))
	}
	if profile != "" {
		out = append(out, aicli.WithProfile(profile))
	}
	return out
}

type routeDTO struct {
	Provider      string       `json:"provider"`
	Model         string       `json:"model,omitempty"`
	RawModel      string       `json:"rawModel"`
	Tier          model.Tier   `json:"tier,omitempty"`
	Effort        model.Effort `json:"effort,omitempty"`
	RawEffort     string       `json:"rawEffort,omitempty"`
	ReportedModel string       `json:"reportedModel,omitempty"`
	// Relaxed names the choices that were given up, as the call allowed.
	Relaxed []string `json:"relaxed,omitempty"`
}

type resultDTO struct {
	Text            string          `json:"text"`
	Requested       requestedDTO    `json:"requested"`
	Route           routeDTO        `json:"route"`
	Attempts        []attemptDTO    `json:"attempts,omitempty"`
	Dispatches      int             `json:"dispatches"`
	ElapsedMS       int64           `json:"elapsedMs"`
	SchemaDelivered bool            `json:"schemaDelivered,omitempty"`
	Usage           *usageDTO       `json:"usage,omitempty"`
	Dropped         []routing.Field `json:"dropped,omitempty"`
}

// attemptDTO is one start of a CLI. Which account it used is only in the log.
type attemptDTO struct {
	Provider string `json:"provider"`
	RawModel string `json:"rawModel"`
	// Reason is why it failed, absent for an answer.
	Reason    routing.Kind `json:"reason,omitempty"`
	StartedAt time.Time    `json:"startedAt"`
	ElapsedMS int64        `json:"elapsedMs"`
}

func toAttempts(list []aicli.Attempt) []attemptDTO {
	var out []attemptDTO
	for _, a := range list {
		out = append(out, attemptDTO{Provider: a.Provider, RawModel: a.RawModel, Reason: a.Reason, StartedAt: a.Started, ElapsedMS: a.Elapsed.Milliseconds()})
	}
	return out
}

type requestedDTO struct {
	Provider  string       `json:"provider,omitempty"`
	Model     string       `json:"model,omitempty"`
	RawModel  string       `json:"rawModel,omitempty"`
	Tier      model.Tier   `json:"tier,omitempty"`
	Effort    model.Effort `json:"effort,omitempty"`
	RawEffort string       `json:"rawEffort,omitempty"`
}

type usageDTO struct {
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"costUsd"`
}

func toResult(r aicli.Result) resultDTO {
	q, x := r.Requested, r.Route
	out := resultDTO{
		Text: r.Text, Attempts: toAttempts(r.Attempts), Dispatches: r.Dispatches, ElapsedMS: r.Elapsed.Milliseconds(), SchemaDelivered: r.SchemaDelivered, Dropped: r.Dropped,
		Requested: requestedDTO{Provider: q.Provider, Model: q.Model, RawModel: q.RawModel, Tier: q.Tier, Effort: q.Effort, RawEffort: q.RawEffort},
		Route:     routeDTO{Provider: x.Provider, Model: x.Model, RawModel: x.RawModel, Tier: x.Tier, Effort: x.Effort, RawEffort: x.RawEffort, ReportedModel: x.ReportedModel},
	}
	if out.Requested.Provider == "" {
		out.Requested.Provider = q.RawProvider
	}
	for _, f := range []struct {
		name string
		on   bool
	}{{"provider", x.Relaxed.Provider}, {"model", x.Relaxed.Model}, {"effort", x.Relaxed.Effort}, {"tier", x.Relaxed.Tier}} {
		if f.on {
			out.Route.Relaxed = append(out.Route.Relaxed, f.name)
		}
	}
	if r.Usage != nil {
		out.Usage = &usageDTO{Tokens: r.Usage.Tokens, CostUSD: r.Usage.CostUSD}
	}
	return out
}

// models lists the choices for a prompt, or with ?for= another kind of call.
func (a *api) models(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	op := cmp.Or(routing.Operation(r.URL.Query().Get("for")), routing.OpAsk)
	list, err := a.cfg.Client.ChoiceList(r.Context(), op)
	if err != nil {
		a.clientError(w, err)
		return
	}
	a.json(w, http.StatusOK, list)
}

// limited applies the message limit to whatever starts a CLI.
func (a *api) limited(w http.ResponseWriter, p conversation.Principal) bool {
	ok, wait := a.sends.allow(p, a.cfg.Now())
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		a.fail(w, http.StatusTooManyRequests, string(routing.KindRateLimited), "too many messages, slow down")
	}
	return !ok
}

type askRequest struct {
	Prompt    string       `json:"prompt"`
	Profile   string       `json:"profile"`
	Selection selectionDTO `json:"selection"`
}

func (a *api) ask(w http.ResponseWriter, r *http.Request, p conversation.Principal) {
	var req askRequest
	if !a.decode(w, r, &req) || a.limited(w, p) {
		return
	}
	// The answer can take longer than the server gives ordinary requests.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	res, err := a.cfg.Client.Ask(r.Context(), req.Prompt, req.Selection.options(req.Profile)...)
	a.result(w, res, err)
}

type runRequest struct {
	Prompt    string       `json:"prompt"`
	Task      string       `json:"task"`
	Profile   string       `json:"profile"`
	Selection selectionDTO `json:"selection"`
}

func (a *api) runTask(w http.ResponseWriter, r *http.Request, p conversation.Principal) {
	var req runRequest
	if !a.decode(w, r, &req) || a.limited(w, p) {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	res, err := a.cfg.Client.RunTask(r.Context(), req.Task, req.Prompt, nil, req.Selection.options(req.Profile)...)
	a.result(w, res, err)
}

func (a *api) result(w http.ResponseWriter, res aicli.Result, err error) {
	httpx.NoteAttempts(w, len(res.Attempts))
	if err != nil {
		a.failedCall(w, err, res.Attempts)
		return
	}
	a.json(w, http.StatusOK, toResult(res))
}

type settingsDTO struct {
	Revision uint64 `json:"revision"`
	// Settings are the caller's own, or the administrator's; Effective is what applies, and Sources say
	// which layer each field of it comes from.
	Settings  routing.Settings                 `json:"settings"`
	Effective routing.Settings                 `json:"effective"`
	Sources   map[routing.Field]routing.Source `json:"sources"`
	Editable  []routing.Field                  `json:"editable"`
}

func (a *api) settings(w http.ResponseWriter, s aicli.Settings, err error) {
	if err != nil {
		a.clientError(w, err)
		return
	}
	a.json(w, http.StatusOK, toSettings(s))
}

func toSettings(s aicli.Settings) settingsDTO {
	out := settingsDTO{Revision: s.Revision, Settings: s.Own, Effective: s.Settings, Sources: s.Origin, Editable: s.Editable}
	if out.Editable == nil {
		out.Editable = []routing.Field{}
	}
	return out
}

type patchRequest struct {
	Revision *uint64 `json:"revision"`
	routing.Patch
}

func (a *api) patch(w http.ResponseWriter, r *http.Request) (patchRequest, bool) {
	var req patchRequest
	if !a.decode(w, r, &req) {
		return req, false
	}
	if req.Revision == nil {
		a.fail(w, http.StatusBadRequest, string(routing.KindInvalidRequest), "revision is required")
		return req, false
	}
	return req, true
}

func (a *api) preferences(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	s, err := a.cfg.Client.Preferences(r.Context())
	a.settings(w, s, err)
}

func (a *api) patchPreferences(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	if req, ok := a.patch(w, r); ok {
		s, err := a.cfg.Client.UpdatePreferences(r.Context(), req.Patch, *req.Revision)
		a.settings(w, s, err)
	}
}

func (a *api) policy(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	s, err := a.cfg.Client.Policy(r.Context())
	a.settings(w, s, err)
}

func (a *api) patchPolicy(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	if req, ok := a.patch(w, r); ok {
		s, err := a.cfg.Client.UpdatePolicy(r.Context(), req.Patch, *req.Revision)
		a.settings(w, s, err)
	}
}

type routedDTO struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Task  string `json:"task,omitempty"`
	// Route is what the next message uses if it names nothing. If a switch was asked for, SwitchTo is the
	// provider that it goes to, or AnotherLogin says that only the login changes. Lists leave them out.
	Route          *routeDTO       `json:"route,omitempty"`
	SwitchTo       string          `json:"switchTo,omitempty"`
	AnotherLogin   bool            `json:"anotherLogin,omitempty"`
	CanSwitchLogin bool            `json:"canSwitchLogin,omitempty"`
	Locks          []routing.Field `json:"locks,omitempty"`
	Resumable      bool            `json:"resumable"`
	ActiveTurnID   string          `json:"activeTurnId,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
}

func toRouted(c conversation.Conversation) routedDTO {
	return routedDTO{
		ID: c.ID, Title: c.Title, Task: c.Task, Resumable: c.Resumable, ActiveTurnID: c.ActiveTurnID,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

func toTurnRoute(r conversation.TurnRoute) *routeDTO {
	return &routeDTO{Provider: r.Provider, Model: r.Model, RawModel: r.RawModel, Tier: r.Tier, Effort: r.Effort, RawEffort: r.RawEffort, ReportedModel: r.ReportedModel}
}

// info answers with a conversation and its route.
func (a *api) info(w http.ResponseWriter, r *http.Request, h *aicli.Conversation, status int) {
	in, err := h.Info(r.Context())
	if err != nil {
		a.clientError(w, err)
		return
	}
	a.json(w, status, toInfo(in))
}

func toInfo(in aicli.ConversationInfo) routedDTO {
	d := toRouted(in.Conversation)
	d.Route, d.SwitchTo, d.Locks = toTurnRoute(in.Route.Now), in.Route.SwitchTo, in.Route.Locks
	d.AnotherLogin, d.CanSwitchLogin = in.Route.AnotherLogin, in.Route.CanSwitchLogin
	return d
}

// handle opens the conversation of the path.
func (a *api) handle(w http.ResponseWriter, r *http.Request) (*aicli.Conversation, bool) {
	id, ok := a.pathID(w, r, "id")
	if !ok {
		return nil, false
	}
	h, err := a.cfg.Client.OpenConversation(r.Context(), id)
	if err != nil {
		a.clientError(w, err)
		return nil, false
	}
	return h, true
}

type createRoutedRequest struct {
	Title      string       `json:"title"`
	Task       string       `json:"task"`
	Profile    string       `json:"profile"`
	Selection  selectionDTO `json:"selection"`
	LockModel  bool         `json:"lockModel"`
	LockEffort bool         `json:"lockEffort"`
}

func (a *api) createRouted(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	var req createRoutedRequest
	if !a.decode(w, r, &req) {
		return
	}
	h, err := a.cfg.Client.NewConversation(r.Context(), aicli.ConversationSettings{
		Title: req.Title, Task: req.Task, LockModel: req.LockModel, LockEffort: req.LockEffort,
	}, req.Selection.options(req.Profile)...)
	if err != nil {
		a.clientError(w, err)
		return
	}
	a.info(w, r, h, http.StatusCreated)
}

func (a *api) listRouted(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	limit, ok := a.intParam(w, r, "limit", 20, 1, 100)
	if !ok {
		return
	}
	items, next, err := a.cfg.Client.Conversations(r.Context(), r.URL.Query().Get("cursor"), int(limit))
	if err != nil {
		a.clientError(w, err)
		return
	}
	out := []routedDTO{}
	for _, c := range items {
		if c.Routed() {
			out = append(out, toRouted(c))
		}
	}
	a.json(w, http.StatusOK, routedPage{out, next})
}

type routedPage struct {
	Items      []routedDTO `json:"items"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

func (a *api) getRouted(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	if h, ok := a.handle(w, r); ok {
		a.info(w, r, h, http.StatusOK)
	}
}

type sendRoutedRequest struct {
	Message         string       `json:"message"`
	ClientMessageID string       `json:"clientMessageId"`
	Profile         string       `json:"profile"`
	Selection       selectionDTO `json:"selection"`
}

func (a *api) sendRouted(w http.ResponseWriter, r *http.Request, p conversation.Principal) {
	var req sendRoutedRequest
	id, ok := a.pathID(w, r, "id")
	if !ok || !a.decode(w, r, &req) || a.limited(w, p) {
		return
	}
	t, duplicate, err := a.cfg.Client.Conversation(id).Send(r.Context(), req.Message, req.ClientMessageID, req.Selection.options(req.Profile)...)
	if err != nil {
		a.clientError(w, err)
		return
	}
	status := http.StatusAccepted
	if duplicate {
		status = http.StatusOK
	}
	a.json(w, status, toSent(t))
}

// sentDTO is a turn that was started, or for a message that was sent before what became of it.
type sentDTO struct {
	turnDTO
	Failure string    `json:"failure,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Route   *routeDTO `json:"route,omitempty"`
}

func toSent(t conversation.Turn) sentDTO {
	d := sentDTO{turnDTO: toTurn(t), Failure: string(t.Failure), Reason: t.Reason}
	if t.Route != nil {
		d.Route = toTurnRoute(*t.Route)
	}
	return d
}

// switchRequest names another provider, or asks for another login of the same one. The server picks that login:
// a client never learns which there are.
type switchRequest struct {
	Profile      string       `json:"profile"`
	Selection    selectionDTO `json:"selection"`
	AnotherLogin bool         `json:"anotherLogin"`
}

// switchRoute records the request; the next message carries it out.
func (a *api) switchRoute(w http.ResponseWriter, r *http.Request, _ conversation.Principal) {
	var req switchRequest
	id, ok := a.pathID(w, r, "id")
	if !ok || !a.decode(w, r, &req) {
		return
	}
	h, to := a.cfg.Client.Conversation(id), req.Selection.options(req.Profile)
	var err error
	switch {
	case req.AnotherLogin && len(to) > 0:
		a.fail(w, http.StatusBadRequest, string(routing.KindInvalidRequest), "ask for another login or for another provider, not both")
		return
	case req.AnotherLogin:
		_, err = h.SwitchLogin(r.Context(), "")
	default:
		_, err = h.SwitchProvider(r.Context(), to...)
	}
	if err != nil {
		a.clientError(w, err)
		return
	}
	a.info(w, r, h, http.StatusAccepted)
}
