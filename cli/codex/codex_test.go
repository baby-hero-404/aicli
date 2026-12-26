package codex

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/codex/codexprofile"
)

// The image profile is the no-tools profile with one tool switched on, and nothing else.
func TestImageProfileDiffersByOneTool(t *testing.T) {
	all := codexprofile.All()
	text, image := all["openai_codex_notools"], all["openai_codex_image"]
	at := slices.Index(text.Args, "image_generation")
	if at < 1 || text.Args[at-1] != "--disable" {
		t.Fatalf("no-tools arguments = %q", text.Args)
	}
	if want := slices.Delete(slices.Clone(text.Args), at-1, at+1); !slices.Equal(image.Args, want) {
		t.Errorf("image arguments = %q\nwant %q", image.Args, want)
	}
	if !slices.Equal(image.OnlyTools, []string{"image_generation"}) || image.PinnedVersion != text.PinnedVersion {
		t.Errorf("image profile = %+v", image)
	}
}

func TestPrepareStateWritesTheCatalogOfTheProfile(t *testing.T) {
	all := codexprofile.All()
	for ref, tc := range map[string]struct {
		inputs []string
		says   string
	}{
		"openai_codex_notools": {[]string{"text"}, "No tools are available."},
		"openai_codex_image":   {[]string{"text", "image"}, "image generation tool"},
		"openai_codex":         {},
	} {
		t.Run(ref, func(t *testing.T) {
			dir := t.TempDir()
			if err := (Adapter{}).PrepareState(ref, all[ref], cli.StateRequest{Model: "some-model"}, dir); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(dir, "catalog.json"))
			if tc.inputs == nil {
				if !os.IsNotExist(err) {
					t.Fatalf("a catalog for a job: %q, %v", b, err)
				}
				return
			}
			var catalog struct {
				Models []struct {
					Slug         string   `json:"slug"`
					Inputs       []string `json:"input_modalities"`
					Instructions string   `json:"base_instructions"`
					Shell        string   `json:"shell_type"`
				} `json:"models"`
			}
			if err := json.Unmarshal(b, &catalog); err != nil || len(catalog.Models) != 1 {
				t.Fatalf("catalog %q: %v", b, err)
			}
			m := catalog.Models[0]
			if m.Slug != "some-model" || !slices.Equal(m.Inputs, tc.inputs) || !strings.Contains(m.Instructions, tc.says) || m.Shell != "disabled" {
				t.Errorf("model = %+v", m)
			}
		})
	}
}

func TestWithPicturesStandsBeforeTheOtherFlags(t *testing.T) {
	args := codexprofile.All()["openai_codex_image"].Args
	got, err := (Adapter{}).WithPictures(args, []string{"/s/input-1.png", "/s/input-2.jpg"})
	if want := append([]string{"exec", "--image", "/s/input-1.png", "--image", "/s/input-2.jpg"}, args[1:]...); err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v", got, err)
	}
	for name, c := range map[string]struct{ args, paths []string }{
		"the prompt would be taken for a picture": {[]string{"exec", "-"}, []string{"/a.png"}},
		"no exec":       {[]string{"login", "--x"}, []string{"/a.png"}},
		"a path in two": {args, []string{"/a,b.png"}},
	} {
		if _, err := (Adapter{}).WithPictures(c.args, c.paths); !errors.Is(err, cli.ErrInvalidArgs) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
