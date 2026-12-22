// Package agymodels reads the output of `agy models` (Antigravity's CLI), which is plain text.
//
// The format is a hypothesis until it is recorded from a signed-in account: one model ID per line,
// optionally followed by a tab and a label. The reader is strict, so any other format is a failed
// probe and never a wrong list.
package agymodels

import (
	"strings"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
)

// Args lists the models. Progress and errors go to stderr.
func Args() []string { return []string{"models"} }

// Signals says what a recorded CLI version's answer proves. The zero value proves nothing.
type Signals struct {
	// Live: the list is the signed-in account's own.
	Live bool
}

// Dialogue implements cli.ModelDialogue. It has nothing to say: agy prints the list and exits.
type Dialogue struct {
	signals Signals
	models  []model.Entry
}

// New returns the dialogue with an agy.
func New(s Signals) *Dialogue { return &Dialogue{signals: s} }

// Open implements cli.ModelDialogue.
func (*Dialogue) Open() []byte { return nil }

// Line implements cli.ModelDialogue.
func (d *Dialogue) Line(line []byte) ([]byte, bool, error) {
	text := strings.TrimRight(string(line), " \r")
	if text == "" {
		return nil, false, nil
	}
	id, label, _ := strings.Cut(text, "\t")
	if !model.ValidID(id) {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "a line does not start with a model ID")
	}
	if len(d.models) >= model.MaxModels {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeTooLarge, "too many models")
	}
	d.models = append(d.models, model.Entry{ID: id, Name: strings.TrimSpace(label)})
	return nil, false, nil
}

// Result implements cli.ModelDialogue.
func (d *Dialogue) Result() (model.Listing, error) {
	l := model.Listing{Source: model.SourceUnknown, Models: d.models}
	if d.signals.Live {
		l.Source = model.SourceLive
	}
	return cli.CheckListing(l, false)
}
