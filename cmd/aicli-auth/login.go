package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
)

// accountFlags are the flags every command that creates an account takes.
type accountFlags struct {
	profileRef, id string
	replace        bool
	priority       int
	models         string
	maxConcurrent  int
	owner, scope   string
	groups, label  string
	fs             *flag.FlagSet
	explicit       map[string]bool
}

func (a *accountFlags) register(fs *flag.FlagSet) {
	a.fs = fs
	fs.StringVar(&a.profileRef, "profile", "", "profile ref, e.g. openai_codex (required)")
	fs.StringVar(&a.id, "id", "", "account ID: letters, digits, '.', '_' and '-' (required)")
	fs.BoolVar(&a.replace, "replace", false, "replace an existing account of this ID (clears its quarantine)")
	fs.IntVar(&a.priority, "priority", 0, "lower is used first")
	fs.StringVar(&a.models, "models", "", "comma-separated models this account may serve (default: any)")
	fs.IntVar(&a.maxConcurrent, "max-concurrent", 0, "simultaneous leases for an API-key account (0: unlimited); login files always allow 1")
	registerAccess(fs, &a.owner, &a.scope, &a.groups, &a.label)
}

// registerAccess registers the access and display flags.
func registerAccess(fs *flag.FlagSet, owner, scope, groups, label *string) {
	fs.StringVar(owner, "owner", "", "user ID of the owner (required with --scope private)")
	fs.StringVar(scope, "scope", "", "who may use the account: private, group or global (default global)")
	fs.StringVar(groups, "groups", "", "comma-separated groups of a group account")
	fs.StringVar(label, "label", "", "display name")
}

