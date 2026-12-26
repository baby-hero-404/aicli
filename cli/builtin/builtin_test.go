package builtin

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/toolchain"
)

// unknownVersion is a release that nothing can be recorded for.
const unknownVersion = "0.0.1"

// problems returns what an adapter and its profiles get wrong of the rules that hold for every CLI. What
// NewRegistry refuses is not repeated here.
func problems(a cli.Adapter, profiles map[string]profile.Profile) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if v, ok := a.ParseVersion([]byte("some-cli 1.2.3 (build)\n")); !ok || v != "1.2.3" {
		add("version: read %q", v)
	}
	if i, ok := a.(cli.Installer); ok {
		if err := i.Tool().Validate(); err != nil {
			add("installer: %v", err)
		}
	}
	if q, ok := a.(cli.QuotaReader); ok && q.QuotaVerified(unknownVersion) {
		add("quota: verified on an unknown version")
	}
	if l, ok := a.(cli.ModelLister); ok && l.ModelEvidence(unknownVersion).Safe {
		add("models: recorded on an unknown version")
	}
	agents, texts := 0, 0
	for ref, p := range profiles {
		if p.CLI != a.Name() {
			continue
		}
		switch p.Role {
		case profile.RoleAgent:
			agents++
		case profile.RoleText:
			texts++
		}
		if (p.NoTools || p.Role == profile.RoleImage) && p.PinnedVersion == "" {
			add("%s: free of tools without a pinned version", ref)
		}
		if e, ok := a.(cli.Evidencer); ok && e.Evidence(ref, unknownVersion) != (cli.Evidence{}) {
			add("%s: evidence for an unknown version", ref)
		}
		if p.DisplayName == "" {
			add("%s: no display name", ref)
		}
		if len(p.LoginCommand)+len(p.RemoteLoginCommand) > 0 && len(p.SignInHosts) == 0 {
			add("%s: a login command without the hosts of its sign-in page", ref)
		}
		for _, h := range p.SignInHosts {
			if u, err := url.Parse("https://" + h); err != nil || u.Hostname() != h || !strings.Contains(h, ".") || strings.ToLower(h) != h {
				add("%s: %q is not a host name", ref, h)
			}
		}
		for _, f := range p.CredentialFiles {
			if !slices.ContainsFunc(p.StateDirs, func(d string) bool { return strings.HasPrefix(path.Clean(f), path.Clean(d)+"/") }) {
				add("%s: login file %s is outside the state directories", ref, f)
			}
		}
		s, ok := a.(cli.Streamer)
		if !ok || len(p.StreamArgs) == 0 {
			continue
		}
		args, err := s.StreamingArgs(p, p.Args)
		if err != nil {
			add("%s: streaming arguments: %v", ref, err)
			continue
		}
		d, ok := a.(cli.OutputDecoder)
		if !ok || a.OutputFormat(args) != cli.FormatJSONL {
			add("%s: streams, but not as lines that are decoded", ref)
		} else if _, ok := d.Decoder(cli.FormatJSONL); !ok {
			add("%s: no decoder for its stream", ref)
		}
	}
	if agents != 1 || texts > 1 {
		add("profiles: %d for jobs and %d for text, want 1 and at most 1", agents, texts)
	}
	slices.Sort(out)
	return out
}

func TestEveryBuiltinAdapterKeepsTheRules(t *testing.T) {
	for _, a := range Adapters() {
		for _, p := range problems(a, profileset.List()) {
			t.Errorf("%s: %s", a.Name(), p)
		}
	}
}

// broken takes a real adapter and gets one thing wrong at a time.
type broken struct {
	cli.Adapter
	noVersion, evidence, badTool bool
	format                       cli.Format
}

func (b broken) ParseVersion(out []byte) (string, bool) {
	if b.noVersion {
		return "", false
	}
	return cli.FirstVersion(out)
}
func (b broken) Evidence(string, string) cli.Evidence                             { return cli.Evidence{Agent: b.evidence} }
func (b broken) OutputFormat([]string) cli.Format                                 { return b.format }
func (b broken) StreamingArgs(_ profile.Profile, args []string) ([]string, error) { return args, nil }
func (b broken) Tool() toolchain.ToolSpec {
	if b.badTool {
		return toolchain.ToolSpec{Name: "x"}
	}
	return toolchain.ToolSpec{Name: "x", Binary: "x", NPMPackage: "x"}
}

