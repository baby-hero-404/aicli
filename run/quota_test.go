package run

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/sandbox"
)

// quotaCLI prints "used" when asked.
type quotaCLI struct{ plainCLI }

func (quotaCLI) QuotaVerified(v string) bool { return v == "1.0.0" }
func (quotaCLI) QuotaProbe(string) cli.QuotaProbe {
	return cli.QuotaProbe{Args: []string{"usage"}, Dialogue: &quotaDialogue{}}
}

type quotaDialogue struct{ limits []cli.QuotaLimit }

func (*quotaDialogue) Open() []byte { return nil }
func (d *quotaDialogue) Line(line []byte) ([]byte, bool, error) {
	if string(line) != "used" {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "unknown line")
	}
	d.limits = append(d.limits, cli.QuotaLimit{Name: "all"})
	return nil, true, nil
}
func (d *quotaDialogue) Limits() ([]cli.QuotaLimit, error) { return d.limits, nil }

func TestReadQuota(t *testing.T) {
	for _, tt := range []struct {
		name, version, output string
		adapter               cli.Adapter
		class                 cli.ModelProbeClass
		started               bool
	}{
		{"read", "1.0.0", "used\n", quotaCLI{}, "", true},
		{"unreadable answer", "1.0.0", "??\n", quotaCLI{}, cli.ModelProbeMalformed, true},
		{"another version", "1.0.1", "used\n", quotaCLI{}, cli.ModelProbeUnverified, false},
		{"a CLI without it", "1.0.0", "used\n", plainCLI{}, cli.ModelProbeUnsupported, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []sandbox.CommandRequest
			rt := &scriptRuntime{version: tt.version, script: func(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
				got = append(got, req)
				_, _ = io.WriteString(req.Output, tt.output)
				return &sandbox.CommandResult{UpdatedCredentialFiles: map[string]string{}}, nil
			}}
			res, err := fakeRunner(t, tt.adapter, rt).ReadQuota(t.Context(), ModelsRequest{
				CLITarget: CLITarget{Profile: "fake"}, LeaseID: "lease", CredentialFiles: map[string]string{".fake/auth.json": "secret"},
			})
			var pe *cli.ModelProbeError
			switch {
			case tt.class == "" && (err != nil || len(res.Limits) != 1 || res.Version != tt.version):
				t.Errorf("res = %+v, %v", res, err)
			case tt.class != "" && (!errors.As(err, &pe) || pe.Class != tt.class):
				t.Errorf("err = %v, want %s", err, tt.class)
			}
			if (len(got) == 1) != tt.started {
				t.Fatalf("%d runs", len(got))
			}
			if tt.started && (got[0].LeaseID != "lease" || strings.Join(got[0].Command, " ") != "fakecli usage" || len(got[0].Stdin) != 0 || !got[0].InternalProbe) {
				t.Errorf("request = %+v", got[0])
			}
		})
	}
}
