package accountapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

type weakModelView struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Aliases       []string `json:"aliases,omitempty"`
	RawEfforts    []string `json:"rawEfforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	ContextWindow int64    `json:"contextWindow,omitempty"`
	InputTypes    []string `json:"inputTypes,omitempty"`
}

type weakCatalogView struct {
	At     time.Time       `json:"at"`
	Source string          `json:"source"`
	Models []weakModelView `json:"models"`
}

type catalogModelView struct {
	ID            string            `json:"id"`
	Name          string            `json:"name,omitempty"`
	Aliases       []string          `json:"aliases,omitempty"`
	Efforts       map[string]string `json:"efforts,omitempty"`
	RawEfforts    []string          `json:"rawEfforts,omitempty"`
	DefaultEffort string            `json:"defaultEffort,omitempty"`
	ContextWindow int64             `json:"contextWindow,omitempty"`
	InputTypes    []string          `json:"inputTypes,omitempty"`
	Tier          string            `json:"tier,omitempty"`
	Pending       bool              `json:"pending,omitempty"`
	Restricted    bool              `json:"restricted,omitempty"`
	OnlyNamed     bool              `json:"onlyNamed,omitempty"`
	Routable      bool              `json:"routable"`
	MovedAliases  []string          `json:"movedAliases,omitempty"`
}

type catalogView struct {
	AccountID   string             `json:"accountId"`
	Provider    string             `json:"provider,omitempty"`
	CLI         string             `json:"cli,omitempty"`
	Version     string             `json:"version,omitempty"`
	Source      string             `json:"source,omitempty"`
	Simulated   bool               `json:"simulated,omitempty"`
	Available   bool               `json:"available"`
	Stale       bool               `json:"stale,omitempty"`
	AliasOnly   bool               `json:"aliasOnly,omitempty"`
	LiveAt      *time.Time         `json:"liveAt,omitempty"`
	ExpiresAt   *time.Time         `json:"expiresAt,omitempty"`
	LastAttempt *time.Time         `json:"lastAttempt,omitempty"`
	LastError   string             `json:"lastError,omitempty"`
	Weak        *weakCatalogView   `json:"weak,omitempty"`
	Models      []catalogModelView `json:"models"`
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t
	return &v
}

// toCatalogView projects discovery.Catalog for HTTP clients. Hidden models,
// login generations and raw diagnostics are never returned.
func toCatalogView(c discovery.Catalog, simulated bool) catalogView {
	v := catalogView{
		AccountID:   c.Login.AccountID,
		Provider:    c.Login.Domain,
		CLI:         c.Login.CLI,
		Version:     c.Version,
		Source:      string(c.Source),
		Simulated:   simulated,
		Available:   c.Available(),
		Stale:       c.Stale,
		AliasOnly:   c.AliasOnly,
		LiveAt:      timePtr(c.LiveAt),
		ExpiresAt:   timePtr(c.ExpiresAt),
		LastAttempt: timePtr(c.LastAttempt),
		LastError:   string(c.LastError),
		Models:      []catalogModelView{},
	}
	for _, m := range c.Models {
		if m.Hidden {
			continue
		}
		mv := catalogModelView{
			ID:           m.ID,
			Name:         m.Name,
			Aliases:      slices.Clone(m.Aliases),
			Restricted:   m.Restricted,
			OnlyNamed:    m.OnlyNamed,
			Routable:     m.Routable(),
			MovedAliases: slices.Clone(m.MovedAliases),
		}
		if len(m.Efforts) > 0 {
			mv.Efforts = make(map[string]string, len(m.Efforts))
			for k, val := range m.Efforts {
				mv.Efforts[string(k)] = val
			}
		}
		if m.Entry.Efforts.Known() {
			mv.RawEfforts = slices.Clone(m.Entry.Efforts.Value)
		}
		if m.DefaultEffort.Known() {
			mv.DefaultEffort = m.DefaultEffort.Value
		}
		if m.ContextWindow.Known() {
			mv.ContextWindow = m.ContextWindow.Value
		}
		if m.InputTypes.Known() {
			mv.InputTypes = slices.Clone(m.InputTypes.Value)
		}
		if m.Class != nil {
			mv.Tier = string(m.Class.Tier)
		} else {
			mv.Pending = !m.OnlyNamed // such a model runs without a review
		}
		v.Models = append(v.Models, mv)
	}
	if c.Weak != nil {
		w := &weakCatalogView{
			At:     c.Weak.At,
			Source: string(c.Weak.Source),
			Models: []weakModelView{},
		}
		for _, e := range c.Weak.Models {
			if e.Hidden {
				continue
			}
			wm := weakModelView{
				ID:      e.ID,
				Name:    e.Name,
				Aliases: slices.Clone(e.Aliases),
			}
			if e.Efforts.Known() {
				wm.RawEfforts = slices.Clone(e.Efforts.Value)
			}
			if e.DefaultEffort.Known() {
				wm.DefaultEffort = e.DefaultEffort.Value
			}
			if e.ContextWindow.Known() {
				wm.ContextWindow = e.ContextWindow.Value
			}
			if e.InputTypes.Known() {
				wm.InputTypes = slices.Clone(e.InputTypes.Value)
			}
			w.Models = append(w.Models, wm)
		}
		v.Weak = w
	}
	return v
}

// models lists the stored model catalog for every enabled account the subject may use.
func (h *Handler) models(w http.ResponseWriter, r *http.Request, s account.Subject) {
	if h.cfg.Discovery == nil {
		h.fail(w, http.StatusNotImplemented, "not_configured", "model discovery is not configured on this server")
		return
	}
	cats, err := h.cfg.Discovery.List(r.Context(), &s)
	if err != nil {
		h.storeError(w, err)
		return
	}
	items := make([]catalogView, 0, len(cats))
	for _, c := range cats {
		items = append(items, toCatalogView(c, h.cfg.DiscoverySimulated))
	}
	h.json(w, http.StatusOK, catalogList{Items: items, Simulated: h.cfg.DiscoverySimulated})
}

type catalogList struct {
	Items     []catalogView `json:"items"`
	Simulated bool          `json:"simulated,omitempty"`
}

// discover runs model discovery for one account the subject manages and returns its updated catalog.
func (h *Handler) discover(w http.ResponseWriter, r *http.Request, s account.Subject) {
	if h.cfg.Discovery == nil {
		h.fail(w, http.StatusNotImplemented, "not_configured", "model discovery is not configured on this server")
		return
	}
	acc, _, ok := h.load(w, r, s, true)
	if !ok {
		return
	}
	refreshErr := h.cfg.Discovery.Refresh(r.Context(), acc.ID)
	var pe *cli.ModelProbeError
	switch {
	case errors.Is(refreshErr, discovery.ErrNotStored):
		// Before the probe's own error, which can be beside it: this one needs somebody's attention.
		httpx.Logger(w, h.log).Error("accountapi: model discovery could not be stored", "account_id", acc.ID, "err", refreshErr)
		h.fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	case refreshErr == nil, errors.As(refreshErr, &pe):
	case errors.Is(refreshErr, discovery.ErrBusy):
		h.fail(w, http.StatusConflict, "busy", "the login is in use; try again later")
		return
	case errors.Is(refreshErr, discovery.ErrUnavailable):
		h.fail(w, http.StatusConflict, "login_unavailable", "the login cannot be used right now")
		return
	case errors.Is(refreshErr, discovery.ErrReplaced):
		h.fail(w, http.StatusConflict, "conflict", "the login was replaced during refresh")
		return
	case errors.Is(refreshErr, context.DeadlineExceeded):
		h.fail(w, http.StatusGatewayTimeout, "timeout", "model discovery timed out")
		return
	case errors.Is(refreshErr, context.Canceled):
		h.fail(w, http.StatusRequestTimeout, "cancelled", "request cancelled")
		return
	default:
		h.storeError(w, refreshErr)
		return
	}
	c, viewErr := h.cfg.Discovery.View(r.Context(), acc.ID)
	if viewErr != nil && r.Context().Err() != nil {
		h.fail(w, http.StatusRequestTimeout, "cancelled", "request cancelled")
		return
	}
	if c.LastError == "" && pe != nil {
		c.LastError = pe.Class
	}
	httpx.Logger(w, h.log).Info("accountapi: model discovery finished", "account_id", acc.ID, "user", s.UserID, "source", string(c.Source), "last_error", string(c.LastError))
	h.json(w, http.StatusOK, toCatalogView(c, h.cfg.DiscoverySimulated))
}
