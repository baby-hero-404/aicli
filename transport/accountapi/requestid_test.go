package accountapi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/accountmock"
	"github.com/baby-hero-404/aicli/transport/accountapi"
)

func TestRequestID(t *testing.T) {
	const create = `{"profile":"claude_code","apiKey":"KEY"}`
	for _, tt := range []struct {
		name, method, path, user, body string
		hostID                         bool
		status                         int
		code, route                    string
		records                        int // of this request, the access record last
	}{
		{name: "a list", method: "GET", path: "/accounts", user: "alice", status: 200, route: "GET /accounts", records: 1},
		{name: "a change", method: "POST", path: "/accounts", user: "alice", body: create, status: 201, route: "POST /accounts", records: 2},
		{name: "not found", method: "DELETE", path: "/accounts/nope", user: "alice", status: 404, code: "not_found", route: "DELETE /accounts/{id}", records: 1},
		{name: "not signed in", method: "GET", path: "/accounts", user: "mallory", status: 401, code: "unauthenticated", route: "GET /accounts", records: 1},
		{name: "an ID from the host", method: "GET", path: "/accounts", user: "alice", hostID: true, status: 200, route: "GET /accounts", records: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			cfg := accountapi.Config{
				Store: accountmock.New(nil), Profiles: []string{"claude_code"}, AllowNoOrigin: true,
				Logger: slog.New(slog.NewJSONHandler(&buf, nil)),
				Authenticate: func(r *http.Request) (account.Subject, error) {
					if u := r.Header.Get("X-User"); u != "mallory" {
						return account.Subject{UserID: u}, nil
					}
					return account.Subject{UserID: "mallory"}, errors.New("bad session")
				},
			}
			if tt.hostID {
				cfg.RequestID = func(r *http.Request) string { return r.Header.Get("X-Request-ID") }
			}
			h, err := accountapi.NewHandler(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-User", tt.user)
			r.Header.Set("X-Request-ID", "chosen")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			id := w.Header().Get("X-Request-ID")
			if w.Code != tt.status || id == "" || (id == "chosen") != tt.hostID {
				t.Fatalf("%d, ID %q: %s", w.Code, id, w.Body)
			}
			if tt.code != "" {
				var body struct {
					Error struct{ Code, RequestID string }
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code != tt.code || body.Error.RequestID != id {
					t.Errorf("body %s, ID %s", w.Body, id)
				}
			}
			var recs []map[string]any
			for line := range strings.Lines(buf.String()) {
				var rec map[string]any
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					t.Fatal(err)
				}
				if rec["request_id"] != id {
					t.Errorf("a record without the ID: %v", rec)
				}
				recs = append(recs, rec)
			}
			if len(recs) != tt.records {
				t.Fatalf("records %v", recs)
			}
			last := recs[len(recs)-1]
			code, _ := last["code"].(string)
			if last["msg"] != "http: request" || last["route"] != tt.route || last["status"] != float64(tt.status) || code != tt.code {
				t.Errorf("record %v", last)
			}
			if s := buf.String(); strings.Contains(s, "mallory") || strings.Contains(s, "KEY") {
				t.Errorf("the log says too much: %s", s)
			}
		})
	}
}
