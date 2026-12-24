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

// LoginFailed is what the login terminal prints when the login command ended without a login. It then waits
// for a line and starts the command again.
const LoginFailed = "[login failed]"

// loginScript runs the login command that follows it until it succeeds. Ctrl+C stops the command, not the
// script. The end of the input ends the session without a login.
const loginScript = `trap : INT
until "$@"; do
  printf '\n%s\nPress Enter to try again.\n' '` + LoginFailed + `'
  read -r _ || exit 1
done`

// loginProfile returns the profile of a ticket and the command that signs in to its CLI from a sandbox
// terminal; an empty command means that aicli knows none.
func loginProfile(t ticket.Ticket) (ref string, command []string) {
	var in loginIntent
	if json.Unmarshal([]byte(t.Value), &in) != nil {
		return "", nil
	}
	p, ok := profileset.Lookup(in.Profile)
	switch {
	case !ok:
		return "", nil
	case len(p.RemoteLoginCommand) > 0:
		return in.Profile, p.RemoteLoginCommand
	}
	return in.Profile, p.LoginCommand
}

// LoginSession returns what the login terminal runs for a ticket: the login command of its profile, with
// the environment of that profile. The session ends, and the login is saved, when the command succeeds.
// Without such a command it is a shell. Use it as wsgorilla.Handler.Options.
func (h *Handler) LoginSession(t ticket.Ticket) capture.RunOptions {
	ref, command := loginProfile(t)
	if len(command) > 0 {
		command = append([]string{"/bin/bash", "-c", loginScript, "login"}, command...)
	}
	return capture.RunOptions{Profile: ref, Command: command}
}

// LoginBanner returns a terminal banner for a ticket. Use it as wsgorilla.Handler.Banner.
func (h *Handler) LoginBanner(t ticket.Ticket) string {
	if _, command := loginProfile(t); len(command) > 0 {
		return fmt.Sprintf("Connected to a sandbox. Running %s: the login is saved when it succeeds.\r\n\r\n", strings.Join(command, " "))
	}
	return "Connected to a sandbox shell (HOME=/workspace).\r\nRun the CLI's login command, finish signing in, then type 'exit' to save the login.\r\n\r\n"
}
