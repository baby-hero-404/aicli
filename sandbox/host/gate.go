//go:build linux || darwin

package host

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/sandbox"
)

// versionProbeTimeout bounds the host's own `--version` run of a CLI it is asked to trust.
const versionProbeTimeout = 15 * time.Second

// versionToken is the first x.y.z in a --version output, the same rule as cli.FirstVersion.
var versionToken = regexp.MustCompile(`\d+\.\d+\.\d+`)

// gateBinary is the second half of the tool guardrail. Without Config.AllowTools a NoTools
// profile runs only when its registry entry pins a CLI version, the request starts that CLI
// directly (no shell that could resolve another binary), and the binary found on Config.PATH
// reports exactly that version. The profile's tool lockdown was proven for one release; an
// unpinned or different binary may expose tools the flags no longer remove.
//
// The check runs the binary's own --version, cached by the file's identity, so an upgrade in
// place is noticed. It is not a defence against another process of the same user replacing the
// file between this check and the run: the path is looked up again when the run starts. A run aicli starts for that very check (InternalProbe) is let through.
func (r *Runtime) gateBinary(ctx context.Context, req sandbox.CommandRequest) error {
	p, ok := profileset.Lookup(req.Profile)
	return r.gateBinaryProfile(ctx, req, p, ok)
}

func (r *Runtime) gateBinaryProfile(ctx context.Context, req sandbox.CommandRequest, p profile.Profile, ok bool) error {
	if r.cfg.AllowTools {
		return nil
	}
	if !ok || !p.NoTools {
		return fmt.Errorf("%w: profile %q (set Config.AllowTools to run it unconfined)", ErrToolsNotAllowed, req.Profile)
	}
	if p.PinnedVersion == "" {
		return fmt.Errorf("%w: profile %q has no pinned CLI version, so no release is known to be tool-free", ErrToolsNotAllowed, req.Profile)
	}
	if len(req.Command) == 0 || req.Command[0] != p.Command {
		return fmt.Errorf("%w: profile %q must start %q directly, not through a shell", ErrToolsNotAllowed, req.Profile, p.Command)
	}
	if req.InternalProbe {
		if slices.Equal(req.Command, []string{p.Command, "--version"}) {
			return nil
		}
		return fmt.Errorf("%w: an internal probe may only ask for the version", ErrToolsNotAllowed)
	}
	path, err := lookPath(p.Command, r.cfg.PATH)
	if err != nil {
		return err
	}
	got, err := r.binaryVersion(ctx, path)
	if err != nil {
		return fmt.Errorf("%w: cannot verify %s: %v", ErrToolsNotAllowed, path, err)
	}
	if got != p.PinnedVersion {
		return fmt.Errorf("%w: %s reports version %q, profile %q is pinned to %q", ErrToolsNotAllowed, path, got, req.Profile, p.PinnedVersion)
	}
	return nil
}

// fileIdentity names one state of the file at path: where it is, how big, and when it changed.
func fileIdentity(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("host:%s:%d:%d", path, info.Size(), info.ModTime().UnixNano()), nil
}

// BinaryIdentity implements sandbox.BinaryResolver.
func (r *Runtime) BinaryIdentity(_ context.Context, _ sandbox.CommandRequest, command string) (string, error) {
	path, err := lookPath(command, r.cfg.PATH)
	if err != nil {
		return "", err
	}
	return fileIdentity(path)
}

// binaryVersion returns the version path reports, running `path --version` at most once per
// state of the file.
func (r *Runtime) binaryVersion(ctx context.Context, path string) (string, error) {
	id, err := fileIdentity(path)
	if err != nil {
		return "", err
	}
	r.verMu.Lock()
	v, ok := r.verified[id]
	r.verMu.Unlock()
	if ok {
		return v, nil
	}
	dir, err := os.MkdirTemp("", "aicli-version-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + r.cfg.PATH, "HOME=" + dir, "TMPDIR=" + dir, "LANG=C.UTF-8", "CI=1"}
	cmd.SysProcAttr = procAttr()
	cmd.WaitDelay = waitDelay
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	out, _ := io.ReadAll(io.LimitReader(pipe, 64<<10))
	if err := cmd.Wait(); err != nil {
		return "", fmt.Errorf("%s --version failed: %w", path, err)
	}
	m := versionToken.Find(out)
	if m == nil {
		return "", fmt.Errorf("no version in the --version output")
	}
	v = string(m)
	r.verMu.Lock()
	r.verified[id] = v
	r.verMu.Unlock()
	return v, nil
}
