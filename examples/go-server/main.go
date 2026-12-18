// Command go-server is a minimal host for the conversation API: it mounts the HTTP handler,
// keeps conversations in memory and runs agy in Docker. It exists to show the three things a
// real host provides (authentication, authorization/storage, and how a turn is executed); it
// is NOT safe to expose as is. Identity here is a plain request header anyone can set.
//
//	go run ./examples/go-server -login -profile claude_code -credentials /tmp/aicli-creds
//	go run ./examples/go-server -data /tmp/aicli-demo -credentials /tmp/aicli-creds
//	curl -H 'X-Demo-User: me' -H 'Content-Type: application/json' \
//	     -d '{"profile":"antigravity"}' localhost:8787/api/aicli/conversations
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/capture"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/conversation/memstore"
	"github.com/baby-hero-404/aicli/janitor"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/transport/httpapi"
)

// host is the application side of the contract: where a turn runs and with which credentials.
type host struct {
	dataDir string
	// credDir holds the CLI's login files laid out like HOME (for example .gemini/...). A real
	// host loads these from its own secret store, per account.
	credDir   string
	store     account.Store
	accountID string
}

// Resolve implements conversation.Resolver. Everything here is decided by the server; nothing
// comes from the client.
func (h host) Resolve(ctx context.Context, _ conversation.Principal, c conversation.Conversation) (run.Request, error) {
	workspace := filepath.Join(h.dataDir, "workspaces", c.ID)
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return run.Request{}, fmt.Errorf("create workspace: %w", err)
	}
	// One session directory per conversation: the CLI keeps the session that later turns resume.
	session, err := sandbox.SessionDir(filepath.Join(h.dataDir, "sessions"), c.Profile, c.ID)
	if err != nil {
		return run.Request{}, err
	}
	credFiles, credEnv, err := h.loadCredentials(ctx, c.Profile)
	if err != nil {
		return run.Request{}, err
	}
	return run.Request{
		Workspace: workspace, SessionDir: session, CredentialFiles: credFiles, CredentialEnv: credEnv, TaskID: c.ID,
		// Egress stays on so the CLI can reach its model API.
		Timeout: 30 * time.Minute, IdleTimeout: 5 * time.Minute,
	}, nil
}

func (h host) loadCredentials(ctx context.Context, profileRef string) (map[string]string, map[string]string, error) {
	if h.store != nil {
		_, creds, err := h.pickAccount(ctx, profileRef)
		if err != nil {
			return nil, nil, err
		}
		files := make(map[string]string, len(creds.Files))
		for k, v := range creds.Files {
			files[k] = string(v)
		}
		return files, maps.Clone(creds.Env), nil
	}
	files, err := readFiles(h.credDir)
	return files, nil, err
}

func (h host) pickAccount(ctx context.Context, profileRef string) (account.Account, account.Credentials, error) {
	p, ok := profile.Lookup(profileRef)
	if !ok {
		return account.Account{}, account.Credentials{}, fmt.Errorf("unknown profile %q", profileRef)
	}
	if h.accountID != "" {
		acc, creds, err := h.store.Get(ctx, h.accountID)
		if err != nil {
			return account.Account{}, account.Credentials{}, fmt.Errorf("load account %q: %w", h.accountID, err)
		}
		if acc.Corrupt || acc.Disabled || acc.AuthInvalid {
			return account.Account{}, account.Credentials{}, fmt.Errorf("account %q is not usable (disabled=%v auth_invalid=%v corrupt=%v)", acc.ID, acc.Disabled, acc.AuthInvalid, acc.Corrupt)
		}
		if p.CredentialProvider != "" && acc.Provider != p.CredentialProvider {
			return account.Account{}, account.Credentials{}, fmt.Errorf("account %q belongs to provider %q, want %q", acc.ID, acc.Provider, p.CredentialProvider)
		}
		return acc, creds, nil
	}
	list, err := h.store.List(ctx, account.Filter{Provider: p.CredentialProvider})
	if err != nil {
		return account.Account{}, account.Credentials{}, fmt.Errorf("list accounts: %w", err)
	}
	for _, item := range list {
		if item.Corrupt || item.Disabled || item.AuthInvalid {
			continue
		}
		acc, creds, err := h.store.Get(ctx, item.ID)
		if err != nil {
			continue
		}
		return acc, creds, nil
	}
	return account.Account{}, account.Credentials{}, fmt.Errorf("no usable account in store for provider %q (run aicli-auth first)", p.CredentialProvider)
}

