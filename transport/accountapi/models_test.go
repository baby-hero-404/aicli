package accountapi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	modelmem "github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/transport/accountapi"
)

type stubDiscoveryRunner struct {
	version  string
	evidence cli.ModelEvidence
	listing  model.Listing
	err      error
	updated  map[string]string // login files that the CLI rewrote
}

func (r *stubDiscoveryRunner) CLIVersion(context.Context, run.CLITarget) (string, error) {
	if r.version == "" {
		return "1.0.0", nil
	}
	return r.version, nil
}

func (r *stubDiscoveryRunner) ModelEvidence(string, string) (cli.ModelEvidence, error) {
	return r.evidence, nil
}

func (r *stubDiscoveryRunner) ListModels(context.Context, run.ModelsRequest) (*run.ModelsResult, error) {
	if r.err != nil {
		return nil, r.err
	}
	return &run.ModelsResult{Version: r.version, Listing: r.listing.Clone(), UpdatedCredentialFiles: r.updated}, nil
}

func newDiscoveryEnv(t *testing.T, runner discovery.Runner, allowUnverified, simulated bool, rules model.Rules) (*env, *discovery.Service) {
	t.Helper()
	var svc *discovery.Service
	e := newEnv(t, func(c *accountapi.Config) {
		var err error
		svc, err = discovery.New(discovery.Config{
			Accounts:        c.Store,
			Cache:           modelmem.New(),
			Runner:          runner,
			AllowUnverified: allowUnverified,
			Rules:           rules,
		})
		if err != nil {
			t.Fatal(err)
		}
		c.Discovery = svc
		c.DiscoverySimulated = simulated
	})
	return e, svc
}

func TestModelsNotConfigured(t *testing.T) {
	e := newEnv(t)
	id := e.mustCreate(alice, `{"id":"a1","profile":"claude_code","apiKey":"`+secret+`"}`)
	if r := e.do(alice, "GET", "/models", ""); r.status != http.StatusNotImplemented {
		t.Errorf("GET /models = %d %s, want 501", r.status, r.body)
	}
	if r := e.do(alice, "POST", "/accounts/"+id+"/discovery", ""); r.status != http.StatusNotImplemented {
		t.Errorf("POST discovery = %d %s, want 501", r.status, r.body)
	}
}

