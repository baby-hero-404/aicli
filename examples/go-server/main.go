// Command go-server is a minimal host for the aicli.Client HTTP API: it mounts the routed API
// under /api/aicli/, serves transport/accountapi under /api/pool/, and supports simulated (-demo)
// or Docker-backed (-account-store) CLI runs. It is NOT safe to expose as is: identity here is a
// plain X-Demo-User request header anyone can set.
//
// The demo users alice and bob share the group "team"; the user "admin" manages every account and
// may edit routing policy:
//
//	go run ./examples/go-server -demo -web
//	go run ./examples/go-server -web -account-store /var/tmp/aicli-try/accounts -routing examples/go-server/routing.example.json
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/capture/wsgorilla"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/conversation"
	convstore "github.com/baby-hero-404/aicli/conversation/filestore"
	convmem "github.com/baby-hero-404/aicli/conversation/memstore"
	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
	modelmem "github.com/baby-hero-404/aicli/discovery/memstore"
	"github.com/baby-hero-404/aicli/janitor"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	policystore "github.com/baby-hero-404/aicli/routing/filestore"
	policymem "github.com/baby-hero-404/aicli/routing/memstore"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/transport/accountapi"
	"github.com/baby-hero-404/aicli/transport/httpapi"
)

const workspaceTaskKey = "workspace"

// routingFile holds static model lists and classification rules loaded by -routing, using the same
// JSON shape as cmd/aicli-run's configuration.
type routingFile struct {
	ModelRules   []model.Rule           `json:"model_rules"`
	StaticModels []discovery.StaticList `json:"static_models"`
}

func readRoutingFile(path string) (routingFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return routingFile{}, fmt.Errorf("read routing file: %w", err)
	}
	var rf routingFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rf); err != nil {
		return routingFile{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return routingFile{}, fmt.Errorf("%s: something follows the routing configuration", path)
	}
	return rf, nil
}

// builtinProviders matches builtinProviders() in cmd/aicli-run/host.go.
func builtinProviders() []aicli.Provider {
	return []aicli.Provider{
		{Name: "claude", Text: "claude_code_notools", Agent: "claude_code"},
		{Name: "codex", Text: "openai_codex_notools", Agent: "openai_codex"},
		{Name: "agy", Agent: "antigravity"},
	}
}

// demoGroups is the example's group directory. A real host reads groups from its own user
// records; aicli only compares the strings.
func demoGroups(user string) []string {
	if user == "alice" || user == "bob" {
		return []string{"team"}
	}
	return nil
}

// The UI sends encodeURIComponent(name). Decode once, leaving literal plus signs intact.
func subjectOf(r *http.Request) (account.Subject, error) {
	user, err := url.PathUnescape(r.Header.Get("X-Demo-User"))
	if err != nil || !utf8.ValidString(user) || strings.TrimSpace(user) == "" || strings.ContainsFunc(user, unicode.IsControl) {
		return account.Subject{}, errors.New("missing or invalid X-Demo-User")
	}
	return account.Subject{UserID: user, Groups: demoGroups(user), IsAdmin: user == "admin"}, nil
}

