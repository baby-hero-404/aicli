// Command aicli-auth manages the accounts an account.Store holds: it logs in to a CLI in a
// private temporary HOME, stores API keys, lists accounts and their state, checks that a login
// still works, and enables, disables or removes accounts. It never prints a credential, and it
// never reads or writes the invoking user's own HOME logins.
//
//	aicli-auth [--store DIR] [--models DIR] <command> [flags]
//
// Commands:
//
//	login --profile P --id ID [--replace] [account flags]
//	      runs the profile's login command with an empty temporary HOME attached to this terminal,
//	      reads the profile's login files from it and stores them. The temporary HOME is removed.
//	add-key --profile P --id ID [--env-name NAME] [--replace] [account flags]
//	      stores an API key read from standard input (pipe it; it is never an argument).
//	import-dir --profile P --id ID --dir DIR [--replace] [account flags]
//	      stores the profile's login files read from DIR, laid out as under a HOME.
//	list                          the accounts and their state
//	check --id ID [--profile P] [--image IMG]
//	                              runs the profile's auth check with the account's login
//	enable --id ID | disable --id ID | clear-cooldown --id ID
//	remove --id ID [--force]
//	set --id ID [--label L] [--scope S] [--groups a,b] [--owner U] [--priority N]
//	                              changes access settings, display name or priority
//	encrypt                       rewrites every plaintext record encrypted (needs
//	                              AICLI_ACCOUNT_PASSPHRASE_FILE; records already encrypted stay)
//
// Account flags: --priority N (lower first), --models a,b (empty: any), --max-concurrent N,
// --owner U, --scope private|group|global (default global), --groups a,b, --label L.
//
// The store is a directory (default $HOME/.aicli/v2/accounts, or AICLI_ACCOUNT_STORE, or --store),
// readable by this user only. Its files are encrypted when AICLI_ACCOUNT_PASSPHRASE_FILE names a
// passphrase file (see "encrypt"); without it they are protected by permissions only.
//
// --models DIR (or AICLI_MODEL_CACHE) names the model lists that go with the store: the "models"
// directory in the state directory of an aicli-run configuration. A sign-in then starts a new list and a
// removal deletes the old one. Without it a new login is not offered the configuration's static_models.
//
// Exit status: 0 success; 1 the command ran and failed (including a login that does not work);
// 2 usage error or an unknown account, before anything was changed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/toolchain"
)

const (
	exitOK       = 0
	exitFail     = 1
	exitUsageErr = 2
)

// errUsage marks a mistake in how the command was invoked.
var errUsage = errors.New("usage")

func usagef(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, args...))
}

// deps are the parts of the environment the command touches, replaceable in tests.
type deps struct {
	home       func() (string, error)
	getenv     func(string) string
	openStore  func(dir string) (account.Store, error)
	newRuntime func() (sandbox.Runtime, error)
	// runLogin runs the vendor's login command with home as HOME, attached to the terminal.
	runLogin func(ctx context.Context, argv []string, home string, env []string, in io.Reader, out, errOut io.Writer) error
	// isTerminal reports whether r is an interactive terminal.
	isTerminal func(r io.Reader) bool
	sleep      func(ctx context.Context, d time.Duration) error
	// checkBusyWait is how long check waits for a leased account.
	checkBusyWait time.Duration
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runCommand(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, defaultDeps()))
}

func defaultDeps() deps {
	return deps{
		home:   os.UserHomeDir,
		getenv: os.Getenv,
		openStore: func(dir string) (account.Store, error) {
			opts, err := filestore.OptionsFromEnv(os.LookupEnv)
			if err != nil {
				return nil, err
			}
			return filestore.New(dir, nil, opts...)
		},
		newRuntime: func() (sandbox.Runtime, error) {
			docker, err := dockerrt.New(dockerrt.Config{})
			if err != nil {
				return nil, err
			}
			reg, err := builtin.New()
			if err != nil {
				return nil, err
			}
			return toolchain.WrapDefault(docker, reg.Tools()...)
		},
		runLogin:      execLogin,
		isTerminal:    isTerminal,
		checkBusyWait: 30 * time.Second,
	}
}

