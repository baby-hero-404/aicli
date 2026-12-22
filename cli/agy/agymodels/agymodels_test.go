package agymodels

import (
	"slices"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/internal/modelstest"
	"github.com/baby-hero-404/aicli/model"
)

// The outputs are made up: nobody has recorded a signed-in `agy models` yet.
func TestLines(t *testing.T) {
	tests := []struct {
		name   string
		output string
		ids    []string
		class  cli.ModelProbeClass
	}{
		{"IDs", "vendor-pro\nvendor-flash\n", []string{"vendor-flash", "vendor-pro"}, ""},
		{"IDs and labels", "vendor-pro\tVendor Pro (new)\r\n\nvendor-flash\tFlash\r\n", []string{"vendor-flash", "vendor-pro"}, ""},
		{"a sentence", "Available models:\nvendor-pro\n", nil, cli.ModelProbeMalformed},
		{"a table", "* vendor-pro\n", nil, cli.ModelProbeMalformed},
		{"twice", "a\na\n", nil, cli.ModelProbeMalformed},
		{"terminal codes in a label", "a\t\x1b[1mA\n", nil, cli.ModelProbeMalformed},
		{"nothing", "", nil, cli.ModelProbeEmpty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sent, l, err := modelstest.Play(New(Signals{Live: true}), []byte(tt.output))
			if len(sent) > 0 {
				t.Errorf("agy was sent %v", sent)
			}
			if tt.class != "" {
				if err == nil || cli.ModelProbeClassOf(err) != tt.class {
					t.Fatalf("err = %v, want class %s", err, tt.class)
				}
				return
			}
			if err != nil || !slices.Equal(l.IDs(), tt.ids) || l.Source != model.SourceLive || l.Models[0].Efforts.Known() {
				t.Errorf("listing = %+v, %v", l, err)
			}
		})
	}
}
