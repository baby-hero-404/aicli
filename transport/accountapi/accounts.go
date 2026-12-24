package accountapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

// accessFields are the descriptive and access settings of a new account.
type accessFields struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Scope    string   `json:"scope"`
	Groups   []string `json:"groups"`
	Priority int      `json:"priority"`
	Models   []string `json:"models"`
}

type createRequest struct {
	Profile string `json:"profile"`
	accessFields
	APIKey *string           `json:"apiKey"`
	Files  map[string]string `json:"files"`
}

// newAccount builds and checks a new account for s: owned by s, private unless asked
// otherwise, allowed by the policy, valid, and with an ID (generated when empty).
func (h *Handler) newAccount(s account.Subject, ref string, f accessFields) (account.Account, profile.Profile, error) {
	p, ok := h.profiles[ref]
	if !ok {
		return account.Account{}, p, invalid("profile %q is not offered", ref)
	}
	if err := h.checkModels(p.CredentialProvider, f.Models); err != nil {
		return account.Account{}, p, err
	}
	scope := account.Scope(f.Scope)
	if scope == "" {
		scope = account.ScopePrivate
	}
	id := f.ID
	if id == "" {
		id = newID(p.CredentialProvider)
	}
	acc := account.Account{
		ID: id, Provider: p.CredentialProvider, Profile: ref, Owner: s.UserID, Scope: scope,
		Groups: f.Groups, Label: f.Label, Priority: f.Priority, Models: f.Models,
	}
	if err := h.cfg.Policy.CheckChange(s, nil, acc); err != nil {
		return account.Account{}, p, err
	}
	return acc, p, nil
}

// newID returns "<vendor>-<8 hex>".
func newID(provider string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	vendor := strings.TrimPrefix(provider, "cli:")
	if !account.ValidID(vendor) || len(vendor) > 40 {
		vendor = "account"
	}
	return vendor + "-" + hex.EncodeToString(b[:])
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, s account.Subject) {
	var req createRequest
	if !h.decode(w, r, &req) {
		return
	}
	acc, p, err := h.newAccount(s, req.Profile, req.accessFields)
	if err != nil {
		h.storeError(w, err)
		return
	}
	creds, err := credentials(p, req.APIKey, req.Files)
	if err != nil {
		h.storeError(w, err)
		return
	}
	if _, err := h.cfg.Store.Put(r.Context(), acc, &creds, account.PutCreate); err != nil {
		h.storeError(w, err)
		return
	}
	httpx.Logger(w, h.log).Info("accountapi: account created", "account_id", acc.ID, "user", s.UserID, "scope", string(acc.Scope))
	h.respondAccount(w, r.Context(), http.StatusCreated, s, acc.ID)
}

