package wsgorilla

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/gorilla/websocket"
)

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// failingRuntime ends the shell with an error, or when its context does.
type failingRuntime struct {
	sandbox.StubRuntime
	err error
}

func (f *failingRuntime) RunInteractive(ctx context.Context, _ sandbox.CommandRequest, stdin io.Reader, _, _ io.Writer) error {
	if f.err != nil {
		return f.err
	}
	go func() { _, _ = io.Copy(io.Discard, stdin) }()
	<-ctx.Done()
	return ctx.Err()
}

type failure struct {
	log    *logBuffer
	done   chan struct{} // closed when ServeTerminal returned
	ticket string
	header http.Header
	frames []map[string]any
}

// serve runs one session and reads its frames until the server closes. client, if set, acts right
// after the handshake.
func serve(t *testing.T, change func(*Handler), client func(*websocket.Conn), connected func(net.Conn)) *failure {
	t.Helper()
	f := &failure{log: &logBuffer{}, done: make(chan struct{})}
	store := ticket.NewMemory(time.Minute)
	h := &Handler{
		Tickets: store, Session: &capture.Session{Runtime: &sandbox.StubRuntime{}}, ServerOnly: true,
		Logger: slog.New(slog.NewJSONHandler(f.log, nil)),
	}
	change(h)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(f.done)
		h.ServeTerminal(w, r, "org-1")
	}))
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		if connected != nil {
			connected(c)
		}
		return ctx
	}
	srv.Start()
	t.Cleanup(srv.Close)
	f.ticket, _ = store.Mint(context.Background(), ticket.Ticket{Subject: "u1", Scope: "org-1", Value: "TICKET-VALUE"})
	conn, resp, err := dial(t, srv, f.ticket, nil)
	if resp != nil {
		f.header = resp.Header
	}
	if err != nil {
		<-f.done
		return f
	}
	defer conn.Close()
	if client != nil {
		client(conn)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			break
		}
		f.frames = append(f.frames, frame)
	}
	select {
	case <-f.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not end")
	}
	return f
}

// An operator learns where a login failed and why; the client gets a sentence and an ID to quote.
func TestAFailedLoginIsTold(t *testing.T) {
	const cause = "write /secret/path: disk full"
	const notSaved = "The login could not be saved. Nothing was saved."
	complete := func(err error) func(*Handler) {
		return func(h *Handler) { h.OnComplete = func(ticket.Ticket, capture.Result) error { return err } }
	}
	for name, tt := range map[string]struct {
		change  func(*Handler)
		stage   string
		account string
		message string
	}{
		"the shell fails": {
			change: func(h *Handler) { h.Session.Runtime = &failingRuntime{err: errors.New(cause)} },
			stage:  "collect", message: "The terminal session failed. Nothing was saved.",
		},
		"the session takes too long": {
			change: func(h *Handler) {
				h.Session.Runtime, h.SessionTimeout = &failingRuntime{}, 50*time.Millisecond
			},
			stage: "collect", message: "The terminal session reached its time limit. Nothing was saved.",
		},
		"no login in it": {
			change: complete(&capture.CompleteError{Stage: capture.StageValidate, AccountID: "acc-1", Err: errors.New(cause)}),
			stage:  "validate", account: "acc-1", message: notSaved,
		},
		"the store fails": {
			change: complete(&capture.CompleteError{Stage: capture.StageStore, AccountID: "acc-1", Err: errors.New(cause)}),
			stage:  "store", account: "acc-1", message: notSaved,
		},
		"a host's own error": {change: complete(errors.New(cause)), stage: "store", message: notSaved},
		"the seed fails": {
			change: func(h *Handler) {
				h.Seed = func(context.Context, ticket.Ticket) (map[string]string, error) {
					return nil, errors.New("credential not found")
				}
			},
			stage: "seed", message: "credential not found",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := serve(t, tt.change, nil, nil)
			id := f.header.Get("X-Request-ID")
			if len(id) != 32 {
				t.Fatalf("ID %q", id)
			}
			if len(f.frames) != 1 || f.frames[0]["type"] != "error" || f.frames[0]["message"] != tt.message || f.frames[0]["requestId"] != id {
				t.Errorf("frames %v, ID %s", f.frames, id)
			}
			rec := f.only(t)
			account, _ := rec["account_id"].(string)
			if rec["msg"] != "login: failed" || rec["level"] != "ERROR" || rec["stage"] != tt.stage || account != tt.account || rec["request_id"] != id || rec["err"] == nil {
				t.Errorf("record %v", rec)
			}
		})
	}
}