// Guard the guard: each rule fires on an adapter that breaks it.
func TestProblemsAreFound(t *testing.T) {
	base := Adapters()[0]
	name := base.Name()
	job := profile.Profile{CLI: name, Role: profile.RoleAgent, DisplayName: "X"}
	tests := []struct {
		name     string
		adapter  broken
		profiles map[string]profile.Profile
		want     string
	}{
		{"none", broken{}, map[string]profile.Profile{"x": job}, ""},
		{"version", broken{noVersion: true}, map[string]profile.Profile{"x": job}, "version:"},
		{"evidence", broken{evidence: true}, map[string]profile.Profile{"x": job}, "evidence for an unknown version"},
		{"installer", broken{badTool: true}, map[string]profile.Profile{"x": job}, "installer:"},
		{"no profile", broken{}, nil, "profiles: 0 for jobs"},
		{"two job profiles", broken{}, map[string]profile.Profile{"x": job, "y": job}, "profiles: 2 for jobs"},
		{"no pin", broken{}, map[string]profile.Profile{"x": job, "x_notools": {CLI: name, DisplayName: "X", Role: profile.RoleText, NoTools: true}}, "without a pinned version"},
		{"login file", broken{}, map[string]profile.Profile{"x": {CLI: name, Role: profile.RoleAgent, DisplayName: "X", StateDirs: []string{".x"}, CredentialFiles: []string{".xy/login"}}}, "outside the state directories"},
		{"stream", broken{}, map[string]profile.Profile{"x": {CLI: name, Role: profile.RoleAgent, DisplayName: "X", StreamArgs: []string{"--stream"}}}, "not as lines"},
		{"no name", broken{}, map[string]profile.Profile{"x": {CLI: name, Role: profile.RoleAgent}}, "no display name"},
		{"no sign-in host", broken{}, map[string]profile.Profile{"x": {CLI: name, Role: profile.RoleAgent, DisplayName: "X", LoginCommand: []string{"x"}}}, "without the hosts"},
		{"sign-in address", broken{}, map[string]profile.Profile{"x": {CLI: name, Role: profile.RoleAgent, DisplayName: "X", SignInHosts: []string{"x.example/login"}}}, "is not a host name"},
		{"sign-in port", broken{}, map[string]profile.Profile{"x": {CLI: name, Role: profile.RoleAgent, DisplayName: "X", SignInHosts: []string{"x.example:8443"}}}, "is not a host name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.adapter.Adapter = base
			got := strings.Join(problems(tt.adapter, tt.profiles), "\n")
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("problems = %q, want %q", got, tt.want)
			}
		})
	}
}

// The one place that writes the versions out. An upgrade changes the image, the profile's pin, the
// records of cli.Evidencer and this table; other tests read the pin from the profile.
func TestBaseImageHasThePinnedAndRecordedVersions(t *testing.T) {
	rows := map[string]struct{ arg, version string }{
		"claude": {"CLAUDE_CODE_VERSION", "2.1.357"},
		"codex":  {"CODEX_VERSION", "0.180.0"},
		"agy":    {"AGY_VERSION", "1.6.3"},
	}
	dockerfile, err := os.ReadFile("../../docker/base/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range Adapters() {
		row, ok := rows[a.Name()]
		if !ok {
			t.Errorf("%s has no row", a.Name())
			continue
		}
		m := regexp.MustCompile(`(?m)^ARG ` + row.arg + `=(\S+)$`).FindSubmatch(dockerfile)
		if m == nil || string(m[1]) != row.version {
			t.Errorf("%s: the image installs %q, want %s", a.Name(), m, row.version)
		}
		for ref, p := range profileset.List() {
			if p.CLI != a.Name() {
				continue
			}
			if p.PinnedVersion != "" && p.PinnedVersion != row.version {
				t.Errorf("%s is pinned to %s, the image installs %s", ref, p.PinnedVersion, row.version)
			}
			e := a.(cli.Evidencer).Evidence(ref, row.version)
			if p.NoTools && !e.Text || p.Role == profile.RoleAgent && !e.Agent {
				t.Errorf("%s: nothing is recorded on %s", ref, row.version)
			}
		}
	}
}
