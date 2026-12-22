package codexmodels

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/internal/modelstest"
	"github.com/baby-hero-404/aicli/model"
)

const version = "0.177.3"

const hello = `{"id":1,"result":{"userAgent":"aicli/0.177.3 (Debian 12.0.0; x86_64) unknown (aicli; 0)"}}` + "\n"

// The recording is the pinned codex in a container with no network and no login.
func TestRecordedSignedOutList(t *testing.T) {
	sent, l, err := modelstest.Play(New(version, 20, Signals{}), modelstest.File(t, "testdata/signedout-0.177.3.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Source != model.SourceUnknown {
		t.Errorf("source = %s: a list codex prints with no login proves nothing", l.Source)
	}
	if len(l.Models) != 15 {
		t.Fatalf("%d models", len(l.Models))
	}
	first := l.Models[0]
	if first.ID != "gpt-6.3-astra" || first.Name != "GPT-6.3-Astra" || first.DefaultEffort != model.Observe("low") ||
		!slices.Equal(first.Efforts.Value, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}) ||
		!slices.Equal(first.InputTypes.Value, []string{"text", "image", "audio"}) || first.ContextWindow.Known() {
		t.Errorf("first = %+v", first)
	}
	var hidden []string
	for _, m := range l.Models {
		if m.Hidden {
			hidden = append(hidden, m.ID)
		}
	}
	if !slices.Equal(hidden, []string{"gpt-daybreak-blue-latest", "gpt-daybreak-red-latest", "codex-auto-review"}) {
		t.Errorf("hidden = %v", hidden)
	}
	if len(sent) != 2 || !strings.Contains(sent[1], `"includeHidden":true`) || strings.Contains(strings.Join(sent, ""), "catalog") {
		t.Errorf("sent = %v", sent)
	}
}

func pageLine(id int, next string, models ...string) string {
	var data []string
	for _, m := range models {
		data = append(data, fmt.Sprintf(`{"id":%q,"model":%q,"hidden":false}`, m, m))
	}
	cursor := "null"
	if next != "" {
		cursor = `"` + next + `"`
	}
	return fmt.Sprintf(`{"id":%d,"result":{"data":[%s],"nextCursor":%s}}`+"\n", id, strings.Join(data, ","), cursor)
}

func TestPages(t *testing.T) {
	live := Signals{Live: true}
	tests := []struct {
		name    string
		output  string
		signals Signals
		ids     []string
		class   cli.ModelProbeClass
	}{
		{"two pages", hello + pageLine(2, "c1", "a", "b") + pageLine(3, "", "c"), live, []string{"a", "b", "c"}, ""},
		{"partway through the pages", hello + pageLine(2, "c1", "a"), live, nil, cli.ModelProbeIncomplete},
		{"error on a later page", hello + pageLine(2, "c1", "a") + `{"id":3,"error":{"code":1}}`, live, nil, cli.ModelProbeFailed},
		{"looping cursor", hello + pageLine(2, "c1", "a") + pageLine(3, "c1", "b"), live, nil, cli.ModelProbeMalformed},
		{"too many pages", hello + pageLine(2, "c1", "a") + pageLine(3, "c2", "b") + pageLine(4, "c3", "c"), live, nil, cli.ModelProbeTooLarge},
		{"duplicate model", hello + pageLine(2, "c1", "a") + pageLine(3, "", "a"), live, nil, cli.ModelProbeMalformed},
		{"unexplained empty list", hello + pageLine(2, ""), live, nil, cli.ModelProbeEmpty},
		{"proven empty list", hello + pageLine(2, ""), Signals{Live: true, Empty: true}, []string{}, ""},
		{"an empty list proves nothing without a live signal", hello + pageLine(2, ""), Signals{Empty: true}, nil, cli.ModelProbeEmpty},
		{"no list in the answer", hello + `{"id":2,"result":{}}`, live, nil, cli.ModelProbeMalformed},
		{"answer to another question", hello + pageLine(7, "", "a"), live, nil, cli.ModelProbeMalformed},
		{"model without a name", hello + `{"id":2,"result":{"data":[{"id":"x"}]}}`, live, nil, cli.ModelProbeMalformed},
		{"not JSON", "panic: oh no\n", live, nil, cli.ModelProbeMalformed},
		{"another version", strings.ReplaceAll(hello, version, "0.178.0"), live, nil, cli.ModelProbeVersion},
		{"asked for new tokens", hello + `{"id":9,"method":"account/chatgptAuthTokens/refresh","params":{"reason":"unauthorized"}}`, live, nil, cli.ModelProbeAuth},
		{"nothing", "", live, nil, cli.ModelProbeIncomplete},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sent, l, err := modelstest.Play(New(version, 3, tt.signals), []byte(tt.output))
			if tt.class != "" {
				if err == nil || cli.ModelProbeClassOf(err) != tt.class {
					t.Fatalf("err = %v, want class %s", err, tt.class)
				}
				if strings.Contains(strings.Join(sent, ""), "okens") {
					t.Errorf("tokens were answered: %v", sent)
				}
				return
			}
			if err != nil || !slices.Equal(l.IDs(), tt.ids) || l.Source != model.SourceLive {
				t.Errorf("listing = %+v, %v", l, err)
			}
		})
	}
}

func TestOtherServerRequestsAreRefused(t *testing.T) {
	d := New(version, 3, Signals{})
	reply, done, err := d.Line([]byte(`{"id":"q-1","method":"item/tool/requestUserInput","params":{}}`))
	if err != nil || done || !strings.Contains(string(reply), `"id":"q-1"`) || !strings.Contains(string(reply), `"error"`) {
		t.Errorf("reply = %s, %v, %v", reply, done, err)
	}
}

func TestEffortListStates(t *testing.T) {
	out := hello + `{"id":2,"result":{"data":[{"model":"absent"},{"model":"empty","supportedReasoningEfforts":[]},{"model":"some","supportedReasoningEfforts":[{"reasoningEffort":"low"}]}]}}`
	_, l, err := modelstest.Play(New(version, 3, Signals{}), []byte(out))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		known bool
		n     int
	}{{false, 0}, {true, 0}, {true, 1}} {
		if f := l.Models[i].Efforts; f.Known() != want.known || len(f.Value) != want.n {
			t.Errorf("%s: %+v", l.Models[i].ID, f)
		}
	}
}
