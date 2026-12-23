// Package httpx holds what the aicli HTTP handlers share: the origin policy, strict JSON decoding,
// request IDs with one access record per request, and the error body. It is internal so that each has
// one implementation.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// OriginAllowed applies the origin policy. An Origin header, when present, must be allowed on
// every method. Without one: a POST is refused unless allowNoOrigin (browsers always send
// Origin on POST, so a missing one means a non-browser client); a GET is allowed because
// browsers omit Origin on same-origin GETs, unless Sec-Fetch-Site says cross-site.
//
// Without a configured allowlist, an Origin is allowed when its host equals the request's.
func OriginAllowed(r *http.Request, allowed []string, allowNoOrigin bool) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return allowNoOrigin
		}
		return r.Header.Get("Sec-Fetch-Site") != "cross-site"
	}
	if len(allowed) > 0 {
		return slices.Contains(allowed, origin)
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// DecodeError is why Decode refused a body: the HTTP status, a stable code and a message that
// is safe to show the client.
type DecodeError struct {
	Status  int
	Code    string
	Message string
}

func (e *DecodeError) Error() string { return e.Message }

// Decode reads a JSON body strictly: right content type, at most maxBytes, no unknown fields,
// one value and nothing after it.
func Decode(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) *DecodeError {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return &DecodeError{http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json"}
	}
	if o, ok := w.(*observed); ok {
		w = o.ResponseWriter // MaxBytesReader closes the connection only through the server's own writer
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		if _, extra := dec.Token(); extra != io.EOF {
			err = errors.New("unexpected data after the JSON value")
		}
	}
	if err == nil {
		return nil
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return &DecodeError{http.StatusRequestEntityTooLarge, "message_too_large", "request body too large"}
	case strings.HasPrefix(err.Error(), "json: unknown field"):
		return &DecodeError{http.StatusBadRequest, "unknown_field", err.Error()}
	}
	return &DecodeError{http.StatusBadRequest, "invalid_field", "malformed JSON body"}
}
