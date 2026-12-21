// Command go-server is a minimal host for the conversation API: it mounts the HTTP handler,
// keeps conversations in memory and supports simulated or Docker-backed CLI runs. It exists to show the three things a
// real host provides (authentication, authorization/storage, and how a turn is executed); it
// is NOT safe to expose as is. Identity here is a plain request header anyone can set.
//
//	go run ./examples/go-server -login -profile claude_code -credentials /tmp/aicli-creds
//	go run ./examples/go-server -data /tmp/aicli-demo -credentials /tmp/aicli-creds
//	curl -H 'X-Demo-User: me' -H 'Content-Type: application/json' \
//	     -d '{"profile":"antigravity"}' localhost:8787/api/aicli/conversations
//
// With -demo or -account-store, turns lease their login from an account pool and
// /api/pool/ serves transport/accountapi. The demo users alice and bob share the group "team";
// the user "admin" manages every account:
//
//	curl -H 'X-Demo-User: alice' localhost:8787/api/pool/accounts
package main

import (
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
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/capture/ticket"
	"github.com/baby-hero-404/aicli/capture/wsgorilla"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/conversation/memstore"
	"github.com/baby-hero-404/aicli/janitor"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/transport/accountapi"
	"github.com/baby-hero-404/aicli/transport/httpapi"
)

// host is the application side of the contract: where a turn runs and, without an account
// store, with which credentials. With a store, the conversation service leases every turn's
// login from an account.Pool instead, so Resolve returns none.
type host struct {
	dataDir string
	// credDir holds the CLI's login files laid out like HOME (for example .gemini/...). A real
	// host loads these from its own secret store. Empty with an account store.
	credDir string
}

// Resolve implements conversation.Resolver. Everything here is decided by the server; nothing
// comes from the client.
func (h host) Resolve(_ context.Context, _ conversation.Principal, c conversation.Conversation) (run.Request, error) {
	workspace := filepath.Join(h.dataDir, "workspaces", c.ID)
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return run.Request{}, fmt.Errorf("create workspace: %w", err)
	}
	// One session directory per conversation: the CLI keeps the session that later turns resume.
	session, err := sandbox.SessionDir(filepath.Join(h.dataDir, "sessions"), c.Profile, c.ID)
	if err != nil {
		return run.Request{}, err
	}
	credFiles, err := readFiles(h.credDir)
	if err != nil {
		return run.Request{}, err
	}
	return run.Request{
		Workspace: workspace, SessionDir: session, CredentialFiles: credFiles, TaskID: c.ID,
		// Egress stays on so the CLI can reach its model API.
		Timeout: 30 * time.Minute, IdleTimeout: 5 * time.Minute,
	}, nil
}

// SaveCredentials implements conversation.Resolver: a CLI that refreshed its token during a
// turn hands the new files back, and the next Resolve must return them. With an account store
// the pool keeps refreshed logins itself and this is never called.
func (h host) SaveCredentials(_ context.Context, _ conversation.Principal, _ conversation.Conversation, files map[string]string) error {
	if h.credDir == "" {
		return nil
	}
	return saveCredentialFiles(h.credDir, files)
}

// demoGroups is the example's group directory. A real host reads groups from its own user
// records; aicli only compares the strings.
func demoGroups(user string) []string {
	if user == "alice" || user == "bob" {
		return []string{"team"}
	}
	return nil
}

// subjectOf maps the example's identity to an account subject: "admin" is the administrator.
func subjectOf(p conversation.Principal) account.Subject {
	u := string(p)
	return account.Subject{UserID: u, Groups: demoGroups(u), IsAdmin: u == "admin"}
}

// pinnedPool runs every turn on one account (the -account flag).
type pinnedPool struct {
	pool *account.Pool
	id   string
}

func (p pinnedPool) RunWith(ctx context.Context, req run.Request, o account.RunOptions) (*run.Result, string, error) {
	o.AccountID, o.Prefer = p.id, ""
	return p.pool.RunWith(ctx, req, o)
}

