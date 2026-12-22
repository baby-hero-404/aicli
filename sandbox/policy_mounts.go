package sandbox

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/cli/profileset"
)

// ProtectedEnvName reports whether name is an environment variable a caller must not set on a
// run: the ones that decide where a CLI keeps its state, which shell startup file or dynamic
// linker library it loads, or who it is. stateEnv is the profile's StateEnv (CLI-specific
// variables that point the CLI at its state directories). The list is one place for every
// entry point (run.Runner, aicli-run --env, ValidateRequest for CredentialEnv).
func ProtectedEnvName(name string, stateEnv map[string]string) bool {
	switch name {
	case "HOME", "PATH", "USER", "TMPDIR", "PWD", "BASH_ENV", "ENV", "CODEX_HOME", "SHELL", "IFS":
		return true
	}
	if _, ok := stateEnv[name]; ok {
		return true
	}
	return strings.HasPrefix(name, "AICLI_") || strings.HasPrefix(name, "LD_")
}

// toolsNamespace reports whether container path p belongs to the host-installed tools mounted
// by package toolchain.
func toolsNamespace(p string) bool {
	return p == ToolsProfileTarget || p == ToolsContainerRoot || strings.HasPrefix(p, ToolsContainerRoot+"/")
}

// reservedTargets are container paths no caller mount may equal, cover or sit inside: the
// workspace, the state directory, the logs directory, and "/" itself.
func reservedTargets() []string {
	return []string{"/", WorkspaceDir, StateDir, LogsContainerDir}
}

