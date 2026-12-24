package toolchain

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/baby-hero-404/aicli/sandbox"
)

// Errors.
var (
	ErrUnknownTool  = errors.New("toolchain: unknown tool")
	ErrInvalidName  = errors.New("toolchain: invalid version")
	ErrNotInstalled = errors.New("toolchain: version not installed")
	ErrInUse        = errors.New("toolchain: version is current")
	ErrInvalidSpec  = errors.New("toolchain: invalid tool spec")
)

// ContainerRoot is where tools are mounted inside the sandbox: <ContainerRoot>/<tool>.
const ContainerRoot = sandbox.ToolsContainerRoot

// ProfileTarget is where the PATH script is mounted, so login shells (bash -l resets PATH from
// /etc/profile) still find the tools.
const ProfileTarget = sandbox.ToolsProfileTarget

// Latest asks Install for the newest released version.
const Latest = "latest"

var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)

// ToolSpec describes how one CLI is installed and run. The built-in specs live with the CLI
// adapters (package cli/builtin); a caller can supply its own.
type ToolSpec struct {
	// Name is the tool's directory name and the key used in pins and Store methods.
	Name string
	// Binary is the executable under bin/.
	Binary string
	// NPMPackage is set for CLIs installed from npm.
	NPMPackage string
	// Postinstall is a script inside the npm package to run after a scripts-disabled install.
	// It is the only install-time code that runs, so it must be a clean relative path inside the
	// package. claude-code's install.cjs, for example, links the platform binary (from an
	// integrity-checked optional dependency) over its placeholder, with no network access.
	Postinstall string
	// Manifest is set, instead of NPMPackage, for a CLI that its vendor publishes as an archive.
	Manifest Manifest
	// Env turns the CLI's own auto-update off. The mount is read-only anyway; this avoids
	// wasted attempts and noise.
	Env map[string]string
}

// Manifest says where a CLI that is not on npm comes from. The vendor's release manifest is a JSON object
// with the strings version, url and sha512 of the newest release; url leads to a .tar.gz. A Manifest is
// data only: how it is fetched and checked is up to the Installer.
type Manifest struct {
	// URL is the address of the release manifest. "{arch}" in it becomes amd64 or arm64.
	URL string
	// DownloadPrefix is the only place an archive may come from, whatever the manifest says. It ends
	// with "/".
	DownloadPrefix string
	// File is the program's name at the top of the archive; it is installed as ToolSpec.Binary.
	File string
}

func (m Manifest) validate() error {
	for _, raw := range []string{m.URL, m.DownloadPrefix} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(u.Path, "..") {
			return fmt.Errorf("manifest address %q must be a plain https URL", raw)
		}
	}
	if !strings.HasSuffix(m.DownloadPrefix, "/") {
		return fmt.Errorf("download address %q must end with a slash", m.DownloadPrefix)
	}
	if !fileNamePattern.MatchString(m.File) {
		return fmt.Errorf("archive file %q must be a bare file name", m.File)
	}
	return nil
}

var (
	fileNamePattern = regexp.MustCompile(`^[0-9A-Za-z_][0-9A-Za-z._-]*$`)
	npmNamePattern  = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)
	toolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// Validate reports why a spec cannot be installed safely, or nil. Every install runs inside a
// container with npm --ignore-scripts; Postinstall is the only script, and it must stay inside
// the installed package.
func (t ToolSpec) Validate() error {
	if !toolNamePattern.MatchString(t.Name) {
		return fmt.Errorf("%w: invalid tool name %q", ErrInvalidSpec, t.Name)
	}
	if t.Binary == "" || strings.ContainsAny(t.Binary, "/\\ \t\n") {
		return fmt.Errorf("%w: %s: binary %q must be a bare file name", ErrInvalidSpec, t.Name, t.Binary)
	}
	hasManifest := t.Manifest != Manifest{}
	if t.NPMPackage == "" && !hasManifest {
		return fmt.Errorf("%w: %s: needs an NPMPackage or a Manifest", ErrInvalidSpec, t.Name)
	}
	if t.NPMPackage != "" && hasManifest {
		return fmt.Errorf("%w: %s: NPMPackage and Manifest are exclusive", ErrInvalidSpec, t.Name)
	}
	if hasManifest {
		if err := t.Manifest.validate(); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidSpec, t.Name, err)
		}
	}
	if t.NPMPackage != "" && !npmNamePattern.MatchString(t.NPMPackage) {
		return fmt.Errorf("%w: %s: %q is not a valid npm package name", ErrInvalidSpec, t.Name, t.NPMPackage)
	}
	if t.Postinstall != "" {
		clean := path.Clean(t.Postinstall)
		if t.NPMPackage == "" || path.IsAbs(t.Postinstall) || clean != t.Postinstall || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("%w: %s: postinstall %q must be a clean relative path inside the npm package", ErrInvalidSpec, t.Name, t.Postinstall)
		}
	}
	return nil
}

func (s *Store) lookup(name string) (ToolSpec, error) {
	if t, ok := s.tools[name]; ok {
		return t, nil
	}
	return ToolSpec{}, fmt.Errorf("%w: %q (supported: %v)", ErrUnknownTool, name, s.Tools())
}

// Tools lists the tool names this store manages, sorted.
func (s *Store) Tools() []string {
	names := make([]string, 0, len(s.tools))
	for n := range s.tools {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func checkVersion(v string) error {
	if !versionPattern.MatchString(v) || v == Latest || v == "current" {
		return fmt.Errorf("%w: %q", ErrInvalidName, v)
	}
	return nil
}

// containerDir is where a tool is mounted in the sandbox.
func containerDir(name string) string { return ContainerRoot + "/" + name }

// binDirs returns the PATH entries for the given tools, in a stable order.
func binDirs(names []string) []string {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	out := make([]string, len(sorted))
	for i, n := range sorted {
		out[i] = containerDir(n) + "/bin"
	}
	return out
}
