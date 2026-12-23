package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	runner "github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/notoolstest"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/toolchain"
)

// errUsage marks an error in how the command was invoked (exit status 2).
var errUsage = errors.New("usage")

// errVerifyFailed is returned when the profile leaks (exit status 1).
var errVerifyFailed = errors.New("the profile is not proven tool-free")

// names is a repeatable string flag.
type names []string

func (n *names) String() string     { return strings.Join(*n, ",") }
func (n *names) Set(v string) error { *n = append(*n, v); return nil }

// verifyNoTools runs the notoolstest canary checks against a *_notools profile. Login: at most
// one of --auth-dir (a directory holding the profile's login files under their HOME-relative
// paths, read once and never changed) or --pass-env (the profile's credential variables, taken
// from this process's environment); neither means the run has no login, which most CLIs refuse.
func verifyNoTools(ctx context.Context, args []string, out io.Writer, newRuntime func() (sandbox.Runtime, error), store *toolchain.Store) error {
	fs := flag.NewFlagSet("verify-notools", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	ref := fs.String("profile", "", "profile ref, e.g. openai_codex_notools (required)")
	rtName := fs.String("runtime", "docker", "docker (default) or host; host runs the CLI unconfined with this user's rights")
	authDir := fs.String("auth-dir", "", "absolute directory holding the profile's login files")
	image := fs.String("image", "", "container image (default: the runtime's default)")
	var passEnv names
	fs.Var(&passEnv, "pass-env", "pass this environment variable of the profile's CredentialEnv from the current environment (repeatable)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	p, ok := profileset.Lookup(*ref)
	switch {
	case *ref == "":
		return fmt.Errorf("%w: --profile is required", errUsage)
	case !ok:
		return fmt.Errorf("%w: unknown profile %q", errUsage, *ref)
	case !strings.HasSuffix(*ref, "_notools"):
		return fmt.Errorf("%w: %q is not a *_notools profile", errUsage, *ref)
	case *authDir != "" && len(passEnv) > 0:
		return fmt.Errorf("%w: --auth-dir and --pass-env are mutually exclusive", errUsage)
	case *authDir != "" && !filepath.IsAbs(*authDir):
		return fmt.Errorf("%w: --auth-dir must be an absolute path", errUsage)
	case *rtName != "docker" && *rtName != "host":
		return fmt.Errorf("%w: --runtime must be docker or host", errUsage)
	}

	opts := notoolstest.Options{Profile: *ref, Image: *image}
	if *authDir != "" {
		files, err := readLoginDir(*authDir, p)
		if err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		opts.CredentialFiles = files
	}
	if len(passEnv) > 0 {
		opts.CredentialEnv = map[string]string{}
		for _, name := range passEnv {
			if !slices.Contains(p.CredentialEnv, name) {
				return fmt.Errorf("%w: %s is not a credential variable of profile %s", errUsage, name, *ref)
			}
			v, set := os.LookupEnv(name)
			if !set || v == "" {
				return fmt.Errorf("%w: environment variable %s is not set", errUsage, name)
			}
			opts.CredentialEnv[name] = v
		}
	}

	var rt sandbox.Runtime
	var err error
	if *rtName == "host" {
		rt, err = newHostRuntime()
	} else if rt, err = newRuntime(); err == nil {
		rt = toolchain.Wrap(rt, store)
	}
	if err != nil {
		return err
	}
	opts.Runner = &runner.Runner{Runtime: rt}
	rep, err := notoolstest.Verify(ctx, opts)
	if err != nil {
		return err
	}
	for _, c := range rep.Checks {
		status := "ok  "
		if !c.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(out, "%s %s: %s\n", status, c.Name, c.Detail)
	}
	if !rep.Passed {
		return fmt.Errorf("%w: %s", errVerifyFailed, *ref)
	}
	fmt.Fprintf(out, "%s passed: one binary version, one machine; repeat after every CLI upgrade\n", *ref)
	return nil
}

// readLoginDir reads the profile's login files from dir, regular files only.
func readLoginDir(dir string, p profile.Profile) (map[string]string, error) {
	files := map[string]string{}
	for _, rel := range p.CredentialFiles {
		path := p.CredentialPath(dir, rel)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, fmt.Errorf("--auth-dir entry %q is not a readable regular file", rel)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		files[rel] = string(b)
	}
	if len(files) == 0 {
		return nil, errors.New("--auth-dir holds none of the profile's login files")
	}
	return files, nil
}