func TestModelsPermissionsAndHiddenFiltered(t *testing.T) {
	rules, err := model.NewRules(model.Rule{
		CLI: "claude", ID: "live-model",
		Class: model.Class{Canonical: "live-model", Tier: model.High},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := &stubDiscoveryRunner{
		version:  "2.0.0",
		evidence: cli.ModelEvidence{Safe: true, Efforts: map[string]model.Effort{"high": model.EffortHigh}},
		listing: model.Listing{
			Source: model.SourceLive,
			Models: []model.Entry{
				{
					ID:      "live-model",
					Name:    "<b>Visible</b>",
					Efforts: model.Observe([]string{"high"}),
				},
				{ID: "pending-model", Name: "Pending"},
				{ID: "secret-hidden-model", Name: "Should Never Appear", Hidden: true},
			},
		},
	}
	e, _ := newDiscoveryEnv(t, runner, false, false, rules)
	mine := e.mustCreate(alice, `{"id":"alice-acc","profile":"claude_code","apiKey":"`+secret+`"}`)
	team := e.mustCreate(root, `{"id":"team-acc","profile":"claude_code","scope":"group","groups":["backend"],"apiKey":"`+secret+`"}`)
	pool := e.mustCreate(root, `{"id":"pool-acc","profile":"claude_code","scope":"global","apiKey":"`+secret+`"}`)

	// Refresh alice's account.
	r := e.do(alice, "POST", "/accounts/"+mine+"/discovery", "")
	if r.status != http.StatusOK {
		t.Fatalf("refresh alice = %d %s", r.status, r.body)
	}
	if strings.Contains(r.body, "secret-hidden-model") {
		t.Fatalf("refresh leaked hidden model: %s", r.body)
	}
	var refreshed struct {
		AccountID string `json:"accountId"`
		Available bool   `json:"available"`
		Source    string `json:"source"`
		Models    []struct {
			ID       string            `json:"id"`
			Name     string            `json:"name"`
			Tier     string            `json:"tier"`
			Pending  bool              `json:"pending"`
			Routable bool              `json:"routable"`
			Efforts  map[string]string `json:"efforts"`
		} `json:"models"`
	}
	r.decode(t, &refreshed)
	if !refreshed.Available || refreshed.Source != "live" || len(refreshed.Models) != 2 {
		t.Fatalf("refreshed = %+v", refreshed)
	}
	if refreshed.Models[0].Name != "<b>Visible</b>" || refreshed.Models[0].Tier != "high" || !refreshed.Models[0].Routable || refreshed.Models[0].Efforts["high"] != "high" {
		t.Errorf("model[0] = %+v", refreshed.Models[0])
	}
	if !refreshed.Models[1].Pending || refreshed.Models[1].Routable {
		t.Errorf("model[1] = %+v", refreshed.Models[1])
	}

	// Visibility matrix for GET /models.
	cases := []struct {
		who  who
		want []string
	}{
		{alice, []string{mine, team, pool}},
		{bob, []string{team, pool}},
		{carol, []string{pool}},
		{root, []string{pool}}, // admin cannot use alice's private account or backend's group account
	}
	for _, tc := range cases {
		t.Run("list-"+tc.who.user, func(t *testing.T) {
			var res struct {
				Items []struct {
					AccountID string `json:"accountId"`
				} `json:"items"`
			}
			reply := e.do(tc.who, "GET", "/models", "")
			if reply.status != http.StatusOK {
				t.Fatalf("status = %d %s", reply.status, reply.body)
			}
			if strings.Contains(reply.body, "secret-hidden-model") {
				t.Fatalf("hidden model leaked: %s", reply.body)
			}
			reply.decode(t, &res)
			got := map[string]bool{}
			for _, it := range res.Items {
				got[it.AccountID] = true
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for _, id := range tc.want {
				if !got[id] {
					t.Errorf("missing %s in %v", id, got)
				}
			}
		})
	}

	// Authorization matrix for POST /accounts/{id}/discovery.
	authCases := []struct {
		name string
		who  who
		id   string
		code int
	}{
		{"anonymous", who{}, mine, http.StatusUnauthorized},
		{"bob cannot refresh alice private", bob, mine, http.StatusNotFound},
		{"bob cannot refresh shared team", bob, team, http.StatusForbidden},
		{"carol cannot refresh team", carol, team, http.StatusNotFound},
		{"alice refreshes own", alice, mine, http.StatusOK},
		{"admin refreshes alice private", root, mine, http.StatusOK},
	}
	for _, tc := range authCases {
		t.Run(tc.name, func(t *testing.T) {
			if r := e.do(tc.who, "POST", "/accounts/"+tc.id+"/discovery", ""); r.status != tc.code {
				t.Errorf("status = %d, want %d: %s", r.status, tc.code, r.body)
			}
		})
	}
}

func TestModelsUnverifiedAndSimulatedWeak(t *testing.T) {
	t.Run("unverified CLI", func(t *testing.T) {
		e, _ := newDiscoveryEnv(t, &stubDiscoveryRunner{
			version:  "9.9.9",
			evidence: cli.ModelEvidence{Safe: false},
		}, false, false, model.Rules{})
		id := e.mustCreate(alice, `{"id":"u1","profile":"openai_codex","apiKey":"`+secret+`"}`)
		r := e.do(alice, "POST", "/accounts/"+id+"/discovery", "")
		if r.status != http.StatusOK {
			t.Fatalf("status = %d %s", r.status, r.body)
		}
		var v struct {
			Available bool   `json:"available"`
			LastError string `json:"lastError"`
		}
		r.decode(t, &v)
		if v.Available || v.LastError != "unverified" {
			t.Fatalf("got %+v, want unavailable/unverified", v)
		}
	})

	t.Run("simulated weak omits hidden", func(t *testing.T) {
		e, _ := newDiscoveryEnv(t, &stubDiscoveryRunner{
			version:  "0.0.0-demo",
			evidence: cli.ModelEvidence{Safe: false},
			listing: model.Listing{
				Source: model.SourceUnknown,
				Models: []model.Entry{
					{ID: "demo-1", Name: "Demo 1"},
					{ID: "demo-hidden", Name: "Hidden", Hidden: true},
				},
			},
		}, true, true, model.Rules{})
		id := e.mustCreate(alice, `{"id":"s1","profile":"claude_code","apiKey":"`+secret+`"}`)
		r := e.do(alice, "POST", "/accounts/"+id+"/discovery", "")
		if r.status != http.StatusOK {
			t.Fatalf("status = %d %s", r.status, r.body)
		}
		if strings.Contains(r.body, "demo-hidden") {
			t.Fatalf("weak hidden model leaked: %s", r.body)
		}
		var v struct {
			Available bool `json:"available"`
			Simulated bool `json:"simulated"`
			Weak      *struct {
				Source string `json:"source"`
				Models []struct {
					ID string `json:"id"`
				} `json:"models"`
			} `json:"weak"`
		}
		r.decode(t, &v)
		if v.Available || !v.Simulated || v.Weak == nil || v.Weak.Source != "unknown" || len(v.Weak.Models) != 1 || v.Weak.Models[0].ID != "demo-1" {
			t.Fatalf("got %+v", v)
		}
	})
}

func TestModelsRefreshConflictStates(t *testing.T) {
	e, _ := newDiscoveryEnv(t, &stubDiscoveryRunner{
		version:  "1.0.0",
		evidence: cli.ModelEvidence{Safe: true},
		listing:  model.Listing{Source: model.SourceLive, Models: []model.Entry{{ID: "m1"}}},
	}, false, false, model.Rules{})
	id := e.mustCreate(alice, `{"id":"c1","profile":"claude_code","files":{".claude/.credentials.json":"`+secret+`"}}`)

	// Lease held -> 409 busy.
	lease, err := e.store.Acquire(context.Background(), account.AcquireRequest{Provider: "cli:claude", AccountID: id})
	if err != nil {
		t.Fatal(err)
	}
	if r := e.do(alice, "POST", "/accounts/"+id+"/discovery", ""); r.status != http.StatusConflict || r.code(t) != "busy" {
		t.Errorf("busy = %d %s", r.status, r.body)
	}
	_ = e.store.Release(context.Background(), id, lease.ID, lease.Account.Revision, "", account.Outcome{Success: true})

	// Disabled -> 409 login_unavailable.
	if r := e.do(alice, "PATCH", "/accounts/"+id, `{"disabled":true}`); r.status != http.StatusOK {
		t.Fatalf("disable = %d %s", r.status, r.body)
	}
	if r := e.do(alice, "POST", "/accounts/"+id+"/discovery", ""); r.status != http.StatusConflict || r.code(t) != "login_unavailable" {
		t.Errorf("disabled = %d %s", r.status, r.body)
	}
}

type fullDisk struct{ account.Store }

func (fullDisk) SaveCredentials(context.Context, string, string, uint64, account.Credentials) (uint64, error) {
	return 0, errors.New("disk full")
}

type fullCache struct{ discovery.ModelCacheStore }

func (fullCache) Put(context.Context, discovery.Record) (string, error) {
	return "", errors.New("disk full")
}

// A failure to store something is not an answer about models, even when an older list can be shown.
func TestRefreshThatCannotBeStored(t *testing.T) {
	for name, broken := range map[string]func(*discovery.Config, *stubDiscoveryRunner){
		"login": func(c *discovery.Config, r *stubDiscoveryRunner) {
			c.Accounts = fullDisk{c.Accounts}
			r.updated = map[string]string{".claude/.credentials.json": "rotated"}
		},
		"why it failed": func(c *discovery.Config, r *stubDiscoveryRunner) {
			c.Cache = fullCache{c.Cache}
			r.err = cli.ModelProbeFailure(cli.ModelProbeTimeout, "slow")
		},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &stubDiscoveryRunner{
				version: "1.0.0", evidence: cli.ModelEvidence{Safe: true},
				listing: model.Listing{Source: model.SourceLive, Models: []model.Entry{{ID: "m1"}}},
			}
			var cfg discovery.Config
			var svc *discovery.Service
			e := newEnv(t, func(c *accountapi.Config) {
				cfg = discovery.Config{Accounts: c.Store, Cache: modelmem.New(), Runner: runner}
				var err error
				if svc, err = discovery.New(cfg); err != nil {
					t.Fatal(err)
				}
				broken(&cfg, runner)
				if c.Discovery, err = discovery.New(cfg); err != nil {
					t.Fatal(err)
				}
			})
			id := e.mustCreate(alice, `{"id":"c1","profile":"claude_code","files":{".claude/.credentials.json":"`+secret+`"}}`)
			failure, updated := runner.err, runner.updated
			runner.err, runner.updated = nil, nil
			if err := svc.Refresh(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			runner.err, runner.updated = failure, updated
			r := e.do(alice, "POST", "/accounts/"+id+"/discovery", "")
			if r.status != http.StatusInternalServerError || r.code(t) != "internal" || strings.Contains(r.body, "disk full") {
				t.Errorf("got %d %s", r.status, r.body)
			}
		})
	}
}
