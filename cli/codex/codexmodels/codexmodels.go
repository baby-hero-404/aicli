// Package codexmodels reads the model list and the rate limits of OpenAI's codex CLI from its app
// server: JSON-RPC, one message per line, on stdin and stdout.
package codexmodels

import (
	"encoding/json"
	"slices"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
)

const (
	initializeID = 1
	pageSize     = 100
	clientName   = "aicli"
	// refreshMethod asks the client for new ChatGPT tokens. aicli has none to give.
	refreshMethod = "account/chatgptAuthTokens/refresh"
	// cacheFile is where codex keeps the last list that its backend sent, below its state directory.
	cacheFile = "models_cache.json"
)

// Args starts the app server. The server exits when its stdin closes.
func Args() []string { return []string{"app-server"} }

// Signals says what a recorded CLI version's answer proves. The zero value proves nothing.
type Signals struct {
	// Live: this version writes cacheFile when the signed-in account's backend sent the list, and only
	// then. Without a login, or when the backend fails, codex answers with the list built into it and
	// says nothing. So the file is read too, and the list is live if both name the same models. This
	// holds for a probe, whose state directory starts without the file. Empty: an empty list from the
	// backend is an answer, not a failure.
	Live, Empty bool
}

// Dialogue implements cli.ModelDialogue.
type Dialogue struct {
	session  session
	maxPages int
	signals  Signals

	pages    int
	cursors  map[string]bool
	models   []model.Entry
	asked    bool // for cacheFile
	live     bool
	complete bool
}

// New returns the dialogue with a codex of the given version.
func New(version string, maxPages int, s Signals) *Dialogue {
	return &Dialogue{session: session{version: version}, maxPages: maxPages, signals: s, cursors: map[string]bool{}}
}

type page struct {
	Data       *[]entry `json:"data"`
	NextCursor *string  `json:"nextCursor"`
}

type entry struct {
	Model         string `json:"model"`
	DisplayName   string `json:"displayName"`
	Hidden        bool   `json:"hidden"`
	DefaultEffort string `json:"defaultReasoningEffort"`
	Efforts       *[]struct {
		Effort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
	InputTypes *[]string `json:"inputModalities"`
}

// Open implements cli.Dialogue.
func (d *Dialogue) Open() []byte { return d.session.open() }

// Line implements cli.Dialogue.
func (d *Dialogue) Line(line []byte) ([]byte, bool, error) {
	result, first, reply, err := d.session.receive(line)
	switch {
	case err != nil || result == nil:
		return reply, false, err
	case first:
		return append(initialized(), d.ask("")...), false, nil
	case d.asked:
		d.live, d.complete = d.sentByBackend(result), true
		return nil, true, nil
	}
	return d.page(result)
}

func (d *Dialogue) ask(cursor string) []byte {
	params := map[string]any{"limit": pageSize, "includeHidden": true}
	if cursor != "" {
		params["cursor"] = cursor
	}
	return d.session.ask("model/list", params)
}

func (d *Dialogue) page(result json.RawMessage) ([]byte, bool, error) {
	var p page
	if json.Unmarshal(result, &p) != nil || p.Data == nil {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "bad model page")
	}
	for _, e := range *p.Data {
		d.models = append(d.models, e.entry())
	}
	if len(d.models) > model.MaxModels {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeTooLarge, "too many models")
	}
	d.pages++
	if p.NextCursor == nil || *p.NextCursor == "" {
		if d.signals.Live && d.session.home != "" {
			d.asked, d.session.mayRefuse = true, true
			return d.session.ask("fs/readFile", map[string]any{"path": d.session.home + "/" + cacheFile}), false, nil
		}
		d.complete = true
		return nil, true, nil
	}
	cursor := *p.NextCursor
	switch {
	case d.cursors[cursor]:
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "the pages loop")
	case d.pages >= d.maxPages:
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeTooLarge, "too many pages")
	}
	d.cursors[cursor] = true
	return d.ask(cursor), false, nil
}

// sentByBackend reports whether the answer holds a cacheFile of this version with exactly the listed models.
func (d *Dialogue) sentByBackend(result json.RawMessage) bool {
	var file struct {
		Data []byte `json:"dataBase64"`
	}
	var cache struct {
		Version string `json:"client_version"`
		Models  *[]struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if json.Unmarshal(result, &file) != nil || json.Unmarshal(file.Data, &cache) != nil || cache.Version != d.session.version || cache.Models == nil {
		return false
	}
	var sent, listed []string
	for _, m := range *cache.Models {
		sent = append(sent, m.Slug)
	}
	for _, m := range d.models {
		listed = append(listed, m.ID)
	}
	slices.Sort(sent)
	slices.Sort(listed)
	return slices.Equal(sent, listed)
}

func (e entry) entry() model.Entry {
	out := model.Entry{ID: e.Model, Name: e.DisplayName, Hidden: e.Hidden}
	if e.Efforts != nil {
		levels := make([]string, 0, len(*e.Efforts))
		for _, l := range *e.Efforts {
			levels = append(levels, l.Effort)
		}
		out.Efforts = model.Observe(levels)
	}
	if e.DefaultEffort != "" {
		out.DefaultEffort = model.Observe(e.DefaultEffort)
	}
	if e.InputTypes != nil {
		out.InputTypes = model.Observe(*e.InputTypes)
	}
	return out
}

// Result implements cli.ModelDialogue.
func (d *Dialogue) Result() (model.Listing, error) {
	if !d.complete {
		return model.Listing{}, cli.ModelProbeFailure(cli.ModelProbeIncomplete, "the CLI stopped before the end of the list")
	}
	l := model.Listing{Source: model.SourceUnknown, Models: d.models}
	if d.live {
		l.Source = model.SourceLive
	}
	return cli.CheckListing(l, d.live && d.signals.Empty)
}

func request(id int, method string, params map[string]any) []byte {
	m := map[string]any{"id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	return encode(m)
}

func encode(v map[string]any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil // unreachable: only strings, numbers and raw JSON that was just parsed
	}
	return append(b, '\n')
}
