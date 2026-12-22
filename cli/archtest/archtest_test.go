package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli/profileset"
)

// The core packages must not name a CLI: every vendor-specific behavior sits behind cli.Adapter.
// A string literal equal to a built-in profile ref, a built-in tool name or the output-format
// flag means a branch on the vendor crept back in.
var coreDirs = []string{"run", "rules", "account", "toolchain", "transport", "profile", "conversation", "sandbox", "capture", "janitor", "model", "discovery", "routing", "internal"}

var toolNames = []string{"agy", "claude", "codex"}

const outputFormatFlag = "--output-format"

func TestCoreNamesNoCLI(t *testing.T) {
	banned := map[string]string{outputFormatFlag: "the output-format flag"}
	for ref := range profileset.List() {
		banned[ref] = "a built-in profile ref"
	}
	for _, n := range toolNames {
		banned[n] = "a built-in tool name"
	}
	checked := 0
	for _, dir := range coreDirs {
		root := filepath.Join("..", "..", dir)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			checked++
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				if why, bad := banned[val]; bad {
					t.Errorf("%s: literal %q is %s; move that behavior into a cli adapter", path, val, why)
				}
				return true
			})
			return nil
		})
		if err != nil && !isMissing(err) {
			t.Fatal(err)
		}
	}
	if checked < 10 {
		t.Fatalf("only %d core files checked; the walk is not reaching them", checked)
	}
}

// Only the packages that assemble the closed set may import a vendor package.
func TestOnlyAssemblyImportsVendors(t *testing.T) {
	const module = "github.com/baby-hero-404/aicli/"
	allowed := []string{"cli/builtin", "cli/profileset", "cli/agy", "cli/claude", "cli/codex"}
	seen := 0
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "web" || d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == "bin") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, imp := range f.Imports {
			target, _ := strconv.Unquote(imp.Path.Value)
			vendor := slices.ContainsFunc(toolNames, func(n string) bool {
				return target == module+"cli/"+n || strings.HasPrefix(target, module+"cli/"+n+"/")
			})
			if !vendor {
				continue
			}
			seen++
			if !slices.ContainsFunc(allowed, func(a string) bool { return rel == a || strings.HasPrefix(rel, a+"/") }) {
				t.Errorf("%s imports %s; go through cli/builtin or cli/profileset", path, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 6 {
		t.Fatalf("only %d vendor imports seen; the walk is not reaching them", seen)
	}
}

func isMissing(err error) bool { return err != nil && strings.Contains(err.Error(), "no such file") }

// Guard the guard: the same check must fire on a file that names a CLI.
func TestGuardDetectsALiteral(t *testing.T) {
	src := "package x\nvar a = \"claude_code\"\nvar b = \"--output-format\"\nvar c = \"fine\"\n"
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var hits []string
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			v, _ := strconv.Unquote(lit.Value)
			if _, ok := profileset.Lookup(v); ok || v == outputFormatFlag || slices.Contains(toolNames, v) {
				hits = append(hits, v)
			}
		}
		return true
	})
	if !slices.Equal(hits, []string{"claude_code", "--output-format"}) {
		t.Errorf("hits = %v", hits)
	}
}
