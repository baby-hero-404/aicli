package codexmodels

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/cli"
)

// mainLimit is the ID of the limit that every ordinary Codex model counts against.
const mainLimit = "codex"

// maxLimits bounds how many limits one answer may hold.
const maxLimits = 100

// QuotaDialogue implements cli.QuotaDialogue with account/rateLimits/read.
type QuotaDialogue struct {
	session  session
	limits   []cli.QuotaLimit
	complete bool
}

// NewQuota returns the dialogue with a codex of the given version.
func NewQuota(version string) *QuotaDialogue {
	return &QuotaDialogue{session: session{version: version}}
}

type rateLimits struct {
	Single *bucket           `json:"rateLimits"`
	ByID   map[string]bucket `json:"rateLimitsByLimitId"`
}

type bucket struct {
	ID        string  `json:"limitId"`
	Name      string  `json:"limitName"`
	Model     string  `json:"normalModelSlug"`
	Primary   *window `json:"primary"`
	Secondary *window `json:"secondary"`
}

type window struct {
	UsedPercent *float64 `json:"usedPercent"`
	Minutes     int64    `json:"windowDurationMins"`
	ResetsAt    int64    `json:"resetsAt"`
}

// Open implements cli.Dialogue.
func (d *QuotaDialogue) Open() []byte { return d.session.open() }

// Line implements cli.Dialogue.
func (d *QuotaDialogue) Line(line []byte) ([]byte, bool, error) {
	result, first, reply, err := d.session.receive(line)
	switch {
	case err != nil || result == nil:
		return reply, false, err
	case first:
		return append(initialized(), d.session.ask("account/rateLimits/read", nil)...), false, nil
	}
	var r rateLimits
	if json.Unmarshal(result, &r) != nil || r.Single == nil || len(r.ByID) > maxLimits {
		return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "bad rate limit answer")
	}
	// The single bucket repeats one of the others when those are there.
	if len(r.ByID) == 0 {
		d.add(*r.Single)
	}
	for _, id := range slices.Sorted(maps.Keys(r.ByID)) {
		b := r.ByID[id]
		b.ID = id
		d.add(b)
	}
	d.complete = true
	return nil, true, nil
}

func (d *QuotaDialogue) add(b bucket) {
	l := cli.QuotaLimit{Name: b.Name, Scope: cli.QuotaScopeUnknown}
	if l.Name == "" {
		l.Name = b.ID
	}
	switch {
	case b.Model != "":
		l.Scope, l.Model = cli.QuotaScopeModel, b.Model
	case b.ID == mainLimit:
		l.Scope = cli.QuotaScopeLogin
	}
	for _, w := range []*window{b.Primary, b.Secondary} {
		if w == nil {
			continue
		}
		one := l
		one.UsedPercent, one.Window = w.UsedPercent, time.Duration(w.Minutes)*time.Minute
		if w.ResetsAt > 0 {
			one.ResetsAt = time.Unix(w.ResetsAt, 0).UTC()
		}
		d.limits = append(d.limits, one)
	}
}

// Limits implements cli.QuotaDialogue.
func (d *QuotaDialogue) Limits() ([]cli.QuotaLimit, error) {
	if !d.complete {
		return nil, cli.ModelProbeFailure(cli.ModelProbeIncomplete, "the CLI stopped before it answered")
	}
	return d.limits, nil
}