func parseProfiles(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func main() {
	demo := flag.Bool("demo", false, "simulate CLI output with disposable data and no Docker or vendor login")
	web := flag.Bool("web", false, "serve examples/web/dist on the API port")
	addr := flag.String("addr", "127.0.0.1:8787", "listen address (keep it on loopback: the demo auth is a header)")
	data := flag.String("data", filepath.Join(os.TempDir(), "aicli-demo"), "directory for workspaces, routing, conversations and routed-sessions (must sit outside $HOME)")
	accountStore := flag.String("account-store", "", "account/filestore directory from aicli-auth (required without -demo)")
	routingPath := flag.String("routing", "", "JSON file with static_models and model_rules (same shape as cmd/aicli-run)")
	origins := flag.String("origin", "", "allowed browser Origin, for example http://localhost:3000 (optional)")
	profilesFlag := flag.String("profiles", "claude_code,openai_codex,antigravity", "comma-separated profiles offered for account login in /api/pool/")
	image := flag.String("image", "", "Docker image with the CLIs (default "+dockerrt.DefaultImage+")")
	prune := flag.Bool("prune-containers", false, "remove stopped aicli containers in the background, those of other programs on this Docker daemon included")
	publish := flag.Bool("allow-user-publish", false, "let users share their own accounts with their groups or everyone")
	flag.Parse()

	if *demo && *accountStore != "" {
		log.Fatal("-demo cannot use -account-store")
	}
	if !*demo && *accountStore == "" {
		log.Fatal("-account-store is required (or pass -demo)")
	}
	var rf routingFile
	if *routingPath != "" {
		var err error
		rf, err = readRoutingFile(*routingPath)
		if err != nil {
			log.Fatal(err)
		}
	}
	cfg := serverConfig{
		data:             *data,
		origin:           *origins,
		profiles:         parseProfiles(*profilesFlag),
		staticModels:     rf.StaticModels,
		modelRules:       rf.ModelRules,
		allowUserPublish: *publish,
		image:            *image,
		pruneContainers:  *prune,
	}
	if err := runServer(*addr, *accountStore, cfg, *demo, *web); err != nil {
		log.Fatal(err)
	}
}

// serverConfig is what newServer builds the example from.
type serverConfig struct {
	rt           sandbox.Runtime
	orphans      janitor.OrphanPruner
	data         string
	store        account.Store
	image        string // "" means the Docker runtime's default
	origin       string
	profiles     []string
	staticModels []discovery.StaticList
	modelRules   []model.Rule
	// allowUserPublish is account.Policy.AllowUserPublish.
	allowUserPublish bool
	// pruneContainers lets the janitor remove stopped aicli containers on the whole Docker daemon.
	pruneContainers bool
	logger          *slog.Logger
}

func runServer(addr, accountStore string, cfg serverConfig, demo, web bool) error {
	cfg.logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	if demo || web {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return errors.New("serve the example on a loopback address")
		}
	}
	if demo {
		dir, err := os.MkdirTemp("", "aicli-example-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		cfg.data = dir
	}
	absData, err := filepath.Abs(cfg.data)
	if err != nil {
		return fmt.Errorf("resolve data dir: %w", err)
	}
	cfg.data = absData
	if demo {
		cfg.rt = &demoRuntime{}
		if cfg.store, err = demoStore(context.Background()); err != nil {
			return err
		}
	} else {
		docker, err := dockerrt.New(dockerrt.Config{Image: cfg.image, WorkspaceRoot: filepath.Join(absData, "workspaces")})
		if err != nil {
			return fmt.Errorf("docker runtime: %w", err)
		}
		cfg.rt = docker
		if cfg.pruneContainers {
			cfg.orphans = docker
		}
	}
	if accountStore != "" {
		absStore, err := filepath.Abs(accountStore)
		if err != nil {
			return fmt.Errorf("resolve account store: %w", err)
		}
		opts, oerr := filestore.OptionsFromEnv(os.LookupEnv)
		if oerr != nil {
			return oerr
		}
		if cfg.store, err = filestore.New(absStore, nil, opts...); err != nil {
			return err
		}
	}
	handler, client, j, err := newServer(cfg)
	if err != nil {
		return err
	}
	logger := cfg.logger

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if web {
		const dist = "examples/web/dist"
		if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
			return fmt.Errorf("build the UI with make example-build and run from the repository root: %w", err)
		}
		mux := http.NewServeMux()
		mux.Handle("/api/", handler)
		mux.Handle("/", http.FileServer(http.Dir(dist)))
		handler = mux
	}
	j.Start(ctx)
	defer j.Wait()

	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.Close(shutdown) // interrupt running turns and record them
		_ = srv.Shutdown(shutdown)
	}()
	logger.Info("listening", "url", "http://"+addr, "simulated", demo)
	err = srv.ListenAndServe()
	stop()
	<-done
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newServer(cfg serverConfig) (http.Handler, *aicli.Client, *janitor.Janitor, error) {
	if cfg.store == nil {
		return nil, nil, nil, errors.New("an account store is required")
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}
	logger, profiles := cfg.logger, cfg.profiles
	if len(profiles) == 0 {
		profiles = []string{"claude_code", "openai_codex", "antigravity"}
	}
	absData, err := filepath.Abs(cfg.data)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resolve data dir: %w", err)
	}
	workspacesRoot := filepath.Join(absData, "workspaces")
	routedSessions := filepath.Join(absData, "routed-sessions")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, relErr := filepath.Rel(home, routedSessions); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			logger.Warn("routed-sessions directory lies inside $HOME; sandbox policy rejects session mounts under $HOME", "state_root", routedSessions)
		}
	}

	baseRunner := &run.Runner{Runtime: cfg.rt}
	_, demo := cfg.rt.(*demoRuntime)
	var runner aicli.Runner = baseRunner
	var cache discovery.ModelCacheStore
	var rules model.Rules
	var staticModels []discovery.StaticList
	if demo {
		runner = &demoRunner{runner: baseRunner}
		cache = modelmem.New()
		rules, err = demoRules()
		if err != nil {
			return nil, nil, nil, err
		}
	} else {
		cache, err = modelstore.New(filepath.Join(absData, "models"))
		if err != nil {
			return nil, nil, nil, err
		}
		rules, err = model.NewRules(cfg.modelRules...)
		if err != nil {
			return nil, nil, nil, err
		}
		staticModels = cfg.staticModels
	}
	discoverySvc, err := discovery.New(discovery.Config{
		Accounts: cfg.store,
		Cache:    cache,
		Runner:   runner,
		Rules:    rules,
		Static:   staticModels,
		Logger:   logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	watchedStore := discoverySvc.Watch(cfg.store)
	if demo {
		refreshDemoModels(context.Background(), cfg.store, discoverySvc)
	}

	var policy routing.PolicyStore
	var convStore conversation.RoutingStore
	if demo {
		policy = policymem.New()
		convStore = convmem.New()
	} else {
		policy, err = policystore.New(filepath.Join(absData, "routing"))
		if err != nil {
			return nil, nil, nil, err
		}
		convStore, err = convstore.New(filepath.Join(absData, "conversations"))
		if err != nil {
			return nil, nil, nil, err
		}
	}

	providers := builtinProviders()
	workspace := func(_ context.Context, _ account.Subject, task, conversationID string) (aicli.Task, error) {
		if task != workspaceTaskKey {
			return aicli.Task{}, routing.Fail(routing.KindForbidden, "unknown task")
		}
		if err := os.MkdirAll(workspacesRoot, 0o755); err != nil {
			return aicli.Task{}, fmt.Errorf("create workspaces root: %w", err)
		}
		var dir string
		if conversationID == "" {
			var err error // not newServer's: requests run at the same time
			dir, err = os.MkdirTemp(workspacesRoot, "run-")
			if err != nil {
				return aicli.Task{}, fmt.Errorf("create run workspace: %w", err)
			}
		} else {
			if filepath.Base(conversationID) != conversationID || conversationID == "." || conversationID == ".." {
				return aicli.Task{}, routing.Fail(routing.KindInvalidRequest, "invalid conversation ID")
			}
			dir = filepath.Join(workspacesRoot, conversationID)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return aicli.Task{}, fmt.Errorf("create workspace: %w", err)
			}
		}
		return aicli.Task{
			Workspace:   dir,
			Timeout:     30 * time.Minute,
			IdleTimeout: 5 * time.Minute,
		}, nil
	}

	client, err := aicli.NewClient(aicli.Config{
		Runner:    runner,
		Accounts:  watchedStore,
		Models:    discoverySvc,
		Providers: providers,
		Identity:  aicli.SubjectFromContext,
		Permissions: func(_ context.Context, s account.Subject) (routing.Permissions, error) {
			p := routing.Permissions{EditPolicy: s.IsAdmin}
			for _, x := range providers {
				p.Providers = append(p.Providers, routing.ProviderPermission{Name: x.Name})
			}
			return p, nil
		},
		Policy:              policy,
		AllowUnverifiedJobs: true,
		Workspace:           workspace,
		Logger:              logger,
		Conversations: &conversation.Config{
			Store: convStore,
			Routing: &conversation.Routing{
				StateRoot: routedSessions,
				Transfer: &conversation.Transfer{
					Grant: func(context.Context, conversation.Principal, conversation.Conversation, string) (bool, error) {
						return true, nil
					},
				},
			},
		},
	})
	if err != nil {
		return nil, nil, nil, err
	}

	var allowed []string
	if cfg.origin != "" {
		allowed = []string{cfg.origin}
	}
	api, err := httpapi.NewHandler(httpapi.Config{
		Client:         client,
		Subject:        subjectOf,
		AllowedOrigins: allowed,
		AllowNoOrigin:  true, // curl sends no Origin
		Logger:         logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/aicli/", http.StripPrefix("/api/aicli", api))
	if err := mountAccounts(mux, cfg, watchedStore, baseRunner, discoverySvc, allowed, profiles, absData, demo); err != nil {
		return nil, nil, nil, err
	}
	if demo {
		mountChecks(mux, allowed)
	}
	mountStatus(mux, watchedStore, profiles, demo)

	// Background housekeeping, no cron: turns whose owner died are marked interrupted, unused routed
	// sessions are cleaned, logins such an owner held are recovered where safe, model lists that are
	// due are refreshed, orphaned sandbox containers are removed (with -prune-containers), and idle
	// workspaces are deleted. Do NOT put routedSessions in Filesystem.SessionsRoot: a session can
	// hold the only valid copy of a login's token.
	var logins janitor.LoginRecoverer
	if !demo {
		logins = &account.Recoverer{Store: watchedStore, Runner: baseRunner, CheckBase: checkBase(absData), Logger: logger}
	}
	j := janitor.New(janitor.Config{
		Conversations: client.ConversationService(),
		Sessions:      client.ConversationService(),
		Logins:        logins,
		Models:        discoverySvc,
		Orphans:       cfg.orphans,
		Filesystem: sandbox.JanitorConfig{
			WorkspacesRoot: workspacesRoot,
		},
		Logger: logger,
	})
	return mux, client, j, nil
}

func refreshDemoModels(ctx context.Context, store account.Store, d *discovery.Service) {
	list, err := store.List(ctx, account.Filter{})
	if err != nil {
		return
	}
	for _, acc := range list {
		_ = d.Refresh(ctx, acc.ID)
	}
}

// checkBase gives every login check an empty workspace of its own.
func checkBase(data string) func(context.Context) (run.Request, func(), error) {
	return func(context.Context) (run.Request, func(), error) {
		root := filepath.Join(data, "workspaces")
		if err := os.MkdirAll(root, 0o755); err != nil {
			return run.Request{}, nil, err
		}
		dir, err := os.MkdirTemp(root, "check-")
		if err != nil {
			return run.Request{}, nil, err
		}
		return run.Request{Workspace: dir, TaskID: filepath.Base(dir)}, func() { _ = os.RemoveAll(dir) }, nil
	}
}

// mountAccounts serves the account API under /api/pool and, outside the demo, a login terminal
// that stores what it captures straight into the account store.
func mountAccounts(mux *http.ServeMux, cfg serverConfig, store account.Store, runner *run.Runner, discoverySvc *discovery.Service, allowed, profiles []string, data string, demo bool) error {
	var offered []string
	for _, ref := range profiles {
		if p, ok := profileset.Lookup(ref); ok && p.CredentialProvider != "" {
			offered = append(offered, ref)
		}
	}
	tickets := ticket.NewMemory(0)
	acfg := accountapi.Config{
		Store:              store,
		Authenticate:       subjectOf,
		Policy:             account.Policy{AllowUserPublish: cfg.allowUserPublish},
		Profiles:           offered,
		Discovery:          discoverySvc,
		DiscoverySimulated: demo,
		PTYLogin:           !demo,
		Tickets:            tickets,
		AllowedOrigins:     allowed,
		AllowNoOrigin:      true,
		Logger:             cfg.logger,
	}
	if !demo {
		acfg.Checker = runner
		acfg.CheckBase = checkBase(data)
	}
	api, err := accountapi.NewHandler(acfg)
	if err != nil {
		return err
	}
	mux.Handle("/api/pool/", http.StripPrefix("/api/pool", api))
	if !demo {
		ws := &wsgorilla.Handler{
			Tickets: tickets, ServerOnly: true,
			Session: &capture.Session{
				Runtime: cfg.rt,
				Env:     map[string]string{"CLAUDE_CONFIG_DIR": "/workspace/.claude"},
			},
			// A one-time code lives 15 minutes, and a user who was too slow gets new ones in the same session.
			SessionTimeout: time.Hour,
			AllowedOrigins: allowed,
			Banner:         api.LoginBanner,
			OnComplete:     api.CompleteLogin,
			Logger:         cfg.logger,
		}
		mux.HandleFunc("GET /api/pool/login/ws", func(w http.ResponseWriter, r *http.Request) {
			ws.ServeTerminal(w, r, accountapi.TicketScope)
		})
	}
	return nil
}

func mountStatus(mux *http.ServeMux, store account.Store, profiles []string, demo bool) {
	mux.HandleFunc("GET /api/login/status", func(w http.ResponseWriter, r *http.Request) {
		subj, err := subjectOf(r)
		if err != nil {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		var names []string
		if list, err := store.List(r.Context(), account.Filter{}); err == nil {
			for _, acc := range list {
				if !acc.Corrupt && !acc.Disabled && !acc.AuthInvalid && !acc.Uncertain && subj.CanUse(acc) {
					names = append(names, acc.ID+" ("+acc.Provider+")")
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"files": names, "demo": demo, "profiles": profiles, "store": true, "admin": subj.IsAdmin})
	})
}