// SaveCredentials implements conversation.Resolver: a CLI that refreshed its token during a
// turn hands the new files back, and the next Resolve must return them.
func (h host) SaveCredentials(ctx context.Context, _ conversation.Principal, c conversation.Conversation, files map[string]string) error {
	if h.store != nil {
		acc, creds, err := h.pickAccount(ctx, c.Profile)
		if err != nil {
			return err
		}
		if creds.Files == nil {
			creds.Files = map[string][]byte{}
		}
		for rel, content := range files {
			creds.Files[rel] = []byte(content)
		}
		_, err = h.store.Put(ctx, acc, &creds, account.PutReplace)
		return err
	}
	if h.credDir == "" {
		return nil
	}
	return saveCredentialFiles(h.credDir, files)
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
	addr := flag.String("addr", "127.0.0.1:8787", "listen address (keep it on loopback: the demo auth is a header)")
	data := flag.String("data", filepath.Join(os.TempDir(), "aicli-demo"), "directory for workspaces and CLI sessions (sessions must sit outside $HOME)")
	creds := flag.String("credentials", "", "directory with the CLI's login files, laid out like HOME (optional)")
	accountStore := flag.String("account-store", "", "account/filestore directory from aicli-auth (mutually exclusive with -credentials)")
	accountID := flag.String("account", "", "account ID in -account-store (optional)")
	origins := flag.String("origin", "", "allowed browser Origin, for example http://localhost:3000 (optional)")
	profilesFlag := flag.String("profiles", "antigravity,claude_code,openai_codex", "comma-separated streaming profiles to allow")
	loginMode := flag.Bool("login", false, "run an interactive Docker shell to log in to a CLI and save files to -credentials")
	loginProfile := flag.String("profile", "", "profile for -login (for example claude_code, openai_codex, antigravity)")
	flag.Parse()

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
	if err := runServer(*addr, *data, *creds, *accountStore, *accountID, *origins, profiles); err != nil {
		log.Fatal(err)
	}
}

func loginInteractive(data, prof, credDir string) error {
	absData, err := filepath.Abs(data)
	if err != nil {
		return fmt.Errorf("resolve data dir: %w", err)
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

func parseProfiles(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runServer(addr, data, creds, accountStore, accountID, origin string, profiles []string) error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	absData, err := filepath.Abs(data)
	if err != nil {
		return fmt.Errorf("resolve data dir: %w", err)
	}
	docker, err := dockerrt.New(dockerrt.Config{WorkspaceRoot: filepath.Join(absData, "workspaces")})
	if err != nil {
		return fmt.Errorf("docker runtime: %w", err)
	}
	var store account.Store
	if accountStore != "" {
		if creds != "" {
			return errors.New("-credentials and -account-store are mutually exclusive")
		}
		absStore, err := filepath.Abs(accountStore)
		if err != nil {
			return fmt.Errorf("resolve account store: %w", err)
		}
		store, err = filestore.New(absStore, nil)
		if err != nil {
			return err
		}
	}
	handler, svc, j, err := newServer(docker, docker, absData, creds, store, accountID, origin, profiles, logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	j.Start(ctx)

	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = svc.Close(shutdown) // interrupt running turns and record them
		_ = srv.Shutdown(shutdown)
	}()
	logger.Info("listening", "addr", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newServer(rt sandbox.Runtime, orphans janitor.OrphanPruner, data, creds string, store account.Store, accountID, origin string, profiles []string, logger *slog.Logger) (http.Handler, *conversation.Service, *janitor.Janitor, error) {
	if creds != "" && store != nil {
		return nil, nil, nil, errors.New("-credentials and -account-store are mutually exclusive")
	}
	if len(profiles) == 0 {
		profiles = []string{"antigravity", "claude_code", "openai_codex"}
	}
	absData, err := filepath.Abs(data)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resolve data dir: %w", err)
	}
	sessionsRoot := filepath.Join(absData, "sessions")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, relErr := filepath.Rel(home, sessionsRoot); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			logger.Warn("sessions directory lies inside $HOME; sandbox policy rejects session mounts under $HOME", "sessions_root", sessionsRoot)
		}
	}
	svc, err := conversation.NewService(conversation.Config{
		Runner:     &run.Runner{Runtime: rt},
		Store:      memstore.New(),
		Authorizer: conversation.OwnerOnly{}, // each conversation belongs to its creator
		Resolver:   host{dataDir: absData, credDir: creds, store: store, accountID: accountID},
		Profiles:   profiles,
		Logger:     logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var allowed []string
	if origin != "" {
		allowed = []string{origin}
	}
	api, err := httpapi.NewHandler(httpapi.Config{
		Service: svc,
		Authenticate: func(r *http.Request) (conversation.Principal, error) {
			if u := r.Header.Get("X-Demo-User"); u != "" {
				return conversation.Principal(u), nil
			}
			return "", errors.New("missing X-Demo-User")
		},
		AllowedOrigins: allowed,
		AllowNoOrigin:  true, // curl sends no Origin
		Logger:         logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/aicli/", http.StripPrefix("/api/aicli", api))

	// Background housekeeping, no cron: turns whose owner died (for example after a crash) are marked
	// interrupted, orphaned sandbox containers are removed, and workspaces and CLI sessions that saw
	// no activity for 30 days are deleted.
	j := janitor.New(janitor.Config{
		Conversations: svc,
		Orphans:       orphans,
		Filesystem: sandbox.JanitorConfig{
			WorkspacesRoot: filepath.Join(absData, "workspaces"),
			SessionsRoot:   sessionsRoot,
		},
		Logger: logger,
	})
	return mux, svc, j, nil
}
