package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/baby-hero-404/aicli/internal/diag"
)

// RequestIDHeader is the response header with the ID of the request.
const RequestIDHeader = "X-Request-ID"

// Observe gives every request an ID and writes one record to log when it is finished. The ID is in the
// response header, in the body of an error (see NewErrorBody) and in every record made with the
// request's context. requestID may be nil; it returns an ID that the host trusts, and one that is not
// well formed is replaced. An ID that a client sends is never read here.
//
// The record names the route by its pattern, because a URL can hold a ticket or a cursor.
func Observe(next http.Handler, log *slog.Logger, requestID func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := ""
		if requestID != nil {
			id = requestID(r)
		}
		id = diag.EnsureID(id)
		w.Header().Set(RequestIDHeader, id)
		r = r.WithContext(diag.With(r.Context(), slog.String("request_id", id)))
		o := &observed{ResponseWriter: w, ctx: r.Context()}
		returned := false
		defer func() {
			if !returned { // the panic goes on to the server, which drops the connection
				o.status, o.code = http.StatusInternalServerError, "panic"
			}
			o.record(log, r, time.Since(start))
		}()
		next.ServeHTTP(o, r)
		returned = true
	})
}

// observed notes how a request was answered.
type observed struct {
	http.ResponseWriter
	ctx    context.Context
	status int
	code   string
	starts int
}

func (o *observed) WriteHeader(status int) {
	if o.status == 0 && status >= http.StatusOK { // a 1xx is not the answer yet
		o.status = status
	}
	o.ResponseWriter.WriteHeader(status)
}

func (o *observed) Write(p []byte) (int, error) {
	if o.status == 0 {
		o.status = http.StatusOK
	}
	return o.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController flush and set deadlines.
func (o *observed) Unwrap() http.ResponseWriter { return o.ResponseWriter }

func (o *observed) record(log *slog.Logger, r *http.Request, took time.Duration) {
	status, level := o.status, slog.LevelInfo
	if status == 0 {
		status = http.StatusOK // what net/http sends for a handler that wrote nothing
	}
	if status >= http.StatusInternalServerError {
		level = slog.LevelWarn
	}
	attrs := []slog.Attr{
		slog.String("method", r.Method), slog.String("route", r.Pattern), slog.Int("status", status),
		slog.Int64("duration_ms", took.Milliseconds()),
	}
	if o.code != "" {
		attrs = append(attrs, slog.String("code", o.code))
	}
	if o.starts > 0 {
		attrs = append(attrs, slog.Int("attempts", o.starts))
	}
	diag.Logger(o.ctx, log).LogAttrs(o.ctx, level, "http: request", attrs...)
}

// Logger returns base with the ID of the request that w answers.
func Logger(w http.ResponseWriter, base *slog.Logger) *slog.Logger {
	if o, ok := w.(*observed); ok {
		return diag.Logger(o.ctx, base)
	}
	return base
}

// NoteAttempts puts in the record of the request how often a CLI was started for it.
func NoteAttempts(w http.ResponseWriter, n int) {
	if o, ok := w.(*observed); ok {
		o.starts = n
	}
}

// ErrorBody is the JSON body of every error.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail is a stable code, a message that is safe to show, and the ID to ask the operator about.
type ErrorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestId,omitempty"`
}

// NewErrorBody returns the body of an error that is about to be written to w, and notes its code for
// the record of the request.
func NewErrorBody(w http.ResponseWriter, code, msg string) ErrorBody {
	if o, ok := w.(*observed); ok {
		o.code = code
	}
	return ErrorBody{ErrorDetail{Code: code, Message: msg, RequestID: w.Header().Get(RequestIDHeader)}}
}
