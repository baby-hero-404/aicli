// Package accountapi serves an HTTP API to manage the accounts of an account.Store from a
// browser: list them with their state, add one by file import or API key, change its label,
// priority, models and access, reorder, check, re-login, clear cooldowns and remove it.
//
// The host authenticates the request and returns an account.Subject; aicli keeps no users. A
// user sees the accounts they manage in full and the ones they may use as a summary; an
// administrator manages every account. Credentials are write-only: no response carries a login
// file or a key.
//
// A login in a browser terminal (PTY capture) is two pieces: POST /login/ticket here, and a
// capture/wsgorilla.Handler the host mounts with OnComplete set to Handler.CompleteLogin and the
// scope TicketScope.
package accountapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

// TicketScope is the ticket scope of a login terminal; pass it to wsgorilla.Handler.ServeTerminal.
const TicketScope = "aicli-account-login"

// Config configures the handler.
type Config struct {
	// Store holds the accounts. Required.
	Store account.Store
	// Authenticate identifies the caller. An error, or a subject without a UserID, is 401.
	// Required.
	Authenticate func(*http.Request) (account.Subject, error)
	// Policy says what a non-administrator may do with access settings.
	Policy account.Policy
	// Profiles are the profiles offered for new accounts. Each must have a credential
	// provider. Required.
	Profiles []string
	// Models are the model names an account may be restricted to, per profile: use the same map
	// as conversation.Config.Models.
	Models map[string][]string
	// CLIs reports effort levels; nil means the built-in registry.
	CLIs *cli.Registry
	// Checker runs auth checks (a *run.Runner); nil makes /check answer 501. CheckBase returns
	// where a check runs (workspace, image) and a cleanup; required with Checker.
	Checker   account.Checker
	CheckBase func(ctx context.Context) (run.Request, func(), error)
	// Discovery lists and refreshes the models each account offers; nil makes GET /models and
	// POST /accounts/{id}/discovery answer 501. DiscoverySimulated marks responses as simulated.
	Discovery          *discovery.Service
	DiscoverySimulated bool
	// PTYLogin says the host mounted a login terminal (see the package comment); without it
	// /login/ticket answers 501. Tickets defaults to an in-memory store, which is right for one
	// replica only.
	PTYLogin bool
	Tickets  ticket.Store

	// AllowedOrigins and AllowNoOrigin are the origin policy, as in transport/httpapi.
	AllowedOrigins []string
	AllowNoOrigin  bool
	// MaxBodyBytes caps request bodies (default 1 MiB: login files are small).
	MaxBodyBytes int64
	// Logger receives one record per request and the errors behind them; never a body, a query or a
	// header. Defaults to discarding.
	Logger *slog.Logger
	// RequestID returns the ID that a trusted proxy gave the request, 1 to 128 characters of A-Z, a-z,
	// 0-9, '.', '_' and '-'. Without it, or when it returns something else, the handler makes the ID. A
	// client must not be able to choose it.
	RequestID func(*http.Request) string
	// Now is for tests.
	Now func() time.Time
}

// Handler is the account API. Mount it under a prefix with http.StripPrefix.
type Handler struct {
	cfg      Config
	log      *slog.Logger
	mux      *http.ServeMux
	observed http.Handler // mux, with request IDs and access records
	profiles map[string]profile.Profile
}