// only returns the one record of the session.
func (f *failure) only(t *testing.T) map[string]any {
	t.Helper()
	s := f.log.String()
	if strings.Contains(s, f.ticket) || strings.Contains(s, "TICKET-VALUE") {
		t.Errorf("the ticket is in the log: %s", s)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(s), &rec); err != nil {
		t.Fatalf("want one record, got %q", s)
	}
	return rec
}

// The login is saved but the client is gone: the client will think that it was not.
func TestALoginThatCannotBeAcknowledgedIsTold(t *testing.T) {
	conns := make(chan net.Conn, 1)
	f := serve(t, func(h *Handler) {
		h.OnComplete = func(ticket.Ticket, capture.Result) error { return (<-conns).Close() }
	}, nil, func(c net.Conn) { conns <- c })
	if rec := f.only(t); rec["stage"] != "acknowledge" || rec["msg"] != "login: failed" {
		t.Errorf("record %v", rec)
	}
}

// Closing the tab is the user's choice, not a failure.
func TestAnAbandonedLoginIsNotAFailure(t *testing.T) {
	f := serve(t, func(h *Handler) { h.Session.Runtime = &failingRuntime{} }, func(c *websocket.Conn) { _ = c.Close() }, nil)
	if rec := f.only(t); rec["msg"] != "login: abandoned" || rec["level"] != "INFO" {
		t.Errorf("record %v", rec)
	}
}

func TestASavedLoginIsNotRecorded(t *testing.T) {
	f := serve(t, func(*Handler) {}, nil, nil)
	if s := f.log.String(); s != "" || len(f.frames) != 1 || f.frames[0]["type"] != "exit" {
		t.Errorf("log %q, frames %v", s, f.frames)
	}
}

// brokenTickets names the ticket in its error, as a key-value store may.
type brokenTickets struct{ ticket.Store }

func (brokenTickets) Consume(_ context.Context, token, _ string) (ticket.Ticket, bool, error) {
	return ticket.Ticket{}, false, errors.New("GET ticket:" + token + ": connection refused")
}

func TestABrokenTicketStoreIsTold(t *testing.T) {
	f := serve(t, func(h *Handler) { h.Tickets = brokenTickets{} }, nil, nil)
	rec := f.only(t)
	if s, _ := rec["err"].(string); rec["stage"] != "ticket" || !strings.Contains(s, "connection refused") || f.header.Get("X-Request-ID") != rec["request_id"] {
		t.Errorf("record %v, header %v", rec, f.header)
	}
}

func TestTheRequestIDIsTheServers(t *testing.T) {
	for name, tt := range map[string]struct {
		host func(*http.Request) string
		want string
	}{
		"its own":        {},
		"the host's":     {host: func(*http.Request) string { return "trace-7" }, want: "trace-7"},
		"a malformed ID": {host: func(*http.Request) string { return "a b\n" }},
	} {
		t.Run(name, func(t *testing.T) {
			h := &Handler{Tickets: ticket.NewMemory(0), Session: &capture.Session{Runtime: &sandbox.StubRuntime{}}, RequestID: tt.host}
			r := httptest.NewRequest(http.MethodGet, "/terminal", nil)
			r.Header.Set("X-Request-ID", "client")
			w := httptest.NewRecorder()
			h.ServeTerminal(w, r, "s")
			got := w.Header().Get("X-Request-ID")
			if w.Code != http.StatusUnauthorized || got == "client" || (tt.want != "" && got != tt.want) || (tt.want == "" && len(got) != 32) {
				t.Errorf("%d, ID %q", w.Code, got)
			}
		})
	}
}