// splitList returns the non-empty, trimmed items of a comma-separated list.
func splitList(raw string) []string {
	var out []string
	for _, m := range strings.Split(raw, ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

// checkAccess reports invalid access settings as a usage error, before any login is asked for.
func checkAccess(acc account.Account) error {
	if _, err := account.ValidateForPut(acc, nil, account.PutUpdate, false); err != nil {
		return usagef("%v", err)
	}
	return nil
}

// resolve checks the common flags and returns the profile and the account to store.
func (a *accountFlags) resolve() (profile.Profile, account.Account, error) {
	a.explicit = map[string]bool{}
	a.fs.Visit(func(f *flag.Flag) { a.explicit[f.Name] = true })
	if a.profileRef == "" || a.id == "" {
		return profile.Profile{}, account.Account{}, usagef("--profile and --id are required")
	}
	p, ok := profileset.Lookup(a.profileRef)
	if !ok {
		return p, account.Account{}, usagef("unknown profile %q", a.profileRef)
	}
	if p.CredentialProvider == "" {
		return p, account.Account{}, usagef("profile %q has no credential provider", a.profileRef)
	}
	if !account.ValidID(a.id) {
		return p, account.Account{}, usagef("invalid account ID %q", a.id)
	}
	acc := account.Account{
		ID: a.id, Provider: p.CredentialProvider, Profile: a.profileRef,
		Priority: a.priority, Models: splitList(a.models), MaxConcurrent: a.maxConcurrent,
		Owner: a.owner, Scope: account.Scope(a.scope), Groups: splitList(a.groups), Label: a.label,
	}
	return p, acc, checkAccess(acc)
}

// exists reports whether the account is already stored, and refuses a create over an existing
// account (or a replace of a missing one) before any login is asked for.
func (c *cmdEnv) checkTarget(s account.Store, id string, replace bool) error {
	_, _, err := s.Get(c.ctx, id)
	switch {
	case err == nil && !replace:
		return usagef("account %q exists; pass --replace to replace its login", id)
	case errors.Is(err, account.ErrNotFound) && replace:
		return usagef("account %q does not exist; drop --replace to create it", id)
	case err != nil && !errors.Is(err, account.ErrNotFound):
		// A corrupt record is repaired by --replace; anything else is a failure.
		if !(replace && strings.Contains(err.Error(), "corrupt")) {
			return err
		}
	}
	return nil
}

// store puts the account with creds.
func (c *cmdEnv) put(s account.Store, acc account.Account, creds account.Credentials, af *accountFlags) error {
	mode := account.PutCreate
	if af.replace {
		mode = account.PutReplace
		if cur, _, err := s.Get(c.ctx, acc.ID); err == nil {
			acc.CooldownUntil, acc.ModelCooldowns, acc.GroupCooldowns, acc.Disabled = cur.CooldownUntil, cur.ModelCooldowns, cur.GroupCooldowns, cur.Disabled
			// A setting the command line did not name keeps its stored value.
			if !af.explicit["priority"] {
				acc.Priority = cur.Priority
			}
			if !af.explicit["models"] {
				acc.Models = cur.Models
			}
			if !af.explicit["max-concurrent"] {
				acc.MaxConcurrent = cur.MaxConcurrent
			}
			if !af.explicit["owner"] {
				acc.Owner = cur.Owner
			}
			if !af.explicit["scope"] && !af.explicit["groups"] {
				acc.Scope, acc.Groups = cur.Scope, cur.Groups
			}
			if !af.explicit["label"] {
				acc.Label = cur.Label
			}
		}
	}
	if _, err := s.Put(c.ctx, acc, &creds, mode); err != nil {
		return fmt.Errorf("store the account: %w", err)
	}
	fmt.Fprintf(c.out, "stored account %s (%s, %s)\n", acc.ID, acc.Provider, acc.Profile)
	return nil
}

func (c *cmdEnv) login(args []string) error {
	var af accountFlags
	fs := newFlags("login")
	af.register(fs)
	if err := parse(fs, args); err != nil {
		return err
	}
	p, acc, err := af.resolve()
	if err != nil {
		return err
	}
	if len(p.LoginCommand) == 0 || len(p.CredentialFiles) == 0 {
		return usagef("profile %q has no login aicli can drive here; use import-dir or add-key", af.profileRef)
	}
	s, err := c.open()
	if err != nil {
		return err
	}
	if err := c.checkTarget(s, af.id, af.replace); err != nil {
		return err
	}

	// The login happens in a HOME of its own, so neither the invoking user's logins nor
	// settings are read or changed; it is removed on every way out.
	home, err := os.MkdirTemp("", "aicli-auth-home-")
	if err != nil {
		return fmt.Errorf("create the temporary HOME: %w", err)
	}
	defer os.RemoveAll(home)
	if err := os.Chmod(home, 0o700); err != nil {
		return fmt.Errorf("secure the temporary HOME: %w", err)
	}
	if err := c.d.runLogin(c.ctx, p.LoginCommand, home, loginEnv(home, p, c.d.getenv), c.in, c.out, c.errOut); err != nil {
		return fmt.Errorf("the login command failed: %w", err)
	}
	files, err := p.ReadCredentials(home)
	if err != nil {
		return fmt.Errorf("the login left no usable login files: %w", err)
	}
	return c.put(s, acc, account.Credentials{Files: files}, &af)
}

// loginEnv is the whole environment of the login command: no credential of the invoking
// process reaches it.
func loginEnv(home string, p profile.Profile, getenv func(string) string) []string {
	env := []string{"HOME=" + home}
	for _, k := range []string{"PATH", "TERM", "LANG", "LC_ALL", "TZ", "BROWSER", "DISPLAY"} {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range p.Env(home) {
		env = append(env, k+"="+v)
	}
	slices.Sort(env)
	return env
}

// execLogin runs argv on the host with exactly env, attached to the terminal.
func execLogin(ctx context.Context, argv []string, home string, env []string, in io.Reader, out, errOut io.Writer) error {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("%s is not installed on this machine (not on PATH)", argv[0])
	}
	cmd := exec.CommandContext(ctx, path, argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = home, env, in, out, errOut
	return cmd.Run()
}

func (c *cmdEnv) addKey(args []string) error {
	var af accountFlags
	fs := newFlags("add-key")
	af.register(fs)
	envName := fs.String("env-name", "", "credential variable to store the key as (default: the profile's first)")
	if err := parse(fs, args); err != nil {
		return err
	}
	p, acc, err := af.resolve()
	if err != nil {
		return err
	}
	name := *envName
	switch {
	case len(p.CredentialEnv) == 0:
		return usagef("profile %q takes no API key", af.profileRef)
	case name == "":
		name = p.CredentialEnv[0]
	case !slices.Contains(p.CredentialEnv, name):
		return usagef("%s is not a credential variable of profile %q (%s)", name, af.profileRef, strings.Join(p.CredentialEnv, ", "))
	}
	if c.d.isTerminal(c.in) {
		return usagef("pipe the key on standard input (for example: printf %%s \"$KEY\" | aicli-auth add-key ...); it is never taken from an argument")
	}
	raw, err := io.ReadAll(io.LimitReader(c.in, 4097))
	if err != nil {
		return fmt.Errorf("read the key: %w", err)
	}
	key := strings.TrimSpace(string(raw))
	switch {
	case key == "":
		return usagef("the key on standard input is empty")
	case len(key) > 4096:
		return usagef("the key is longer than 4096 bytes")
	case strings.ContainsAny(key, "\r\n\x00"):
		return usagef("the key spans several lines")
	}
	s, err := c.open()
	if err != nil {
		return err
	}
	if err := c.checkTarget(s, af.id, af.replace); err != nil {
		return err
	}
	return c.put(s, acc, account.Credentials{Env: map[string]string{name: key}}, &af)
}

func (c *cmdEnv) importDir(args []string) error {
	var af accountFlags
	fs := newFlags("import-dir")
	af.register(fs)
	dir := fs.String("dir", "", "absolute directory holding the login files, laid out as under a HOME (required)")
	if err := parse(fs, args); err != nil {
		return err
	}
	p, acc, err := af.resolve()
	if err != nil {
		return err
	}
	if len(p.CredentialFiles) == 0 {
		return usagef("profile %q has no login files to import; use add-key", af.profileRef)
	}
	if *dir == "" || !filepath.IsAbs(*dir) {
		return usagef("--dir must be an absolute path")
	}
	files, err := p.ReadCredentials(*dir)
	if err != nil {
		return usagef("%v", err)
	}
	s, err := c.open()
	if err != nil {
		return err
	}
	if err := c.checkTarget(s, af.id, af.replace); err != nil {
		return err
	}
	return c.put(s, acc, account.Credentials{Files: files}, &af)
}

func newTaskID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "aicli-auth-" + hex.EncodeToString(b[:])
}
