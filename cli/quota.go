package cli

import (
	"fmt"
	"time"
)

// QuotaReader asks the CLI how much of a login's quota is used, without running a model.
type QuotaReader interface {
	// QuotaVerified reports whether a reading was recorded for exactly this CLI version: that it runs
	// no model, leaves the login usable and prints what the dialogue expects.
	QuotaVerified(version string) bool
	// QuotaProbe returns the reading for a CLI version. It must need no prompt, workspace or tool.
	QuotaProbe(version string) QuotaProbe
}

// QuotaProbe is one run of a CLI that answers how much quota is used.
type QuotaProbe struct {
	// Args follow the CLI's command name.
	Args []string
	// Dialogue drives the run. It serves one run only.
	Dialogue QuotaDialogue
}

// QuotaDialogue is the conversation with the CLI during one QuotaProbe.
type QuotaDialogue interface {
	Dialogue
	// Limits returns every limit the CLI reported, or a *ModelProbeError.
	Limits() ([]QuotaLimit, error)
}

// QuotaScope says what a limit covers.
type QuotaScope string

// Values of QuotaScope.
const (
	QuotaScopeUnknown QuotaScope = "unknown"
	// QuotaScopeLogin: every model of the login. QuotaScopeModel: the one in QuotaLimit.Model.
	// QuotaScopeGroup: the models that share a limit with the one that ran (ModelPolicy.QuotaGroup).
	QuotaScopeLogin QuotaScope = "login"
	QuotaScopeModel QuotaScope = "model"
	QuotaScopeGroup QuotaScope = "group"
)

// QuotaLimit is one limit as the CLI reports it.
type QuotaLimit struct {
	// Name is the CLI's own name of the limit; it is a label, not markup. Empty when it has none.
	Name  string
	Scope QuotaScope
	Model string
	// UsedPercent is nil when the CLI does not say; that is not zero.
	UsedPercent *float64
	// Window is the period the limit counts over and ResetsAt when it starts again; zero means
	// unknown.
	Window   time.Duration
	ResetsAt time.Time
}

// Quota returns the QuotaReader of the profile ref's CLI, or an error wrapping ErrUnsupported.
func (r *Registry) Quota(ref string) (QuotaReader, error) {
	_, a, ok := r.Lookup(ref)
	if !ok {
		return nil, fmt.Errorf("%w: unknown profile %q", ErrUnsupported, ref)
	}
	q, ok := a.(QuotaReader)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot report its quota", ErrUnsupported, a.Name())
	}
	return q, nil
}