func runCommand(ctx context.Context, args []string, in io.Reader, stdout, stderr io.Writer, d deps) int {
	err := dispatch(ctx, args, in, stdout, stderr, d)
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errUsage):
		fmt.Fprintln(stderr, "aicli-auth:", err)
		return exitUsageErr
	case errors.Is(err, flag.ErrHelp):
		return exitUsageErr
	}
	fmt.Fprintln(stderr, "aicli-auth:", err)
	return exitFail
}

func dispatch(ctx context.Context, args []string, in io.Reader, stdout, stderr io.Writer, d deps) error {
	fs := flag.NewFlagSet("aicli-auth", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	storeDir := fs.String("store", "", "account store directory")
	models := fs.String("models", d.getenv("AICLI_MODEL_CACHE"), "directory of the model lists")
	if err := fs.Parse(args); err != nil {
		return usagef("%v", err)
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return usagef("missing command (login, add-key, import-dir, list, check, enable, disable, clear-cooldown, remove, encrypt)")
	}
	cmd, cmdArgs := rest[0], rest[1:]

	dir := *storeDir
	if dir == "" {
		dir = d.getenv("AICLI_ACCOUNT_STORE")
	}
	if dir == "" {
		home, err := d.home()
		if err != nil {
			return usagef("find HOME for the default store: %v", err)
		}
		dir = filepath.Join(home, ".aicli", "v2", "accounts")
	}
	if !filepath.IsAbs(dir) {
		return usagef("the store directory must be an absolute path")
	}
	if *models != "" && !filepath.IsAbs(*models) {
		return usagef("the directory of the model lists must be an absolute path")
	}

	c := &cmdEnv{ctx: ctx, in: in, out: stdout, errOut: stderr, d: d, dir: dir, models: *models}
	switch cmd {
	case "login":
		return c.login(cmdArgs)
	case "add-key":
		return c.addKey(cmdArgs)
	case "import-dir":
		return c.importDir(cmdArgs)
	case "list":
		return c.list(cmdArgs)
	case "check":
		return c.check(cmdArgs)
	case "enable":
		return c.setDisabled(cmdArgs, false)
	case "disable":
		return c.setDisabled(cmdArgs, true)
	case "clear-cooldown":
		return c.clearCooldown(cmdArgs)
	case "remove":
		return c.remove(cmdArgs)
	case "set":
		return c.set(cmdArgs)
	case "encrypt":
		return c.encrypt(cmdArgs)
	}
	return usagef("unknown command %q", cmd)
}

// cmdEnv is what one command runs with.
type cmdEnv struct {
	ctx         context.Context
	in          io.Reader
	out, errOut io.Writer
	d           deps
	dir, models string
	store       account.Store
}

// open opens the store on first use, so a usage error never creates the directory.
func (c *cmdEnv) open() (account.Store, error) {
	if c.store != nil {
		return c.store, nil
	}
	s, err := c.d.openStore(c.dir)
	if err != nil {
		return nil, fmt.Errorf("open the account store: %w", err)
	}
	if c.models != "" {
		cache, err := modelstore.New(c.models)
		if err != nil {
			return nil, err
		}
		// Nothing here asks a CLI, so the runner needs no runtime.
		svc, err := discovery.New(discovery.Config{Accounts: s, Cache: cache, Runner: &run.Runner{}})
		if err != nil {
			return nil, err
		}
		s = svc.Watch(s)
	}
	c.store = s
	return s, nil
}

// newFlags returns a flag set whose parse errors are usage errors.
func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return usagef("%s: %v", fs.Name(), err)
	}
	if fs.NArg() > 0 {
		return usagef("%s: unexpected argument %q", fs.Name(), fs.Arg(0))
	}
	return nil
}