func saveCredentialFiles(dir string, files map[string]string) error {
	for rel, content := range files {
		dst := filepath.Join(dir, filepath.Clean("/"+rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func readFiles(dir string) (map[string]string, error) {
	if dir == "" {
		return nil, nil
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil, nil
	}
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() { // never follow symlinks out of the credentials directory
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	return out, err
}

func main() {
	demo := flag.Bool("demo", false, "simulate CLI output with disposable data and no Docker or vendor login")
	web := flag.Bool("web", false, "serve examples/web/dist on the API port")
	addr := flag.String("addr", "127.0.0.1:8787", "listen address (keep it on loopback: the demo auth is a header)")
	data := flag.String("data", filepath.Join(os.TempDir(), "aicli-demo"), "directory for workspaces and CLI sessions (sessions must sit outside $HOME)")
	creds := flag.String("credentials", "", "directory with the CLI's login files, laid out like HOME (optional)")
	accountStore := flag.String("account-store", "", "account/filestore directory from aicli-auth (mutually exclusive with -credentials)")
	accountID := flag.String("account", "", "account ID in -account-store (optional)")
	origins := flag.String("origin", "", "allowed browser Origin, for example http://localhost:3000 (optional)")
	profilesFlag := flag.String("profiles", "antigravity", "comma-separated streaming profiles to allow (claude_code and openai_codex run tools: add them only on a trusted machine)")
	loginMode := flag.Bool("login", false, "run an interactive Docker shell to log in to a CLI and save files to -credentials")
	loginProfile := flag.String("profile", "", "profile for -login (for example claude_code, openai_codex, antigravity)")
	modelsFlag := flag.String("models", "", "models clients may pick, per profile: claude_code=sonnet|opus,openai_codex=... (default: the CLI default only; -demo offers two claude aliases)")
	publish := flag.Bool("allow-user-publish", false, "let users share their own accounts with their groups or everyone")
	flag.Parse()

	if *demo && (*loginMode || *creds != "" || *accountStore != "" || *accountID != "") {
		log.Fatal("-demo cannot use real login or account options")
	}
	if *loginMode {
		if *accountStore != "" {
			log.Fatal("-login saves to -credentials; for -account-store use aicli-auth")
		}
		targetCreds := *creds
		if targetCreds == "" {
			targetCreds = filepath.Join(os.TempDir(), "aicli-demo-creds")
		}
		if err := loginInteractive(*data, *loginProfile, targetCreds); err != nil {
			log.Fatal(err)
		}
		return
	}
	profiles := parseProfiles(*profilesFlag)
	named := false
	flag.Visit(func(f *flag.Flag) { named = named || f.Name == "profiles" })
	if *demo && !named {
		// -demo never starts a CLI, so every profile is safe to offer.
		profiles = []string{"antigravity", "claude_code", "openai_codex"}
	}
	models, err := parseModels(*modelsFlag)
	if err != nil {
		log.Fatal(err)
	}
	if *demo && *modelsFlag == "" {
		models = map[string][]string{}
		if slices.Contains(profiles, "claude_code") {
			models["claude_code"] = []string{"sonnet", "opus"} // aliases claude documents
		}
	}
	cfg := serverConfig{
		data: *data, creds: *creds, accountID: *accountID, origin: *origins, profiles: profiles,
		models: models, allowUserPublish: *publish,
	}
	if err := runServer(*addr, *accountStore, cfg, *demo, *web); err != nil {
		log.Fatal(err)
	}
}

func loginInteractive(data, prof, credDir string) error {
	absData, err := filepath.Abs(data)
	if err != nil {
		return err
	}
	docker, err := dockerrt.New(dockerrt.Config{WorkspaceRoot: filepath.Join(absData, "workspaces")})
	if err != nil {
		return fmt.Errorf("docker runtime: %w", err)
	}
	absCreds, err := filepath.Abs(credDir)
	if err != nil {
		return fmt.Errorf("resolve credentials dir: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()

	if prof != "" {
		fmt.Fprintf(os.Stderr, "Opening interactive Docker shell (profile %s). Log in, then type 'exit' to save credentials to %s.\n", prof, absCreds)
	} else {
		fmt.Fprintf(os.Stderr, "Opening interactive Docker shell. Log in, then type 'exit' to save credentials to %s.\n", absCreds)
	}
	term, cleanup := newStdioTerminal()
	defer cleanup()
	return runLogin(ctx, docker, prof, absCreds, term, os.Stderr)
}

func runLogin(ctx context.Context, rt sandbox.Runtime, prof, credDir string, term capture.Terminal, out io.Writer) error {
	if prof != "" {
		if _, ok := profile.Lookup(prof); !ok {
			return fmt.Errorf("unknown profile %q", prof)
		}
	}
	seed, err := readFiles(credDir)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read existing credentials: %w", err)
	}
	res, err := (&capture.Session{Runtime: rt, Profile: prof}).RunWith(ctx, term, capture.RunOptions{Files: seed})
	if err != nil {
		return err
	}
	if len(res.Files) == 0 {
		fmt.Fprintf(out, "No credential files were created; %s was not modified.\n", credDir)
		return nil
	}
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		return fmt.Errorf("create credentials dir: %w", err)
	}
	if err := saveCredentialFiles(credDir, res.Files); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	fmt.Fprintf(out, "Saved %d credential file(s) to %s.\nStart the server with:\n  go run ./examples/go-server -origin http://localhost:5173 -credentials %s\n", len(res.Files), credDir, credDir)
	return nil
}

type stdioTerminal struct {
	resize chan sandbox.TerminalSize
}

func newStdioTerminal() (*stdioTerminal, func()) {
	restore := makeStdinRaw()
	resize := make(chan sandbox.TerminalSize, 4)
	sendSize := func() {
		if rows, cols, err := pty.Getsize(os.Stdin); err == nil && rows > 0 && cols > 0 {
			select {
			case resize <- sandbox.TerminalSize{Rows: uint(rows), Cols: uint(cols)}:
			default:
			}
		}
	}
	sendSize()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-winch:
				sendSize()
			}
		}
	}()
	return &stdioTerminal{resize: resize}, func() {
		signal.Stop(winch)
		close(done)
		close(resize)
		restore()
	}
}

func (t *stdioTerminal) Stdin() io.Reader                    { return os.Stdin }
func (t *stdioTerminal) Stdout() io.Writer                   { return os.Stdout }
func (t *stdioTerminal) Resize() <-chan sandbox.TerminalSize { return t.resize }

// parseModels reads "profile=a|b,profile2=c".
func parseModels(raw string) (map[string][]string, error) {
	out := map[string][]string{}
	for item := range strings.SplitSeq(raw, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		ref, list, ok := strings.Cut(item, "=")
		if !ok || ref == "" || list == "" {
			return nil, fmt.Errorf("-models: %q is not profile=model|model", item)
		}
		out[ref] = append(out[ref], strings.Split(list, "|")...)
	}
	return out, nil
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

// serverConfig is what newServer builds the example from.
type serverConfig struct {
	rt      sandbox.Runtime
	orphans janitor.OrphanPruner
	data    string
	// creds is the -credentials directory; store the account store (they exclude each other).
	creds     string
	store     account.Store
	accountID string
	origin    string
	profiles  []string
	models    map[string][]string
	// allowUserPublish is account.Policy.AllowUserPublish.
	allowUserPublish bool
	logger           *slog.Logger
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
		docker, err := dockerrt.New(dockerrt.Config{WorkspaceRoot: filepath.Join(absData, "workspaces")})
		if err != nil {
			return fmt.Errorf("docker runtime: %w", err)
		}
		cfg.rt, cfg.orphans = docker, docker
	}
	if accountStore != "" {
		if cfg.creds != "" {
			return errors.New("-credentials and -account-store are mutually exclusive")
		}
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
	handler, svc, j, err := newServer(cfg)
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
		_ = svc.Close(shutdown) // interrupt running turns and record them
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

func newServer(cfg serverConfig) (http.Handler, *conversation.Service, *janitor.Janitor, error) {
	if cfg.creds != "" && cfg.store != nil {
		return nil, nil, nil, errors.New("-credentials and -account-store are mutually exclusive")
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}
	logger, profiles := cfg.logger, cfg.profiles
	if len(profiles) == 0 {
		profiles = []string{"antigravity"}
	}
	absData, err := filepath.Abs(cfg.data)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resolve data dir: %w", err)
	}
	sessionsRoot := filepath.Join(absData, "sessions")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, relErr := filepath.Rel(home, sessionsRoot); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			logger.Warn("sessions directory lies inside $HOME; sandbox policy rejects session mounts under $HOME", "sessions_root", sessionsRoot)
		}
	}
	creds := cfg.creds
	if creds == "" && cfg.store == nil {
		creds = filepath.Join(absData, "credentials")
	}
	runner := &run.Runner{Runtime: cfg.rt}
	resolver := host{dataDir: absData, credDir: creds}
	var accounts *conversation.Accounts
	if cfg.store != nil {
		pool := &account.Pool{Store: cfg.store, Runner: runner}
		var runOn conversation.AccountRunner = pool
		if cfg.accountID != "" {
			runOn = pinnedPool{pool: pool, id: cfg.accountID}
		}
		accounts = &conversation.Accounts{
			Pool: runOn,
			Subject: func(_ context.Context, p conversation.Principal) (account.Subject, error) {
				return subjectOf(p), nil
			},
		}
	}
	svc, err := conversation.NewService(conversation.Config{
		Runner:     runner,
		Store:      memstore.New(),
		Authorizer: conversation.OwnerOnly{}, // each conversation belongs to its creator
		Resolver:   resolver,
		Profiles:   profiles,
		Models:     cfg.models,
		Accounts:   accounts,
		Logger:     logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var allowed []string
	if cfg.origin != "" {
		allowed = []string{cfg.origin}
	}
	auth := func(r *http.Request) (conversation.Principal, error) {
		if u := r.Header.Get("X-Demo-User"); u != "" {
			return conversation.Principal(u), nil
		}
		return "", errors.New("missing X-Demo-User")
	}
	api, err := httpapi.NewHandler(httpapi.Config{
		Service:        svc,
		Authenticate:   auth,
		AllowedOrigins: allowed,
		AllowNoOrigin:  true, // curl sends no Origin
		Logger:         logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/aicli/", http.StripPrefix("/api/aicli", api))
	_, demo := cfg.rt.(*demoRuntime)
	if cfg.store != nil {
		if err := mountAccounts(mux, cfg, runner, auth, allowed, profiles, absData, demo); err != nil {
			return nil, nil, nil, err
		}
	}
	mountLoginHandlers(mux, cfg.rt, resolver, cfg.store, auth, allowed, profiles, logger)

	// Background housekeeping, no cron: turns whose owner died (for example after a crash) are marked
	// interrupted, orphaned sandbox containers are removed, and workspaces and CLI sessions that saw
	// no activity for 30 days are deleted.
	j := janitor.New(janitor.Config{
		Conversations: svc,
		Orphans:       cfg.orphans,
		Filesystem: sandbox.JanitorConfig{
			WorkspacesRoot: filepath.Join(absData, "workspaces"),
			SessionsRoot:   sessionsRoot,
		},
		Logger: logger,
	})
	return mux, svc, j, nil
}

// mountAccounts serves the account API under /api/pool and, outside the demo, a login terminal
// that stores what it captures straight into the account store.
func mountAccounts(mux *http.ServeMux, cfg serverConfig, runner *run.Runner, auth func(*http.Request) (conversation.Principal, error), allowed, profiles []string, data string, demo bool) error {
	var offered []string
	for _, ref := range profiles {
		if p, ok := profile.Lookup(ref); ok && p.CredentialProvider != "" {
			offered = append(offered, ref)
		}
	}
	tickets := ticket.NewMemory(0)
	acfg := accountapi.Config{
		Store: cfg.store,
		Authenticate: func(r *http.Request) (account.Subject, error) {
			p, err := auth(r)
			if err != nil {
				return account.Subject{}, err
			}
			return subjectOf(p), nil
		},
		Policy:         account.Policy{AllowUserPublish: cfg.allowUserPublish},
		Profiles:       offered,
		Models:         cfg.models,
		PTYLogin:       !demo,
		Tickets:        tickets,
		AllowedOrigins: allowed,
		AllowNoOrigin:  true,
		Logger:         cfg.logger,
	}
	if !demo {
		acfg.Checker = runner
		acfg.CheckBase = func(context.Context) (run.Request, func(), error) {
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
			AllowedOrigins: allowed,
			Banner:         api.LoginBanner,
			OnComplete:     api.CompleteLogin,
		}
		mux.HandleFunc("GET /api/pool/login/ws", func(w http.ResponseWriter, r *http.Request) {
			ws.ServeTerminal(w, r, accountapi.TicketScope)
		})
	}
	return nil
}

const loginTicketScope = "demo-login"

func mountLoginHandlers(
	mux *http.ServeMux,
	rt sandbox.Runtime,
	resolver host,
	store account.Store,
	auth func(*http.Request) (conversation.Principal, error),
	allowedOrigins []string,
	profiles []string,
	logger *slog.Logger,
) {
	_, demo := rt.(*demoRuntime)
	if demo {
		mountChecks(mux, allowedOrigins)
	}
	tickets := ticket.NewMemory(0)
	wsHandler := &wsgorilla.Handler{
		Tickets: tickets, ServerOnly: true,
		Session: &capture.Session{
			Runtime: rt,
			Env:     map[string]string{"CLAUDE_CONFIG_DIR": "/workspace/.claude"},
		},
		AllowedOrigins: allowedOrigins,
		Banner: func(t ticket.Ticket) string {
			cmdHint := "codex login, claude, or agy"
			switch t.Value {
			case "openai_codex":
				cmdHint = "codex login --device-auth (or codex login)"
			case "claude_code":
				cmdHint = "claude"
			case "antigravity":
				cmdHint = "agy"
			}
			return fmt.Sprintf("Connected to sandbox login shell (HOME=/workspace).\r\nRun %s, finish sign-in, then type 'exit' to save credentials.\r\n\r\n", cmdHint)
		},
		OnComplete: func(t ticket.Ticket, res capture.Result) error {
			if len(res.Files) == 0 {
				return errors.New("the login session created no login files")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := resolver.SaveCredentials(ctx, conversation.Principal(t.Subject), conversation.Conversation{Profile: t.Value}, res.Files); err != nil {
				logger.Error("save captured login credentials", "profile", t.Value, "err", err)
				return err
			}
			logger.Info("saved captured login credentials", "profile", t.Value, "files", len(res.Files))
			return nil
		},
	}

	mux.HandleFunc("POST /api/login/ticket", func(w http.ResponseWriter, r *http.Request) {
		if !wsgorilla.OriginAllowed(r, allowedOrigins) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		p, err := auth(r)
		if err != nil || p == "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if demo {
			http.NotFound(w, r)
			return
		}
		if store != nil {
			http.Error(w, "With an account store, log in through /api/pool/login/ticket", http.StatusConflict)
			return
		}
		var req struct {
			Profile string `json:"profile"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if req.Profile == "" {
			req.Profile = profiles[0]
		}
		if !slices.Contains(profiles, req.Profile) {
			http.Error(w, "profile not allowed", http.StatusBadRequest)
			return
		}
		tok, err := tickets.Mint(r.Context(), ticket.Ticket{
			Subject: string(p),
			Scope:   loginTicketScope,
			Value:   req.Profile,
		})
		if err != nil {
			http.Error(w, "failed to mint ticket", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ticket": tok})
	})

	mux.HandleFunc("GET /api/login/ws", func(w http.ResponseWriter, r *http.Request) {
		wsHandler.ServeTerminal(w, r, loginTicketScope)
	})

	mux.HandleFunc("GET /api/login/status", func(w http.ResponseWriter, r *http.Request) {
		p, err := auth(r)
		if err != nil || p == "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		var names []string
		if store != nil {
			subj := subjectOf(p)
			if list, err := store.List(r.Context(), account.Filter{}); err == nil {
				for _, acc := range list {
					if !acc.Corrupt && !acc.Disabled && !acc.AuthInvalid && subj.CanUse(acc) {
						names = append(names, acc.ID+" ("+acc.Provider+")")
					}
				}
			}
		} else if files, err := readFiles(resolver.credDir); err == nil {
			for name := range files {
				names = append(names, name)
			}
			slices.Sort(names)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"files": names, "demo": demo, "profiles": profiles, "store": store != nil, "admin": subjectOf(p).IsAdmin})
	})
}