// NewHandler validates cfg and returns the handler.
func NewHandler(cfg Config) (*Handler, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("accountapi: Store is required")
	case cfg.Authenticate == nil:
		return nil, errors.New("accountapi: Authenticate is required")
	case len(cfg.Profiles) == 0:
		return nil, errors.New("accountapi: at least one profile is required")
	case cfg.Checker != nil && cfg.CheckBase == nil:
		return nil, errors.New("accountapi: Checker needs CheckBase")
	}
	profiles := map[string]profile.Profile{}
	for _, ref := range cfg.Profiles {
		p, ok := profileset.Lookup(ref)
		if !ok || p.CredentialProvider == "" {
			return nil, fmt.Errorf("accountapi: profile %q does not exist or has no credential provider", ref)
		}
		profiles[ref] = p
	}
	if cfg.CLIs == nil {
		reg, err := builtin.New()
		if err != nil {
			return nil, fmt.Errorf("accountapi: %w", err)
		}
		cfg.CLIs = reg
	}
	if cfg.Tickets == nil {
		cfg.Tickets = ticket.NewMemory(0)
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	h := &Handler{cfg: cfg, log: cfg.Logger, mux: http.NewServeMux(), profiles: profiles}
	h.mux.HandleFunc("GET /providers", h.route(h.providers))
	h.mux.HandleFunc("GET /models", h.route(h.models))
	h.mux.HandleFunc("GET /accounts", h.route(h.list))
	h.mux.HandleFunc("POST /accounts", h.route(h.create))
	h.mux.HandleFunc("POST /accounts/reorder", h.route(h.reorder))
	h.mux.HandleFunc("PATCH /accounts/{id}", h.route(h.patch))
	h.mux.HandleFunc("DELETE /accounts/{id}", h.route(h.remove))
	h.mux.HandleFunc("PUT /accounts/{id}/credentials", h.route(h.replaceCredentials))
	h.mux.HandleFunc("POST /accounts/{id}/check", h.route(h.check))
	h.mux.HandleFunc("POST /accounts/{id}/discovery", h.route(h.discover))
	h.mux.HandleFunc("POST /accounts/{id}/clear-cooldown", h.route(h.clearCooldown))
	h.mux.HandleFunc("POST /login/ticket", h.route(h.loginTicket))
	h.observed = httpx.Observe(h.mux, cfg.Logger, cfg.RequestID)
	return h, nil
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.observed.ServeHTTP(w, r) }

type handlerFunc func(w http.ResponseWriter, r *http.Request, s account.Subject)

// route applies the origin policy, then authentication, before anything reaches the store.
func (h *Handler) route(fn handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !httpx.OriginAllowed(r, h.cfg.AllowedOrigins, h.cfg.AllowNoOrigin) {
			h.fail(w, http.StatusForbidden, "origin_not_allowed", "origin not allowed")
			return
		}
		s, err := h.cfg.Authenticate(r)
		if err != nil || s.UserID == "" {
			h.fail(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
			return
		}
		fn(w, r, s)
	}
}

func (h *Handler) fail(w http.ResponseWriter, status int, code, msg string) {
	h.json(w, status, httpx.NewErrorBody(w, code, msg))
}

func (h *Handler) json(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		httpx.Logger(w, h.log).Warn("accountapi: write response", "err", err)
	}
}

func (h *Handler) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if e := httpx.Decode(w, r, h.cfg.MaxBodyBytes, dst); e != nil {
		h.fail(w, e.Status, e.Code, e.Message)
		return false
	}
	return true
}