func (h *Handler) respondAccount(w http.ResponseWriter, ctx context.Context, status int, s account.Subject, id string) {
	acc, creds, err := h.cfg.Store.Get(ctx, id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	h.json(w, status, view(acc, s, h.cfg.Now(), credentialKind(creds)))
}

type patchRequest struct {
	Label    *string   `json:"label"`
	Priority *int      `json:"priority"`
	Models   *[]string `json:"models"`
	Disabled *bool     `json:"disabled"`
	Scope    *string   `json:"scope"`
	Groups   *[]string `json:"groups"`
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request, s account.Subject) {
	cur, _, ok := h.load(w, r, s, true)
	if !ok {
		return
	}
	var req patchRequest
	if !h.decode(w, r, &req) {
		return
	}
	if req.Models != nil {
		if err := h.checkModels(cur.Provider, *req.Models); err != nil {
			h.storeError(w, err)
			return
		}
	}
	acc, err := h.update(r.Context(), cur.ID, func(a *account.Account) error {
		before := *a
		if req.Label != nil {
			a.Label = *req.Label
		}
		if req.Priority != nil {
			a.Priority = *req.Priority
		}
		if req.Models != nil {
			a.Models = slices.Clone(*req.Models)
		}
		if req.Disabled != nil {
			a.Disabled = *req.Disabled
		}
		if req.Scope != nil {
			a.Scope = account.Scope(*req.Scope)
		}
		if req.Groups != nil {
			a.Groups = slices.Clone(*req.Groups)
		} else if req.Scope != nil && a.Scope != account.ScopeGroup {
			a.Groups = nil // leaving a group scope drops its groups
		}
		if req.Scope != nil || req.Groups != nil {
			return h.cfg.Policy.CheckChange(s, &before, *a)
		}
		if !s.CanManage(before) {
			return account.ErrForbidden
		}
		return nil
	})
	if err != nil {
		h.storeError(w, err)
		return
	}
	httpx.Logger(w, h.log).Info("accountapi: account changed", "account_id", acc.ID, "user", s.UserID)
	h.respondAccount(w, r.Context(), http.StatusOK, s, acc.ID)
}

type credentialsRequest struct {
	APIKey *string           `json:"apiKey"`
	Files  map[string]string `json:"files"`
}

// replaceCredentials is a re-login by import or key: it replaces the login and clears a
// quarantine.
func (h *Handler) replaceCredentials(w http.ResponseWriter, r *http.Request, s account.Subject) {
	acc, _, ok := h.load(w, r, s, true)
	if !ok {
		return
	}
	var req credentialsRequest
	if !h.decode(w, r, &req) {
		return
	}
	p, ok := profileset.Lookup(acc.Profile)
	if !ok || p.CredentialProvider != acc.Provider {
		h.fail(w, http.StatusConflict, "unknown_profile", "the account's profile is unknown")
		return
	}
	creds, err := credentials(p, req.APIKey, req.Files)
	if err != nil {
		h.storeError(w, err)
		return
	}
	if _, err := h.cfg.Store.Put(r.Context(), acc, &creds, account.PutReplace); err != nil {
		h.storeError(w, err)
		return
	}
	httpx.Logger(w, h.log).Info("accountapi: login replaced", "account_id", acc.ID, "user", s.UserID)
	h.respondAccount(w, r.Context(), http.StatusOK, s, acc.ID)
}

type reorderRequest struct {
	IDs []string `json:"ids"`
}

// MaxReorder bounds one reorder request.
const MaxReorder = 200

// reorder gives the listed accounts priorities 10, 20, 30... in order. Every account must be
// manageable and of one provider, else nothing changes. The store has no transaction across
// accounts: the priorities are written one by one, and a failure part-way answers 409; sending
// the same list again completes it.
func (h *Handler) reorder(w http.ResponseWriter, r *http.Request, s account.Subject) {
	var req reorderRequest
	if !h.decode(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > MaxReorder {
		h.fail(w, http.StatusBadRequest, "invalid_field", fmt.Sprintf("ids must list 1 to %d accounts", MaxReorder))
		return
	}
	provider := ""
	for i, id := range req.IDs {
		if slices.Contains(req.IDs[:i], id) {
			h.fail(w, http.StatusBadRequest, "invalid_field", "ids must not repeat")
			return
		}
		acc, _, err := h.cfg.Store.Get(r.Context(), id)
		if err != nil || !(s.CanManage(acc) || s.CanUse(acc)) {
			h.fail(w, http.StatusNotFound, "not_found", "not found")
			return
		}
		if !s.CanManage(acc) {
			h.fail(w, http.StatusForbidden, "forbidden", "only the owner or an administrator may do this")
			return
		}
		if provider != "" && acc.Provider != provider {
			h.fail(w, http.StatusBadRequest, "invalid_field", "all accounts must belong to one provider")
			return
		}
		provider = acc.Provider
	}
	out := make([]accountView, 0, len(req.IDs))
	now := h.cfg.Now()
	for i, id := range req.IDs {
		acc, err := h.update(r.Context(), id, func(a *account.Account) error {
			if !s.CanManage(*a) {
				return account.ErrForbidden
			}
			a.Priority = (i + 1) * 10
			return nil
		})
		if err != nil {
			if i > 0 {
				h.fail(w, http.StatusConflict, "partial", fmt.Sprintf("reordered %d of %d accounts; send the list again", i, len(req.IDs)))
				return
			}
			h.storeError(w, err)
			return
		}
		out = append(out, view(acc, s, now, ""))
	}
	httpx.Logger(w, h.log).Info("accountapi: accounts reordered", "provider", provider, "user", s.UserID, "count", len(out))
	h.json(w, http.StatusOK, struct {
		Items []accountView `json:"items"`
	}{out})
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request, s account.Subject) {
	force := r.URL.Query().Get("force") == "1"
	id := r.PathValue("id")
	if s.IsAdmin && account.ValidID(id) {
		// An administrator may remove a record that no longer parses.
		if _, _, err := h.cfg.Store.Get(r.Context(), id); err != nil && !errors.Is(err, account.ErrNotFound) {
			if err := h.cfg.Store.Remove(r.Context(), id, true); err != nil {
				h.storeError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	acc, _, ok := h.load(w, r, s, true)
	if !ok {
		return
	}
	if err := h.cfg.Store.Remove(r.Context(), acc.ID, force); err != nil {
		h.storeError(w, err)
		return
	}
	httpx.Logger(w, h.log).Info("accountapi: account removed", "account_id", acc.ID, "user", s.UserID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) clearCooldown(w http.ResponseWriter, r *http.Request, s account.Subject) {
	acc, _, ok := h.load(w, r, s, true)
	if !ok {
		return
	}
	if _, err := h.update(r.Context(), acc.ID, func(a *account.Account) error {
		a.CooldownUntil, a.ModelCooldowns, a.GroupCooldowns = time.Time{}, nil, nil
		return nil
	}); err != nil {
		h.storeError(w, err)
		return
	}
	h.respondAccount(w, r.Context(), http.StatusOK, s, acc.ID)
}

// check runs the account's auth check. The answer is the status word only: the details may
// name paths or runtime internals and go to the log.
func (h *Handler) check(w http.ResponseWriter, r *http.Request, s account.Subject) {
	acc, _, ok := h.load(w, r, s, true)
	if !ok {
		return
	}
	if h.cfg.Checker == nil {
		h.fail(w, http.StatusNotImplemented, "not_configured", "checks are not configured on this server")
		return
	}
	base, cleanup, err := h.cfg.CheckBase(r.Context())
	if err != nil {
		h.storeError(w, err)
		return
	}
	defer cleanup()
	status, err := account.Check(r.Context(), h.cfg.Store, h.cfg.Checker, account.CheckRequest{AccountID: acc.ID, Base: base, Logger: h.log})
	if status == "" {
		if errors.Is(err, run.ErrInvalidRequest) {
			h.fail(w, http.StatusConflict, "not_checkable", "this account's profile has no auth check")
			return
		}
		h.storeError(w, err)
		return
	}
	if err != nil {
		httpx.Logger(w, h.log).Info("accountapi: check", "account_id", acc.ID, "status", string(status), "detail", err)
	}
	h.json(w, http.StatusOK, struct {
		Status string `json:"status"`
	}{string(status)})
}