// overlaps reports whether container paths a and b are equal or one lies inside the other.
func overlaps(a, b string) bool {
	if a == b {
		return true
	}
	if a == "/" || b == "/" {
		return false // "/" is only reserved for exact matches; every path is inside it
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// validateTargets rejects mount targets that would shadow what the runtime itself provides:
// a target that equals, covers or sits inside a reserved path (see reservedTargets), covers
// the sandbox HOME (a target inside HOME is the normal case), lies in the toolchain namespace
// unless it is a read-only mount (which is how toolchain mounts its tools), or repeats another
// mount's target.
func validateTargets(req CommandRequest) error {
	seen := map[string]string{}
	add := func(kind, target string, toolsOK bool) error {
		if target == "/" {
			return fmt.Errorf("sandbox: %s target %q is the container root", kind, target)
		}
		for _, r := range reservedTargets() {
			if r != "/" && overlaps(target, r) {
				return fmt.Errorf("sandbox: %s target %q overlaps the reserved path %q", kind, target, r)
			}
		}
		if target == HomeDir || strings.HasPrefix(HomeDir, target+"/") {
			return fmt.Errorf("sandbox: %s target %q would replace the sandbox HOME %q", kind, target, HomeDir)
		}
		if !toolsOK && (toolsNamespace(target) || strings.HasPrefix(ToolsContainerRoot, target+"/")) {
			return fmt.Errorf("sandbox: %s target %q overlaps the toolchain mounts at %q", kind, target, ToolsContainerRoot)
		}
		if prev, dup := seen[target]; dup {
			return fmt.Errorf("sandbox: %s target %q is also used by a %s", kind, target, prev)
		}
		seen[target] = kind
		return nil
	}
	for target := range req.SessionMounts {
		if err := add("session mount", target, false); err != nil {
			return err
		}
	}
	for target := range req.ReadOnlyMounts {
		if err := add("read-only mount", target, toolsNamespace(target)); err != nil {
			return err
		}
	}
	for target := range req.ExtraCacheMounts {
		if err := add("cache mount", target, false); err != nil {
			return err
		}
	}
	// A credential file may live inside a session mount (it ends up in the session directory),
	// but it must not be, or sit under, any other mount target.
	for target := range req.CredentialFiles {
		for mount, kind := range seen {
			if kind != "session mount" && overlaps(target, mount) {
				return fmt.Errorf("sandbox: credential file target %q overlaps the %s at %q", target, kind, mount)
			}
		}
	}
	return nil
}

// validateState checks the state directory and working directory fields.
func validateState(req CommandRequest) error {
	if req.StateDir != "" && !filepath.IsAbs(req.StateDir) {
		return fmt.Errorf("sandbox: state directory %q must be an absolute host path", req.StateDir)
	}
	if req.StateWritable && req.StateDir == "" {
		return fmt.Errorf("sandbox: StateWritable needs a StateDir")
	}
	if req.WorkDir != "" && (!path.IsAbs(req.WorkDir) || path.Clean(req.WorkDir) != req.WorkDir) {
		return fmt.Errorf("sandbox: work directory %q must be a clean absolute path", req.WorkDir)
	}
	return nil
}

// insideHome reports whether p lies strictly inside the host user's HOME, comparing real
// locations when they can be resolved so that a symlink into HOME is caught too.
func insideHome(p, home string) bool {
	rp, rh := resolveLoose(p), resolveLoose(home)
	rel, err := filepath.Rel(rh, rp)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveLoose resolves symlinks in the longest existing prefix of p.
func resolveLoose(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		} else if !os.IsNotExist(err) {
			return p
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// CheckUserReadOnlyMount validates one caller-supplied read-only mount (aicli-run --ro-mount):
// the host source must be an existing absolute path outside the host user's HOME, and the
// container target a clean absolute path that does not collide with anything the runtime
// provides, including the toolchain mounts. reserved lists further container paths to refuse
// (for example credential targets, session mounts and the sandbox HOME).
func CheckUserReadOnlyMount(host, target string, reserved []string) error {
	if !filepath.IsAbs(host) || filepath.Clean(host) != host {
		return fmt.Errorf("sandbox: --ro-mount source %q must be a clean absolute host path", host)
	}
	if strings.Contains(host, ":") {
		return fmt.Errorf("sandbox: --ro-mount source %q must not contain ':'", host)
	}
	if _, err := os.Stat(host); err != nil {
		return fmt.Errorf("sandbox: --ro-mount source: %w", err)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if coversPath(host, home) || insideHome(host, home) {
			return fmt.Errorf("sandbox policy: --ro-mount source %q is, covers or lies inside the host user's HOME", host)
		}
	}
	if !path.IsAbs(target) || path.Clean(target) != target {
		return fmt.Errorf("sandbox: --ro-mount target %q must be a clean absolute container path", target)
	}
	if target == "/" {
		return fmt.Errorf("sandbox: --ro-mount target %q is the container root", target)
	}
	for _, r := range append(reservedTargets(), HomeDir, ToolsContainerRoot, ToolsProfileTarget) {
		if r != "/" && overlaps(target, r) && !(r == HomeDir && target != HomeDir && strings.HasPrefix(target, HomeDir+"/")) {
			return fmt.Errorf("sandbox: --ro-mount target %q overlaps the reserved path %q", target, r)
		}
	}
	for _, r := range reserved {
		if overlaps(target, r) {
			return fmt.Errorf("sandbox: --ro-mount target %q overlaps %q", target, r)
		}
	}
	return nil
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateCredentialEnv checks CommandRequest.CredentialEnv: a request that carries any must
// name a built-in profile, and each name must be one that profile lists, a valid variable name
// with a non-empty value, unprotected, and not already set through Env, SecretEnv or the
// profile's StateEnv.
func validateCredentialEnv(req CommandRequest) error {
	if len(req.CredentialEnv) == 0 {
		return nil
	}
	ref := req.Profile
	if ref == "" {
		ref = req.CredentialProfile
	}
	p, ok := profileset.Lookup(ref)
	if !ok {
		return fmt.Errorf("sandbox: CredentialEnv needs a known profile, got %q", ref)
	}
	for name, value := range req.CredentialEnv {
		switch {
		case !envNameRe.MatchString(name):
			return fmt.Errorf("sandbox: CredentialEnv name %q is not a valid variable name", name)
		case value == "":
			return fmt.Errorf("sandbox: CredentialEnv %q has an empty value", name)
		case !slices.Contains(p.CredentialEnv, name):
			return fmt.Errorf("sandbox: CredentialEnv %q is not a credential variable of profile %q", name, ref)
		case ProtectedEnvName(name, p.StateEnv):
			return fmt.Errorf("sandbox: CredentialEnv %q is a protected name", name)
		}
		if _, dup := req.Env[name]; dup {
			return fmt.Errorf("sandbox: CredentialEnv %q is also set in Env", name)
		}
		if _, dup := req.SecretEnv[name]; dup {
			return fmt.Errorf("sandbox: CredentialEnv %q is also set in SecretEnv", name)
		}
	}
	return nil
}
