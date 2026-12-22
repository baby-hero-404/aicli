// Package claudemodels reads the model list of Anthropic's claude CLI from the answer to the
// initialize control request of its stream-json mode. No user turn is sent, so no model runs.
package claudemodels

import (
	"encoding/json"
	"slices"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
)

const requestID = "aicli-models"

// Args starts claude waiting for control requests, with no tools, settings or tool servers. It exits
// when its stdin closes.
func Args() []string {
	return []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--tools", "", "--safe-mode", "--strict-mcp-config",
	}
}

// Signals says what a recorded CLI version's answer proves. The zero value proves nothing.
type Signals struct {
	// Live: the list was filtered for the signed-in account. Empty: an empty list is an answer, not
	// a failure.
	Live, Empty bool
}

// Dialogue implements cli.ModelDialogue.
type Dialogue struct {
	version string
	signals Signals
	models  []model.Entry
	done    bool
}

// New returns the dialogue with a claude of the given version.
func New(version string, s Signals) *Dialogue { return &Dialogue{version: version, signals: s} }

type message struct {
	Type     string `json:"type"`
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Response  struct {
			Version string   `json:"claude_code_version"`
			Models  *[]entry `json:"models"`
		} `json:"response"`
	} `json:"response"`
}

type entry struct {
	Value          string    `json:"value"`
	ResolvedModel  string    `json:"resolvedModel"`
	DisplayName    string    `json:"displayName"`
	SupportsEffort *bool     `json:"supportsEffort"`
	Efforts        *[]string `json:"supportedEffortLevels"`
}

// Open implements cli.ModelDialogue.
func (d *Dialogue) Open() []byte {
	return []byte(`{"type":"control_request","request_id":"` + requestID + `","request":{"subtype":"initialize"}}` + "\n")
}

// Line implements cli.ModelDialogue.
func (d *Dialogue) Line(line []byte) ([]byte, bool, error) {
	var m message
	if json.Unmarshal(line, &m) != nil {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "a line is not a JSON message")
	}
	if m.Type != "control_response" {
		return nil, false, nil // system events; a list there would name the active model, not the choices
	}
	r := m.Response
	switch {
	case r.RequestID != requestID:
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "an answer to no question")
	case r.Subtype != "success":
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeFailed, "the CLI refused the request")
	case r.Response.Version != "" && r.Response.Version != d.version:
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeVersion, "another version answered")
	case r.Response.Models == nil:
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "the answer has no model list")
	}
	models, err := merge(*r.Response.Models)
	if err != nil {
		return nil, false, err
	}
	d.models, d.done = models, true
	return nil, true, nil
}

// merge turns claude's list of aliases into models. The ID is the concrete model an alias points to
// now, and the alias a label: several aliases may point to one model.
func merge(list []entry) ([]model.Entry, error) {
	var out []model.Entry
	for _, e := range list {
		if e.ResolvedModel == "" || e.Value == "" {
			return nil, cli.ModelProbeFailure(cli.ModelProbeMalformed, "an alias does not say which model it is")
		}
		next := model.Entry{ID: e.ResolvedModel, Name: e.DisplayName, Efforts: e.efforts()}
		if e.Value != e.ResolvedModel {
			next.Aliases = []string{e.Value}
		}
		i := slices.IndexFunc(out, func(m model.Entry) bool { return m.ID == next.ID })
		if i < 0 {
			out = append(out, next)
			continue
		}
		have := &out[i]
		switch {
		case have.Efforts.Origin != next.Efforts.Origin || !slices.Equal(have.Efforts.Value, next.Efforts.Value):
			return nil, cli.ModelProbeFailure(cli.ModelProbeMalformed, "two aliases of one model disagree")
		case len(next.Aliases) == 0:
			// The model listed under its own ID has the better display name.
			have.Name = next.Name
		}
		have.Aliases = append(have.Aliases, next.Aliases...)
	}
	return out, nil
}

func (e entry) efforts() model.Fact[[]string] {
	switch {
	case e.SupportsEffort != nil && !*e.SupportsEffort:
		return model.Observe([]string{})
	case e.Efforts != nil:
		return model.Observe(*e.Efforts)
	}
	return model.Fact[[]string]{}
}

// Result implements cli.ModelDialogue.
func (d *Dialogue) Result() (model.Listing, error) {
	if !d.done {
		return model.Listing{}, cli.ModelProbeFailure(cli.ModelProbeIncomplete, "the CLI stopped before it answered")
	}
	l := model.Listing{Source: model.SourceUnknown, Models: d.models}
	if d.signals.Live {
		l.Source = model.SourceLive
	}
	return cli.CheckListing(l, d.signals.Live && d.signals.Empty)
}
