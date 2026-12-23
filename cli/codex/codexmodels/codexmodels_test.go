package codexmodels

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/internal/modelstest"
	"github.com/baby-hero-404/aicli/model"
)

const version = "0.177.3"

const hello = `{"id":1,"result":{"userAgent":"aicli/0.177.3 (Debian 12.0.0; x86_64) unknown (aicli; 0)","codexHome":"/home/agent/.codex"}}` + "\n"

// cacheLine answers the question for models_cache.json, which codex writes when its backend sent a list.
func cacheLine(id int, version string, models ...string) string {
	var slugs []string
	for _, m := range models {
		slugs = append(slugs, fmt.Sprintf(`{"slug":%q}`, m))
	}
	file := fmt.Sprintf(`{"client_version":%q,"models":[%s]}`, version, strings.Join(slugs, ","))
	return fmt.Sprintf(`{"id":%d,"result":{"dataBase64":%q}}`+"\n", id, base64.StdEncoding.EncodeToString([]byte(file)))
}

func noCache(id int) string {
	return fmt.Sprintf(`{"id":%d,"error":{"code":-32603,"message":"No such file or directory (os error 2)"}}`+"\n", id)
}

// Recordings of the pinned codex with a stand-in backend: one that sent two models, and one that refused
// the login, after which codex answers with the list built into it as if nothing had happened.
func TestRecordedOrigin(t *testing.T) {
	for _, tt := range []struct {
		file   string
		source model.Source
		n      int
	}{{"standin-0.177.3.jsonl", model.SourceLive, 2}, {"standin-refused-0.177.3.jsonl", model.SourceUnknown, 15}} {
		sent, l, err := modelstest.Play(New(version, 20, Signals{Live: true}), modelstest.File(t, "testdata/"+tt.file))
		if err != nil || l.Source != tt.source || len(l.Models) != tt.n {
			t.Errorf("%s: %s, %d models, %v", tt.file, l.Source, len(l.Models), err)
		}
		if last := sent[len(sent)-1]; !strings.Contains(last, `"fs/readFile"`) || !strings.Contains(last, `"/home/agent/.codex/models_cache.json"`) {
			t.Errorf("%s: last question %s", tt.file, last)
		}
	}
}

// Only the file that codex writes after a complete answer of the backend makes a list live.
func TestOrigin(t *testing.T) {
	list := hello + pageLine(2, "", "a", "b")
	for _, tt := range []struct {
		name, output string
		signals      Signals
		want         model.Source
	}{
		{"the same models in another order", list + cacheLine(3, version, "b", "a"), Signals{Live: true}, model.SourceLive},
		{"no file", list + noCache(3), Signals{Live: true}, model.SourceUnknown},
		{"other models", list + cacheLine(3, version, "a", "c"), Signals{Live: true}, model.SourceUnknown},
		{"fewer models", list + cacheLine(3, version, "a"), Signals{Live: true}, model.SourceUnknown},
		{"an empty file, for which codex shows its own list", list + cacheLine(3, version), Signals{Live: true}, model.SourceUnknown},
		{"of another version", list + cacheLine(3, "0.176.0", "a", "b"), Signals{Live: true}, model.SourceUnknown},
		{"not a cache", list + `{"id":3,"result":{"dataBase64":"bm8="}}`, Signals{Live: true}, model.SourceUnknown},
		{"home not told", strings.Replace(list, `,"codexHome":"/home/agent/.codex"`, "", 1), Signals{Live: true}, model.SourceUnknown},
		{"a version without a record", list, Signals{}, model.SourceUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, l, err := modelstest.Play(New(version, 3, tt.signals), []byte(tt.output))
			if err != nil || l.Source != tt.want || !slices.Equal(l.IDs(), []string{"a", "b"}) {
				t.Errorf("%s %v, %v; want %s", l.Source, l.IDs(), err, tt.want)
			}
		})
	}
	if _, _, err := modelstest.Play(New(version, 3, Signals{Live: true}), []byte(list)); cli.ModelProbeClassOf(err) != cli.ModelProbeIncomplete {
		t.Errorf("codex stopped before the last answer: %v", err)
	}
}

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
		{"two pages", hello + pageLine(2, "c1", "a", "b") + pageLine(3, "", "c") + cacheLine(4, version, "a", "b", "c"), live, []string{"a", "b", "c"}, ""},
		{"partway through the pages", hello + pageLine(2, "c1", "a"), live, nil, cli.ModelProbeIncomplete},
		{"error on a later page", hello + pageLine(2, "c1", "a") + `{"id":3,"error":{"code":1}}`, live, nil, cli.ModelProbeFailed},
		{"looping cursor", hello + pageLine(2, "c1", "a") + pageLine(3, "c1", "b"), live, nil, cli.ModelProbeMalformed},
		{"too many pages", hello + pageLine(2, "c1", "a") + pageLine(3, "c2", "b") + pageLine(4, "c3", "c"), live, nil, cli.ModelProbeTooLarge},
		{"duplicate model", hello + pageLine(2, "c1", "a") + pageLine(3, "", "a") + noCache(4), live, nil, cli.ModelProbeMalformed},
		{"unexplained empty list", hello + pageLine(2, "") + noCache(3), live, nil, cli.ModelProbeEmpty},
		{"proven empty list", hello + pageLine(2, "") + cacheLine(3, version), Signals{Live: true, Empty: true}, []string{}, ""},
		{"an empty list proves nothing without a live signal", hello + pageLine(2, ""), Signals{Empty: true}, nil, cli.ModelProbeEmpty},
		{"no list in the answer", hello + `{"id":2,"result":{}}`, live, nil, cli.ModelProbeMalformed},
		{"answer to another question", hello + pageLine(7, "", "a"), live, nil, cli.ModelProbeMalformed},
		{"model without a name", hello + `{"id":2,"result":{"data":[{"id":"x"}]}}` + "\n" + noCache(3), live, nil, cli.ModelProbeMalformed},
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
