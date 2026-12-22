package claudemodels

import (
	"slices"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/internal/modelstest"
	"github.com/baby-hero-404/aicli/model"
)

const version = "2.1.348"

// The recording is the pinned claude in a container with no network and no login.
func TestRecordedSignedOutList(t *testing.T) {
	_, l, err := modelstest.Play(New(version, Signals{}), modelstest.File(t, "testdata/signedout-2.1.348.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Source != model.SourceUnknown {
		t.Errorf("source = %s: claude prints this list with no login", l.Source)
	}
	if want := []string{"claude-fable-5-2", "claude-haiku-5-5", "claude-opus-5-5", "claude-sonnet-5-5"}; !slices.Equal(l.IDs(), want) {
		t.Errorf("IDs = %v, want the concrete models %v", l.IDs(), want)
	}
	if opus := l.Models[0]; opus.ID != "claude-opus-5-5" || !slices.Equal(opus.Aliases, []string{"default", "opus"}) || len(opus.Efforts.Value) != 5 {
		t.Errorf("opus = %+v", opus)
	}
}

func answer(models string) string {
	return `{"type":"control_response","response":{"subtype":"success","request_id":"aicli-models","response":{"claude_code_version":"2.1.348","models":[` + models + `]}}}`
}

func TestAnswers(t *testing.T) {
	tests := []struct {
		name    string
		output  string
		signals Signals
		ids     []string
		class   cli.ModelProbeClass
	}{
		{"alias moved to a new model", answer(`{"value":"opus","resolvedModel":"claude-opus-5-6"}`), Signals{Live: true}, []string{"claude-opus-5-6"}, ""},
		{"alias without its model", answer(`{"value":"opus"}`), Signals{Live: true}, nil, cli.ModelProbeMalformed},
		{"one alias twice", answer(`{"value":"opus","resolvedModel":"a"},{"value":"opus","resolvedModel":"b"}`), Signals{Live: true}, nil, cli.ModelProbeMalformed},
		{"two aliases that disagree", answer(`{"value":"x","resolvedModel":"a","supportsEffort":false},{"value":"y","resolvedModel":"a"}`), Signals{Live: true}, nil, cli.ModelProbeMalformed},
		{"unexplained empty list", answer(``), Signals{Live: true}, nil, cli.ModelProbeEmpty},
		{"proven empty list", answer(``), Signals{Live: true, Empty: true}, []string{}, ""},
		{"refused", `{"type":"control_response","response":{"subtype":"error","request_id":"aicli-models"}}`, Signals{}, nil, cli.ModelProbeFailed},
		{"answer to another question", `{"type":"control_response","response":{"subtype":"success","request_id":"x"}}`, Signals{}, nil, cli.ModelProbeMalformed},
		{"no list", `{"type":"control_response","response":{"subtype":"success","request_id":"aicli-models","response":{}}}`, Signals{}, nil, cli.ModelProbeMalformed},
		{"another version", `{"type":"control_response","response":{"subtype":"success","request_id":"aicli-models","response":{"claude_code_version":"2.1.349","models":[]}}}`, Signals{}, nil, cli.ModelProbeVersion},
		{"only the active model in system/init", `{"type":"system","subtype":"init","model":"claude-opus-5-5"}`, Signals{Live: true}, nil, cli.ModelProbeIncomplete},
		{"not JSON", "oops", Signals{}, nil, cli.ModelProbeMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, l, err := modelstest.Play(New(version, tt.signals), []byte(tt.output))
			if tt.class != "" {
				if err == nil || cli.ModelProbeClassOf(err) != tt.class {
					t.Fatalf("err = %v, want class %s", err, tt.class)
				}
				return
			}
			if err != nil || !slices.Equal(l.IDs(), tt.ids) || l.Source != model.SourceLive {
				t.Errorf("listing = %+v, %v", l, err)
			}
		})
	}
}

func TestEffortSupport(t *testing.T) {
	_, l, err := modelstest.Play(New(version, Signals{}), []byte(answer(
		`{"value":"a","resolvedModel":"m-a","supportsEffort":false,"supportedEffortLevels":["low"]},{"value":"b","resolvedModel":"m-b"},{"value":"c","resolvedModel":"m-c","supportsEffort":true,"supportedEffortLevels":["low","max"]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if e := l.Models[0].Efforts; !e.Known() || len(e.Value) != 0 {
		t.Errorf("no effort support must be an explicit empty list: %+v", e)
	}
	if e := l.Models[1].Efforts; e.Known() {
		t.Errorf("silence must stay unknown: %+v", e)
	}
	if e := l.Models[2].Efforts; !slices.Equal(e.Value, []string{"low", "max"}) {
		t.Errorf("efforts = %+v", e)
	}
}
