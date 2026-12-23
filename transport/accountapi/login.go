package accountapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/cli/profileset"
)

type ticketRequest struct {
	Profile string `json:"profile"`
	// AccountID re-logs an existing account; otherwise the login creates one from the fields.
	AccountID string `json:"accountId"`
	accessFields
}

// loginIntent is what a ticket carries from POST /login/ticket to CompleteLogin. It is decided
// and checked at mint time; CompleteLogin checks the rights again, since the account may have
// changed hands while the user was logging in.
type loginIntent struct {
	Profile string          `json:"profile"`
	Replace bool            `json:"replace"`
	Account account.Account `json:"account"`
	Groups  []string        `json:"groups"`
	Admin   bool            `json:"admin"`
}

func (h *Handler) loginTicket(w http.ResponseWriter, r *http.Request, s account.Subject) {
	if !h.cfg.PTYLogin {
		h.fail(w, http.StatusNotImplemented, "not_configured", "browser login is not configured on this server")
		return
	}
	var req ticketRequest
	if !h.decode(w, r, &req) {
		return
	}
	p, ok := h.profiles[req.Profile]
	if !ok || len(p.CredentialFiles) == 0 {
		h.fail(w, http.StatusBadRequest, "invalid_field", "this profile has no browser login")
		return
	}
	intent := loginIntent{Profile: req.Profile, Groups: s.Groups, Admin: s.IsAdmin}
	if req.AccountID != "" {
		if !account.ValidID(req.AccountID) {
			h.fail(w, http.StatusNotFound, "not_found", "not found")
			return
		}
		acc, _, err := h.cfg.Store.Get(r.Context(), req.AccountID)
		switch {
		case err != nil:
			h.storeError(w, err)
			return
		case !s.CanManage(acc) && !s.CanUse(acc):
			h.fail(w, http.StatusNotFound, "not_found", "not found")
			return
		case !s.CanManage(acc):
			h.fail(w, http.StatusForbidden, "forbidden", "only the owner or an administrator may do this")
			return
		case acc.Provider != p.CredentialProvider:
			h.fail(w, http.StatusBadRequest, "invalid_field", "the profile belongs to another provider")
			return
		}
		intent.Replace, intent.Account = true, account.Account{ID: acc.ID}
	} else {
		acc, _, err := h.newAccount(s, req.Profile, req.accessFields)
		if err == nil {
			// Check the metadata now: the login is captured only after the session ends.
			_, err = account.ValidateForPut(acc, nil, account.PutUpdate, false)
		}
		if err == nil {
			if _, _, gerr := h.cfg.Store.Get(r.Context(), acc.ID); gerr == nil {
				err = account.ErrExists
			}
		}
		if err != nil {
			h.storeError(w, err)
			return
		}
		intent.Account = acc
	}
	value, err := json.Marshal(intent)
	if err != nil {
		h.storeError(w, err)
		return
	}
	tok, err := h.cfg.Tickets.Mint(r.Context(), ticket.Ticket{Subject: s.UserID, Scope: TicketScope, Value: string(value)})
	if err != nil {
		h.storeError(w, err)
		return
	}
	h.json(w, http.StatusOK, struct {
		Ticket    string `json:"ticket"`
		AccountID string `json:"accountId"`
	}{tok, intent.Account.ID})
}

// CompleteLogin stores the login a terminal session captured, for the account its ticket
// names. Set it as wsgorilla.Handler.OnComplete (with ServerOnly). Only the profile's login
// files are kept; a session that produced none stores nothing and fails. An error is a
// *capture.CompleteError.
func (h *Handler) CompleteLogin(t ticket.Ticket, res capture.Result) error {
	var in loginIntent
	fail := func(stage string, err error) error {
		return &capture.CompleteError{Stage: stage, AccountID: in.Account.ID, Err: err}
	}
	if err := json.Unmarshal([]byte(t.Value), &in); err != nil {
		return fail(capture.StageValidate, fmt.Errorf("accountapi: ticket value: %w", err))
	}
	p, ok := h.profiles[in.Profile]
	if !ok {
		return fail(capture.StageValidate, fmt.Errorf("accountapi: profile %q is no longer offered", in.Profile))
	}
	creds := account.Credentials{Files: map[string][]byte{}}
	for _, f := range p.CredentialFiles {
		content := res.Files[p.CredentialAliases[f]]
		if content == "" {
			content = res.Files[f]
		}
		if content != "" {
			creds.Files[f] = []byte(content)
		}
	}
	if len(creds.Files) == 0 {
		return fail(capture.StageValidate, errors.New("accountapi: the login session created no login files"))
	}
	s := account.Subject{UserID: t.Subject, Groups: in.Groups, IsAdmin: in.Admin}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if in.Replace {
		acc, _, err := h.cfg.Store.Get(ctx, in.Account.ID)
		if err != nil {
			return fail(capture.StageStore, fmt.Errorf("accountapi: load %s: %w", in.Account.ID, err))
		}
		if !s.CanManage(acc) || acc.Provider != p.CredentialProvider {
			return fail(capture.StageValidate, fmt.Errorf("accountapi: %s may no longer re-login %s", s.UserID, acc.ID))
		}
		if _, err := h.cfg.Store.Put(ctx, acc, &creds, account.PutReplace); err != nil {
			return fail(capture.StageStore, fmt.Errorf("accountapi: store the login of %s: %w", acc.ID, err))
		}
		h.log.Info("accountapi: login replaced from a terminal", "account_id", acc.ID, "user", s.UserID)
		return nil
	}
	acc := in.Account
	if err := h.cfg.Policy.CheckChange(s, nil, acc); err != nil {
		return fail(capture.StageValidate, fmt.Errorf("accountapi: %w", err))
	}
	if _, err := h.cfg.Store.Put(ctx, acc, &creds, account.PutCreate); err != nil {
		return fail(capture.StageStore, fmt.Errorf("accountapi: store the login of %s: %w", acc.ID, err))
	}
	h.log.Info("accountapi: account created from a terminal", "account_id", acc.ID, "user", s.UserID)
	return nil
}

// LoginBanner returns a terminal banner for a ticket: what to run to sign in. Use it as
// wsgorilla.Handler.Banner.
func (h *Handler) LoginBanner(t ticket.Ticket) string {
	var in loginIntent
	cmd := "the CLI's login command"
	if json.Unmarshal([]byte(t.Value), &in) == nil {
		if p, ok := profileset.Lookup(in.Profile); ok {
			switch {
			case len(p.RemoteLoginCommand) > 0:
				cmd = strings.Join(p.RemoteLoginCommand, " ")
			case len(p.LoginCommand) > 0:
				cmd = strings.Join(p.LoginCommand, " ")
			case p.Command != "":
				cmd = p.Command
			}
		}
	}
	return fmt.Sprintf("Connected to a sandbox login shell (HOME=/workspace).\r\nRun %s, finish signing in, then type 'exit' to save the login.\r\n\r\n", cmd)
}
