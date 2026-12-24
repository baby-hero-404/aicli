package accountapi

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
)

// Account states as the API reports them.
const (
	StateOK          = "ok"
	StateBusy        = "busy"
	StateCooldown    = "cooldown"
	StateAuthInvalid = "auth_invalid"
	StateUncertain   = "uncertain"
	StateDisabled    = "disabled"
	StateCorrupt     = "corrupt"
)

func state(a account.Account, now time.Time) string {
	switch {
	case a.Corrupt:
		return StateCorrupt
	case a.Disabled:
		return StateDisabled
	case a.AuthInvalid:
		return StateAuthInvalid
	case a.Uncertain:
		return StateUncertain
	case now.Before(a.CooldownUntil):
		return StateCooldown
	case a.MaxConcurrent > 0 && a.ActiveLeases >= a.MaxConcurrent:
		return StateBusy
	}
	return StateOK
}

// accountView is an account as a client sees it. Fields marked "manage" are set only for an
// account the subject manages.
type accountView struct {
	ID            string     `json:"id"`
	Label         string     `json:"label,omitempty"`
	Provider      string     `json:"provider,omitempty"`
	Profile       string     `json:"profile,omitempty"`
	Scope         string     `json:"scope,omitempty"`
	Groups        []string   `json:"groups,omitempty"`
	Priority      int        `json:"priority"`
	State         string     `json:"state"`
	CooldownUntil *time.Time `json:"cooldownUntil,omitempty"`
	CanManage     bool       `json:"canManage"`
	CanUse        bool       `json:"canUse"` // false for an account the caller only manages
	Mine          bool       `json:"mine"`

	Owner          string               `json:"owner,omitempty"`          // manage
	Models         []string             `json:"models,omitempty"`         // manage
	ModelCooldowns map[string]time.Time `json:"modelCooldowns,omitempty"` // manage, future ones
	GroupCooldowns map[string]time.Time `json:"groupCooldowns,omitempty"` // manage, future ones
	ActiveLeases   int                  `json:"activeLeases,omitempty"`   // manage
	CredentialKind string               `json:"credentialKind,omitempty"` // manage: "files" or "apiKey"
}

func view(a account.Account, s account.Subject, now time.Time, kind string) accountView {
	v := accountView{
		ID: a.ID, Label: a.Label, Provider: a.Provider, Profile: a.Profile, Scope: string(a.EffectiveScope()),
		Groups: slices.Clone(a.Groups), Priority: a.Priority, State: state(a, now),
		CanManage: s.CanManage(a), CanUse: s.CanUse(a), Mine: a.Owner != "" && a.Owner == s.UserID,
	}
	if a.Corrupt {
		return accountView{ID: a.ID, State: StateCorrupt, CanManage: s.IsAdmin}
	}
	if now.Before(a.CooldownUntil) {
		t := a.CooldownUntil
		v.CooldownUntil = &t
	}
	if v.CanManage {
		v.Owner, v.Models, v.ActiveLeases, v.CredentialKind = a.Owner, slices.Clone(a.Models), a.ActiveLeases, kind
		v.ModelCooldowns, v.GroupCooldowns = future(a.ModelCooldowns, now), future(a.GroupCooldowns, now)
	}
	return v
}

// future returns the cooldowns that are not over.
func future(cooldowns map[string]time.Time, now time.Time) map[string]time.Time {
	out := maps.Clone(cooldowns)
	maps.DeleteFunc(out, func(_ string, until time.Time) bool { return !now.Before(until) })
	return out
}

func credentialKind(c account.Credentials) string {
	if len(c.Files) > 0 {
		return "files"
	}
	if len(c.Env) > 0 {
		return "apiKey"
	}
	return ""
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, s account.Subject) {
	all, err := h.cfg.Store.List(r.Context(), account.Filter{IncludeDisabled: true})
	if err != nil {
		h.storeError(w, err)
		return
	}
	now := h.cfg.Now()
	items := []accountView{}
	for _, a := range all {
		switch {
		case a.Corrupt:
			if s.IsAdmin {
				items = append(items, view(a, s, now, ""))
			}
		case s.CanManage(a):
			kind := ""
			if _, creds, err := h.cfg.Store.Get(r.Context(), a.ID); err == nil {
				kind = credentialKind(creds)
			}
			items = append(items, view(a, s, now, kind))
		case s.CanUse(a):
			items = append(items, view(a, s, now, ""))
		}
	}
	h.json(w, http.StatusOK, accountList{items, subjectView{UserID: s.UserID, Groups: nonNil(s.Groups), IsAdmin: s.IsAdmin}, policyView{h.cfg.Policy.AllowUserPublish}})
}

type accountList struct {
	Items   []accountView `json:"items"`
	Subject subjectView   `json:"subject"`
	Policy  policyView    `json:"policy"`
}

type subjectView struct {
	UserID  string   `json:"userId"`
	Groups  []string `json:"groups"`
	IsAdmin bool     `json:"isAdmin"`
}

type policyView struct {
	AllowUserPublish bool `json:"allowUserPublish"`
}

type methodsView struct {
	PTY    bool `json:"pty"`
	Import bool `json:"import"`
	APIKey bool `json:"apiKey"`
}

type providerView struct {
	Provider string      `json:"provider"`
	Label    string      `json:"label"` // the CLI's display name
	Profiles []string    `json:"profiles"`
	Methods  methodsView `json:"methods"`
	// SignInHosts are the only hosts that a link from the login terminal may lead to; empty without that
	// terminal.
	SignInHosts     []string `json:"signInHosts"`
	CredentialFiles []string `json:"credentialFiles"`
	Models          []string `json:"models"`
	Efforts         []string `json:"efforts"`
}

// providers lists the offered providers and what each lets a user do.
func (h *Handler) providers(w http.ResponseWriter, _ *http.Request, _ account.Subject) {
	byProvider := map[string]*providerView{}
	var order []string
	for _, ref := range h.cfg.Profiles {
		p := h.profiles[ref]
		v := byProvider[p.CredentialProvider]
		if v == nil {
			v = &providerView{
				Provider: p.CredentialProvider, Label: cmp.Or(p.DisplayName, strings.TrimPrefix(p.CredentialProvider, "cli:")),
				SignInHosts: []string{}, CredentialFiles: []string{}, Efforts: []string{},
			}
			byProvider[p.CredentialProvider] = v
			order = append(order, p.CredentialProvider)
		}
		v.Profiles = append(v.Profiles, ref)
		if len(p.CredentialFiles) > 0 {
			v.Methods.Import = true
			if h.cfg.PTYLogin && !v.Methods.PTY {
				v.Methods.PTY = true
				v.SignInHosts = nonNil(p.SignInHosts)
			}
		}
		v.Methods.APIKey = v.Methods.APIKey || len(p.CredentialEnv) > 0
		for _, f := range p.CredentialFiles {
			if !slices.Contains(v.CredentialFiles, f) {
				v.CredentialFiles = append(v.CredentialFiles, f)
			}
		}
		if caps, ok := h.cfg.CLIs.Capabilities(ref); ok {
			for _, e := range caps.Efforts {
				if !slices.Contains(v.Efforts, e) {
					v.Efforts = append(v.Efforts, e)
				}
			}
		}
	}
	out := make([]providerView, 0, len(order))
	for _, prov := range order {
		v := byProvider[prov]
		v.Models = nonNil(h.allowedModels(prov))
		sort.Strings(v.CredentialFiles)
		out = append(out, *v)
	}
	h.json(w, http.StatusOK, providerList{out})
}

type providerList struct {
	Items []providerView `json:"items"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
