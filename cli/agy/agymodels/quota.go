package agymodels

import (
	"encoding/json"
	"time"

	"github.com/baby-hero-404/aicli/cli"
)

// maxLimits bounds how many limits one answer may hold.
const maxLimits = 100

// QuotaArgs asks how much quota is left. agy answers without running a model.
func QuotaArgs() []string { return []string{"usage", "--json"} }

// QuotaDialogue implements cli.QuotaDialogue with `agy usage --json`, which prints one JSON line.
type QuotaDialogue struct {
	limits   []cli.QuotaLimit
	complete bool
}

// NewQuota returns the dialogue with an agy.
func NewQuota() *QuotaDialogue { return &QuotaDialogue{} }

type usageAnswer struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Name    string   `json:"name"`
				Buckets []bucket `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type bucket struct {
	Window    string   `json:"window"`
	Remaining *float64 `json:"remaining_fraction"`
	ResetTime string   `json:"reset_time"`
}

// windowLength knows the periods agy names. Any other name leaves the length unknown.
func windowLength(name string) time.Duration {
	switch name {
	case "5h":
		return 5 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	}
	return 0
}

// Open implements cli.Dialogue.
func (*QuotaDialogue) Open() []byte { return nil }

// Line implements cli.Dialogue.
func (d *QuotaDialogue) Line(line []byte) ([]byte, bool, error) {
	if len(line) == 0 {
		return nil, false, nil
	}
	malformed := cli.ModelProbeFailure(cli.ModelProbeMalformed, "bad usage answer")
	var a usageAnswer
	if d.complete || json.Unmarshal(line, &a) != nil || a.Status != "SUCCESS" || a.Command.Name != "usage" {
		return nil, false, malformed
	}
	for _, g := range a.Command.Data.Groups {
		for _, b := range g.Buckets {
			// A group holds several models, but agy names them only in a sentence.
			l := cli.QuotaLimit{Name: g.Name, Scope: cli.QuotaScopeUnknown, Window: windowLength(b.Window)}
			if b.Remaining != nil {
				if *b.Remaining < 0 || *b.Remaining > 1 {
					return nil, false, malformed
				}
				used := (1 - *b.Remaining) * 100
				l.UsedPercent = &used
			}
			if b.ResetTime != "" {
				at, err := time.Parse(time.RFC3339, b.ResetTime)
				if err != nil {
					return nil, false, malformed
				}
				l.ResetsAt = at.UTC()
			}
			if len(d.limits) >= maxLimits {
				return nil, false, cli.ModelProbeFailure(cli.ModelProbeTooLarge, "too many limits")
			}
			d.limits = append(d.limits, l)
		}
	}
	d.complete = true
	return nil, false, nil
}

// Limits implements cli.QuotaDialogue.
func (d *QuotaDialogue) Limits() ([]cli.QuotaLimit, error) {
	switch {
	case !d.complete:
		return nil, cli.ModelProbeFailure(cli.ModelProbeIncomplete, "the CLI stopped before it answered")
	case len(d.limits) == 0:
		return nil, cli.ModelProbeFailure(cli.ModelProbeEmpty, "the CLI reported no limits")
	}
	return d.limits, nil
}