// storeError maps an error of the store or of validation to a response. Validation messages
// come from package account and name fields, never credentials.
func (h *Handler) storeError(w http.ResponseWriter, err error) {
	var de *httpx.DecodeError
	switch {
	case errors.As(err, &de):
		h.fail(w, de.Status, de.Code, de.Message)
	case errors.Is(err, account.ErrNotFound):
		h.fail(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, account.ErrForbidden):
		h.fail(w, http.StatusForbidden, "forbidden", strings.TrimPrefix(err.Error(), account.ErrForbidden.Error()+": "))
	case errors.Is(err, account.ErrExists):
		h.fail(w, http.StatusConflict, "exists", "an account with this ID already exists")
	case errors.Is(err, account.ErrRevisionConflict):
		h.fail(w, http.StatusConflict, "conflict", "the account changed meanwhile; try again")
	case errors.Is(err, account.ErrLeaseActive):
		h.fail(w, http.StatusConflict, "lease_active", "a run is using the account")
	case errors.Is(err, account.ErrInvalidAccount):
		h.fail(w, http.StatusBadRequest, "invalid_account", strings.TrimPrefix(err.Error(), account.ErrInvalidAccount.Error()+": "))
	default:
		httpx.Logger(w, h.log).Error("accountapi: internal error", "err", err)
		h.fail(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func invalid(format string, args ...any) error {
	return &httpx.DecodeError{Status: http.StatusBadRequest, Code: "invalid_field", Message: fmt.Sprintf(format, args...)}
}

// load returns the account at the path's {id} if s may see it: 404 when s may neither use nor
// manage it, 403 when manage is needed and s may only use it.
func (h *Handler) load(w http.ResponseWriter, r *http.Request, s account.Subject, manage bool) (account.Account, account.Credentials, bool) {
	id := r.PathValue("id")
	if !account.ValidID(id) {
		h.fail(w, http.StatusNotFound, "not_found", "not found")
		return account.Account{}, account.Credentials{}, false
	}
	acc, creds, err := h.cfg.Store.Get(r.Context(), id)
	if err != nil {
		h.storeError(w, err)
		return account.Account{}, account.Credentials{}, false
	}
	switch {
	case s.CanManage(acc):
	case !s.CanUse(acc):
		h.fail(w, http.StatusNotFound, "not_found", "not found")
		return account.Account{}, account.Credentials{}, false
	case manage:
		h.fail(w, http.StatusForbidden, "forbidden", "only the owner or an administrator may do this")
		return account.Account{}, account.Credentials{}, false
	}
	return acc, creds, true
}

// update reads, changes and stores an account's metadata, again when another writer got there
// first. change may refuse with an error.
func (h *Handler) update(ctx context.Context, id string, change func(*account.Account) error) (account.Account, error) {
	for range 3 {
		acc, _, err := h.cfg.Store.Get(ctx, id)
		if err != nil {
			return account.Account{}, err
		}
		if err := change(&acc); err != nil {
			return account.Account{}, err
		}
		_, err = h.cfg.Store.Put(ctx, acc, nil, account.PutUpdate)
		if errors.Is(err, account.ErrRevisionConflict) {
			continue
		}
		if err != nil {
			return account.Account{}, err
		}
		acc, _, err = h.cfg.Store.Get(ctx, id)
		return acc, err
	}
	return account.Account{}, account.ErrRevisionConflict
}

// allowedModels returns the model allowlist of a provider: every model of its offered profiles.
func (h *Handler) allowedModels(provider string) []string {
	var out []string
	for _, ref := range h.cfg.Profiles {
		if h.profiles[ref].CredentialProvider != provider {
			continue
		}
		for _, m := range h.cfg.Models[ref] {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

func (h *Handler) checkModels(provider string, models []string) error {
	allowed := h.allowedModels(provider)
	for _, m := range models {
		if !slices.Contains(allowed, m) {
			return invalid("model %q is not offered for %s", m, provider)
		}
	}
	return nil
}

var apiKeyRe = regexp.MustCompile(`^[\x21-\x7e]+$`)

// maxAPIKeyBytes bounds an API key.
const maxAPIKeyBytes = 4096

// credentials builds a login for profile p from exactly one of apiKey and files.
func credentials(p profile.Profile, apiKey *string, files map[string]string) (account.Credentials, error) {
	switch {
	case apiKey != nil && files != nil:
		return account.Credentials{}, invalid("give either apiKey or files, not both")
	case apiKey != nil:
		if len(p.CredentialEnv) == 0 {
			return account.Credentials{}, invalid("this provider does not take an API key")
		}
		if len(*apiKey) > maxAPIKeyBytes || !apiKeyRe.MatchString(*apiKey) {
			return account.Credentials{}, invalid("the API key must be 1 to 4096 visible ASCII characters")
		}
		return account.Credentials{Env: map[string]string{p.CredentialEnv[0]: *apiKey}}, nil
	case len(files) > 0:
		if len(p.CredentialFiles) == 0 {
			return account.Credentials{}, invalid("this provider does not take login files")
		}
		out := account.Credentials{Files: map[string][]byte{}}
		for path, content := range files {
			if !slices.Contains(p.CredentialFiles, path) {
				return account.Credentials{}, invalid("%q is not a login file of this provider", path)
			}
			if content == "" {
				return account.Credentials{}, invalid("%q is empty", path)
			}
			out.Files[path] = []byte(content)
		}
		return out, nil
	}
	return account.Credentials{}, invalid("give apiKey or files")
}
