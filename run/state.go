package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/sandbox"
)

// prepareState creates the run's state directory with its context files. The caller calls remove when the
// run is over, also after an error.
//
// The run's own files live outside the workspace, so a repository never sees them and a
// pre-existing directory of the caller's is never touched. The parent is private; the state
// directory itself is world-readable so a container user with another UID can read it.
func (c *call) prepareState(root string) (remove func(), _ error) {
	stateRoot, err := os.MkdirTemp(root, "aicli-state-")
	if err != nil {
		return func() {}, fmt.Errorf("run: create state dir: %w", err)
	}
	remove = func() { _ = os.RemoveAll(stateRoot) }
	c.hostState = filepath.Join(stateRoot, "state")
	if err := os.Mkdir(c.hostState, 0o755); err != nil {
		return remove, fmt.Errorf("run: create state dir: %w", err)
	}
	return remove, writeContext(filepath.Join(c.hostState, "context"), c.req.ContextFiles)
}

// unstageAliases removes the names a CLI may keep an older login under, so that it reads the staged one
// and what is there after the run is the CLI's own.
func (c *call) unstageAliases() error {
	files := c.req.CredentialFiles
	return errors.Join(
		removeStagedLogins(c.req.SessionDir, stagedAliases(c.named.CredentialAliases, files)),
		removeStagedLogins(c.req.SessionDir, stagedAliases(c.named.CredentialMarkers, files)))
}

// sessionLayout returns the mounts and environment that keep the profile's state in place:
// the profile's StateEnv (so the CLI writes only inside its StateDirs) and, when SessionDir is
// set, one mount per StateDir. Explicit Env and SessionMounts entries win.
func sessionLayout(req Request, layout sandbox.Layout, reg *cli.Registry) (map[string]string, map[string]string, error) {
	p, _, known := reg.Lookup(req.Profile)
	if req.SessionDir != "" {
		if !known {
			return nil, nil, fmt.Errorf("%w: SessionDir needs a known profile, got %q", ErrInvalidRequest, req.Profile)
		}
		if !filepath.IsAbs(req.SessionDir) {
			return nil, nil, fmt.Errorf("%w: SessionDir must be an absolute host path", ErrInvalidRequest)
		}
	}

	env := withDefaults(layout.Home, nil)
	if known {
		for k, v := range p.Env(layout.Home) {
			env[k] = v
		}
	}
	var stateEnv map[string]string
	if known {
		stateEnv = p.Env(layout.Home)
	}
	for k, v := range req.Env {
		if sandbox.ProtectedEnvName(k, stateEnv) {
			return nil, nil, fmt.Errorf("%w: environment variable %q is set by aicli and cannot be overridden", ErrInvalidRequest, k)
		}
		env[k] = v
	}
	env["CI"] = "1" // never let a CLI think it may prompt

	var mounts map[string]string
	if req.SessionDir != "" {
		mounts = make(map[string]string, len(p.StateDirs)+len(req.SessionMounts))
		for _, dir := range p.StateDirs {
			host := filepath.Join(req.SessionDir, filepath.FromSlash(dir))
			if err := os.MkdirAll(host, 0o755); err != nil {
				return nil, nil, fmt.Errorf("run: create session state dir: %w", err)
			}
			mounts[layout.Home+"/"+dir] = host
		}
	}
	if len(req.SessionMounts) > 0 && mounts == nil {
		mounts = make(map[string]string, len(req.SessionMounts))
	}
	for k, v := range req.SessionMounts {
		mounts[k] = v
	}
	return mounts, env, nil
}

func writeContext(root string, files map[string]string) error {
	for rel, content := range files {
		target := filepath.Join(root, filepath.FromSlash(rel))
		// Refuse anything resolving outside root rather than trusting the caller's paths.
		if r, err := filepath.Rel(root, target); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: context file path %q escapes the context dir", ErrInvalidRequest, rel)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("run: create context dir for %s: %w", rel, err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return fmt.Errorf("run: write context file %s: %w", rel, err)
		}
	}
	return nil
}

