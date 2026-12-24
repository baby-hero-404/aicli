package wsgorilla

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/internal/diag"
)

// DefaultSessionTimeout is the longest a terminal session runs when Handler.SessionTimeout is unset.
const DefaultSessionTimeout = 30 * time.Minute

const requestIDHeader = "X-Request-ID"

// Handler serves a ticket-gated terminal session over WebSocket. It is framework-free: call
// ServeTerminal from any router, passing the tenant scope the route belongs to.
type Handler struct {
	// Tickets validates the single-use ticket carried in the "ticket" query parameter.
	Tickets ticket.Store
	// Session runs the sandboxed shell.
	Session *capture.Session
	// AllowedOrigins lists browser origins (scheme://host[:port]) allowed to connect. When
	// empty, only same-origin requests are accepted. Requests without an Origin header
	// (non-browser clients) are always allowed; they still need a valid ticket.
	AllowedOrigins []string
	// SessionTimeout caps how long one session may run (default 30 minutes), so an abandoned
	// browser tab cannot hold a container indefinitely.
	SessionTimeout time.Duration
	// Banner optionally returns text shown in the terminal before the shell starts (after Seed
	// succeeded).
	Banner func(t ticket.Ticket) string
	// Options optionally decides from the ticket what the session runs, so that the browser does not.
	// Seed adds its files to them.
	Options func(t ticket.Ticket) capture.RunOptions
	// OnComplete is called after a session ends, before the exit frame is sent. Use it to
	// persist the collected files server-side. A non-nil error means they were not persisted: the
	// client then gets an error frame instead of the exit frame.
	OnComplete func(t ticket.Ticket, res capture.Result) error
	// Seed, if set, returns files to place in the session HOME before the shell starts (paths
	// relative to HOME), decided from the ticket: a session that tests a stored login. An error
	// ends the session; its text is sent to the client, so keep it free of secrets.
	Seed func(ctx context.Context, t ticket.Ticket) (map[string]string, error)
	// DiscardFiles drops the collected files: the exit frame carries none and OnComplete gets
	// none. Set it with Seed, whose files are secrets that must not travel back to the browser.
	DiscardFiles bool
	// ServerOnly keeps captured files available to OnComplete and omits the exit payload.
	ServerOnly bool
	// Logger gets one record for a session that failed, with its stage; never the ticket or a file.
	// nil discards.
	Logger *slog.Logger
	// RequestID, if set, supplies the ID of a request, for a host that already has one. It must not
	// be copied from what the client sent. Without it, or if it is not well formed, ServeTerminal
	// makes one. The ID is in the X-Request-ID header, in an error frame and in the record.
	RequestID func(*http.Request) string
}

// ServeTerminal consumes the request's ticket for scope, upgrades to WebSocket and runs one
// session. It writes the HTTP error itself when the ticket is missing, invalid or expired.
func (h *Handler) ServeTerminal(w http.ResponseWriter, r *http.Request, scope string) {
	id := ""
	if h.RequestID != nil {
		id = h.RequestID(r)
	}
	id = diag.EnsureID(id)
	w.Header().Set(requestIDHeader, id)
	r = r.WithContext(diag.With(r.Context(), slog.String("request_id", id)))
	if h.Tickets == nil || h.Session == nil || h.Session.Runtime == nil {
		http.Error(w, "terminal handler is not configured", http.StatusInternalServerError)
		return
	}
	token := r.URL.Query().Get("ticket")
	if token == "" {
		http.Error(w, "missing ticket", http.StatusUnauthorized)
		return
	}
	t, ok, err := h.Tickets.Consume(r.Context(), token, scope)
	if err != nil {
		// The store's error may name the key it looked for.
		h.failed(r.Context(), "ticket", errors.New(strings.ReplaceAll(err.Error(), token, "[ticket]")))
		http.Error(w, "ticket store unavailable", http.StatusInternalServerError)
		return
	}
	if !ok {
		http.Error(w, "invalid, expired, or already-used ticket", http.StatusUnauthorized)
		return
	}

	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return OriginAllowed(r, h.AllowedOrigins) }}
	ws, err := up.Upgrade(w, r, http.Header{requestIDHeader: {id}}) // on failure Upgrade has already replied
	if err != nil {
		return
	}
	conn := NewConn(ws)
	defer conn.Close()

	timeout := h.SessionTimeout
	if timeout <= 0 {
		timeout = DefaultSessionTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	conn.OnDisconnect(cancel)

	// Seed first, so a banner such as "workspace prepared" is never shown for a session that
	// could not be prepared.
	var opts capture.RunOptions
	if h.Options != nil {
		opts = h.Options(t)
	}
	if h.Seed != nil {
		files, err := h.Seed(ctx, t)
		if err != nil {
			h.failed(ctx, "seed", err)
			conn.sendFailure(id, err.Error())
			return
		}
		opts.Files = files
	}
	if h.Banner != nil {
		conn.SendStdout("%s", h.Banner(t))
	}
	res, err := h.Session.RunWith(ctx, conn, opts)
	if err != nil {
		// The error may name paths of the host and the runtime's own text: it stays on the server.
		switch ctx.Err() {
		case context.Canceled:
			h.logger(ctx).InfoContext(ctx, "login: abandoned", "err", err)
		case context.DeadlineExceeded:
			h.failed(ctx, "collect", err)
			conn.sendFailure(id, "The terminal session reached its time limit. Nothing was saved.")
		default:
			h.failed(ctx, "collect", err)
			conn.sendFailure(id, "The terminal session failed. Nothing was saved.")
		}
		return
	}
	if h.DiscardFiles {
		res.Files = nil
	}
	if h.OnComplete != nil {
		if err := h.OnComplete(t, res); err != nil {
			// No exit frame: the client must not treat the session as saved. The error text stays
			// on the server (it may name paths), the client gets a fixed sentence.
			h.failed(ctx, capture.StageStore, err)
			conn.sendFailure(id, "The login could not be saved. Nothing was saved.")
			return
		}
	}
	files := res.Files
	if h.ServerOnly {
		files = nil
	} else {
		conn.SendStdout("\r\nSession ended. Packaging credential...\r\n")
	}
	if err := conn.SendExit(files); err != nil {
		h.failed(ctx, "acknowledge", err) // the client will think that nothing was saved
	}
}

// failed writes the record of a session that failed at stage. A capture.CompleteError knows better.
func (h *Handler) failed(ctx context.Context, stage string, err error) {
	attrs := []slog.Attr{}
	var ce *capture.CompleteError
	if errors.As(err, &ce) {
		stage = ce.Stage
		if ce.AccountID != "" {
			attrs = append(attrs, slog.String("account_id", ce.AccountID))
		}
	}
	attrs = append(attrs, slog.String("stage", stage), slog.Any("err", err))
	h.logger(ctx).LogAttrs(ctx, slog.LevelError, "login: failed", attrs...)
}

func (h *Handler) logger(ctx context.Context) *slog.Logger {
	if h.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return diag.Logger(ctx, h.Logger)
}

// OriginAllowed reports whether a WebSocket handshake from r's Origin may proceed.
func OriginAllowed(r *http.Request, allowed []string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if len(allowed) > 0 {
		return slices.Contains(allowed, origin)
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}
