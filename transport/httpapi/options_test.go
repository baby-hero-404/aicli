package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/conversation/memstore"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
	"github.com/baby-hero-404/aicli/transport/httpapi"
)

// S6.1, S6.2: profiles with their choices; model and effort only from the allowlist.
func TestProfilesAndOptions(t *testing.T) {
	e := &env{t: t, authz: &countingAuthorizer{}, workspace: t.TempDir(), rt: &sandboxmock.Runtime{}}
	svc, err := conversation.NewService(conversation.Config{
		Runner: &run.Runner{Runtime: e.rt}, Store: memstore.New(), Authorizer: e.authz,
		Resolver: resolver{e.workspace}, Profiles: []string{"antigravity"},
		Models: map[string][]string{"antigravity": {"m1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := httpapi.NewHandler(httpapi.Config{
		Service: svc, AllowNoOrigin: true,
		Authenticate: func(r *http.Request) (conversation.Principal, error) {
			if u := r.Header.Get("X-User"); u != "" {
				return conversation.Principal(u), nil
			}
			return "", errors.New("no user")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(h)
	t.Cleanup(func() {
		e.srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	})

	if r := e.do(req{method: "GET", path: "/profiles"}); r.status != http.StatusUnauthorized {
		t.Errorf("anonymous /profiles = %d", r.status)
	}
	var page struct {
		Items []struct {
			Profile string
			Models  []string
			Efforts []string
		}
	}
	e.do(req{method: "GET", path: "/profiles", user: "u"}).json(t, &page)
	if len(page.Items) != 1 || page.Items[0].Profile != "antigravity" || len(page.Items[0].Models) != 1 || len(page.Items[0].Efforts) == 0 {
		t.Errorf("profiles = %+v", page)
	}

	tests := []struct {
		name, body string
		status     int
		code       string
	}{
		{"allowed", `{"profile":"antigravity","model":"m1","effort":"high"}`, http.StatusCreated, ""},
		{"model outside the list", `{"profile":"antigravity","model":"m9"}`, http.StatusBadRequest, "option_not_allowed"},
		{"effort outside the list", `{"profile":"antigravity","effort":"ultra"}`, http.StatusBadRequest, "option_not_allowed"},
		{"raw flags are not a field", `{"profile":"antigravity","extraArgs":["--x"]}`, http.StatusBadRequest, "unknown_field"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := e.do(req{method: "POST", path: "/conversations", user: "u", body: tc.body})
			if r.status != tc.status || (tc.code != "" && r.errCode(t) != tc.code) {
				t.Fatalf("status %d body %s", r.status, r.body)
			}
			if tc.code == "" {
				var c struct{ Model, Effort string }
				r.json(t, &c)
				if c.Model != "m1" || c.Effort != "high" {
					t.Errorf("conversation = %+v", c)
				}
			}
		})
	}
	id := e.create("u")
	r := e.do(req{method: "POST", path: "/conversations/" + id + "/messages", user: "u", body: `{"message":"x","clientMessageId":"c1","model":"m9"}`})
	if r.status != http.StatusBadRequest || r.errCode(t) != "option_not_allowed" {
		t.Errorf("send with a foreign model = %d %s", r.status, r.body)
	}
}