func withDefaults(home string, env map[string]string) map[string]string {
	out := make(map[string]string, len(env)+2)
	for k, v := range env {
		out[k] = v
	}
	out["CI"] = "1"
	if _, ok := out["HOME"]; !ok {
		out["HOME"] = home
	}
	return out
}

// credentialTargets maps HOME-relative credential paths to absolute sandbox paths, dropping
// anything that would resolve outside HOME.
func credentialTargets(home string, files map[string]string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for rel, content := range files {
		clean := filepath.Clean("/" + rel)
		if clean == "/" {
			continue
		}
		out[home+clean] = content
	}
	return out
}

func relativeToHome(home string, files map[string]string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for target, content := range files {
		if rel, ok := strings.CutPrefix(target, home+"/"); ok {
			out[rel] = content
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// refreshedLogin returns the login files the CLI rewrote, keyed relative to home; out may be nil.
func refreshedLogin(home string, out *sandbox.CommandResult) map[string]string {
	if out == nil {
		return nil
	}
	return relativeToHome(home, out.UpdatedCredentialFiles)
}

// heldForLease reports whether the runtime keeps the login files of a run that ended with out and err
// for Reclaim and Discard.
func (r *Runner) heldForLease(req Request, out *sandbox.CommandResult, err error) bool {
	if req.LeaseID == "" || !errors.Is(err, sandbox.ErrNotStopped) && (out == nil || len(out.UpdatedCredentialFiles) == 0) {
		return false
	}
	_, rerr := sandbox.ReclaimerOf(r.Runtime)
	return rerr == nil
}

// stagedAliases returns, by alias, the login files of a run that its CLI may also keep under another
// name. A name the caller staged itself is not an alias.
func stagedAliases(aliases, files map[string]string) map[string]string {
	out := map[string]string{}
	for canonical, alias := range aliases {
		_, staged := files[canonical]
		if _, own := files[alias]; staged && !own {
			out[alias] = canonical
		}
	}
	return out
}

// adoptLoginAliases moves a login the CLI wrote under an alias in the session directory to the name it
// was staged under, where Discard and removeStagedLogins look for it, and adds it to out's updated
// files. The aliases were removed before the run, so one that is there is the CLI's latest login.
// creds holds what was staged, by sandbox path; out may be nil.
func adoptLoginAliases(dir, home string, aliases, creds map[string]string, out *sandbox.CommandResult) (*sandbox.CommandResult, error) {
	if dir == "" || len(aliases) == 0 {
		return out, nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("run: open the session directory to read a refreshed login: %w", err)
	}
	defer root.Close()
	var errs []error
	for alias, canonical := range aliases {
		content, err := takeLogin(root, filepath.FromSlash(alias), filepath.FromSlash(canonical))
		if err != nil {
			errs = append(errs, fmt.Errorf("run: read back the login %s: %w", alias, err))
			continue
		}
		target := home + "/" + canonical
		if content == "" || content == creds[target] {
			continue
		}
		if out == nil {
			out = &sandbox.CommandResult{}
		}
		if out.UpdatedCredentialFiles == nil {
			out.UpdatedCredentialFiles = map[string]string{}
		}
		out.UpdatedCredentialFiles[target] = content
	}
	return out, errors.Join(errs...)
}

// takeLogin returns the content of the regular file from and renames it to the name to. A missing
// file gives ""; an empty one, or one that is not a regular file, is removed and gives "".
func takeLogin(root *os.Root, from, to string) (string, error) {
	info, err := root.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return "", root.Remove(from)
	}
	b, err := root.ReadFile(from)
	if err != nil {
		return "", err
	}
	return string(b), root.Rename(from, to)
}

// removeStagedLogins deletes the login files the runtime staged into the session directory
// (keys of files are relative to the sandbox HOME). os.Root keeps the removal inside dir even if
// the CLI rearranged the state. A missing directory or file is fine.
func removeStagedLogins(dir string, files map[string]string) error {
	if dir == "" || len(files) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("run: open the session directory to remove staged logins: %w", err)
	}
	defer root.Close()
	var errs []error
	for rel := range files {
		if err := root.Remove(filepath.FromSlash(rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("run: remove staged login %s from the session directory: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}
