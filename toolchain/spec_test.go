package toolchain

import (
	"errors"
	"slices"
	"testing"
)

func TestToolSpec_Validate(t *testing.T) {
	ok := ToolSpec{Name: "mycli", Binary: "mycli", NPMPackage: "@scope/my-cli", Postinstall: "scripts/link.cjs"}
	manifest := Manifest{URL: "https://releases.example/linux_{arch}.json", DownloadPrefix: "https://files.example/mycli/", File: "mycli-bin"}
	tests := []struct {
		name   string
		mutate func(*ToolSpec)
		bad    bool
	}{
		{"valid", func(*ToolSpec) {}, false},
		{"manifest install", func(s *ToolSpec) { s.NPMPackage, s.Postinstall, s.Manifest = "", "", manifest }, false},
		{"empty name", func(s *ToolSpec) { s.Name = "" }, true},
		{"name with a path", func(s *ToolSpec) { s.Name = "../x" }, true},
		{"binary with a path", func(s *ToolSpec) { s.Binary = "bin/mycli" }, true},
		{"no install method", func(s *ToolSpec) { s.NPMPackage, s.Postinstall = "", "" }, true},
		{"both install methods", func(s *ToolSpec) { s.Manifest = manifest }, true},
		{"npm name with a shell character", func(s *ToolSpec) { s.NPMPackage = "x;rm -rf /" }, true},
		{"npm name with a url", func(s *ToolSpec) { s.NPMPackage = "https://evil/x.tgz" }, true},
		{"absolute postinstall", func(s *ToolSpec) { s.Postinstall = "/etc/passwd" }, true},
		{"postinstall escaping the package", func(s *ToolSpec) { s.Postinstall = "../x.cjs" }, true},
		{"postinstall that needs cleaning", func(s *ToolSpec) { s.Postinstall = "a/../b.cjs" }, true},
		{"postinstall without npm", func(s *ToolSpec) { s.NPMPackage, s.Manifest = "", manifest }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := ok
			tt.mutate(&spec)
			err := spec.Validate()
			if tt.bad != (err != nil) {
				t.Fatalf("Validate = %v, want error = %v", err, tt.bad)
			}
			if tt.bad && !errors.Is(err, ErrInvalidSpec) {
				t.Errorf("err = %v, want ErrInvalidSpec", err)
			}
		})
	}
}

func TestToolSpec_ValidateManifest(t *testing.T) {
	ok := Manifest{URL: "https://releases.example/linux_{arch}.json", DownloadPrefix: "https://files.example/mycli/", File: "mycli-bin"}
	tests := []struct {
		name   string
		mutate func(*Manifest)
		bad    bool
	}{
		{"valid", func(*Manifest) {}, false},
		{"one manifest for all architectures", func(m *Manifest) { m.URL = "https://releases.example/latest.json" }, false},
		{"no manifest address", func(m *Manifest) { m.URL = "" }, true},
		{"manifest without https", func(m *Manifest) { m.URL = "http://releases.example/x.json" }, true},
		{"manifest without a host", func(m *Manifest) { m.URL = "https:///x.json" }, true},
		{"no download address", func(m *Manifest) { m.DownloadPrefix = "" }, true},
		{"download without https", func(m *Manifest) { m.DownloadPrefix = "http://files.example/" }, true},
		{"download address that another host can start with", func(m *Manifest) { m.DownloadPrefix = "https://files.example" }, true},
		{"download address that leaves its directory", func(m *Manifest) { m.DownloadPrefix = "https://files.example/a/../" }, true},
		{"no file", func(m *Manifest) { m.File = "" }, true},
		{"file with a path", func(m *Manifest) { m.File = "../mycli" }, true},
		{"file that is a directory", func(m *Manifest) { m.File = ".." }, true},
		{"file that reads as an option", func(m *Manifest) { m.File = "--to-command=sh" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := ok
			tt.mutate(&m)
			err := ToolSpec{Name: "mycli", Binary: "mycli", Manifest: m}.Validate()
			if tt.bad != (err != nil) || (tt.bad && !errors.Is(err, ErrInvalidSpec)) {
				t.Errorf("Validate = %v, want error = %v", err, tt.bad)
			}
		})
	}
}

func TestOpen_RejectsBadOrDuplicateSpecs(t *testing.T) {
	if _, err := Open(t.TempDir(), ToolSpec{Name: "x", Binary: "x", NPMPackage: "x;y"}); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("invalid spec: %v", err)
	}
	good := ToolSpec{Name: "x", Binary: "x", NPMPackage: "x"}
	if _, err := Open(t.TempDir(), good, good); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("duplicate spec: %v", err)
	}
}

func TestStore_ToolsAreTheOnesItWasGiven(t *testing.T) {
	s, err := Open(t.TempDir(), ToolSpec{Name: "zeta", Binary: "z", NPMPackage: "z"}, ToolSpec{Name: "alpha", Binary: "a", NPMPackage: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Tools(); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Errorf("Tools = %v", got)
	}
	if _, err := s.Versions("claude"); !errors.Is(err, ErrUnknownTool) {
		t.Errorf("a tool nobody registered: %v", err)
	}
	empty, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Tools()) != 0 {
		t.Errorf("a store opened without specs manages %v", empty.Tools())
	}
}
