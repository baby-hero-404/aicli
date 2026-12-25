package cli

import (
	"errors"
	"fmt"

	"github.com/baby-hero-404/aicli/model"
)

// ModelLister asks the CLI which models it offers, without running one.
type ModelLister interface {
	// ModelEvidence returns what was recorded for exactly this CLI version. The zero value means
	// nothing was: the probe is not known to be safe with a real login, and its answer proves nothing.
	ModelEvidence(version string) ModelEvidence
	// ModelProbe returns the probe for a CLI version. It must need no prompt, workspace or tool.
	ModelProbe(version string, maxPages int) ModelProbe
}

// ModelEvidence is the reviewed record of one CLI version. It never carries over to another one.
type ModelEvidence struct {
	// Safe means the probe was seen to run no model and to leave the login usable. Without it the
	// probe only runs when the host asks for that explicitly.
	Safe bool
	// Efforts maps the CLI's effort levels that were seen to reach the model's request to the canonical
	// scale. A level that is not listed keeps only its own name. Which ones a model has is up to its entry.
	Efforts map[string]model.Effort
	// Models holds verified facts by model ID. They fill in what the CLI does not report.
	Models map[string]model.Entry
	// AliasOnly means this version accepts only the aliases of its models.
	AliasOnly bool
}

// SameEfforts is ModelEvidence.Efforts of a CLI whose levels have the names of the canonical scale.
func SameEfforts() map[string]model.Effort {
	out := map[string]model.Effort{}
	for _, e := range model.Efforts() {
		out[string(e)] = e
	}
	return out
}

// ModelProbe is one run of a CLI that answers which models there are.
type ModelProbe struct {
	// Args follow the CLI's command name.
	Args []string
	// Dialogue drives the run. It serves one run only.
	Dialogue ModelDialogue
}

// Dialogue is a conversation with a CLI that answers questions about a login. The runner calls Open
// once, then Line for each line of stdout until it is done or fails.
type Dialogue interface {
	// Open returns what to write to stdin first; nil when the CLI is asked nothing on stdin.
	Open() []byte
	// Line takes one line of stdout and returns what to write next. done ends the dialogue: stdin is
	// closed so that the CLI exits.
	Line(line []byte) (reply []byte, done bool, err error)
}

// ModelDialogue is the conversation with the CLI during one ModelProbe.
type ModelDialogue interface {
	Dialogue
	// Result returns the complete list, or a *ModelProbeError. It is called after the CLI has exited
	// with status 0.
	Result() (model.Listing, error)
}

// ModelProbeClass says why a list, or a quota reading, could not be obtained. It is safe to store and show.
type ModelProbeClass string

// Values of ModelProbeClass.
const (
	// ModelProbeUnsupported: the CLI or runtime cannot list models. ModelProbeUnverified: nothing is recorded for this
	// CLI version, so the probe did not run.
	ModelProbeUnsupported ModelProbeClass = "unsupported"
	ModelProbeUnverified  ModelProbeClass = "unverified"
	// ModelProbeFailed: the CLI could not be run or exited with an error.
	ModelProbeFailed   ModelProbeClass = "failed"
	ModelProbeTimeout  ModelProbeClass = "timeout"
	ModelProbeTooLarge ModelProbeClass = "too_large"
	// ModelProbeMalformed: the answer is not what this CLI version is known to print, repeats a
	// model, or loops. ModelProbeIncomplete: it ended early. ModelProbeEmpty: it lists nothing, and
	// nothing proves that the account has no models.
	ModelProbeMalformed  ModelProbeClass = "malformed"
	ModelProbeIncomplete ModelProbeClass = "incomplete"
	ModelProbeEmpty      ModelProbeClass = "empty"
	// ModelProbeAuth: the CLI says the login does not work, or asked for new tokens. It is a
	// suspicion, not a proof.
	ModelProbeAuth ModelProbeClass = "auth"
	// ModelProbeVersion: the program that answered is not the version that was asked.
	ModelProbeVersion ModelProbeClass = "version_mismatch"
)

// ModelProbeError is a failed probe, of the models or the quota. Its text never contains CLI output.
type ModelProbeError struct {
	Class  ModelProbeClass
	Detail string // a fixed sentence
	Err    error  // the cause, if there is one besides the CLI's answer
}

func (e *ModelProbeError) Error() string {
	s := "cli: ask about a login: " + string(e.Class)
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *ModelProbeError) Unwrap() error { return e.Err }

// ModelProbeFailure returns a *ModelProbeError with a fixed detail.
func ModelProbeFailure(class ModelProbeClass, detail string) error {
	return &ModelProbeError{Class: class, Detail: detail}
}

// CheckListing finishes a dialogue's result: a list must be valid, and an empty one is a failure
// unless emptyProven says that this version signals "no models" in a recorded way.
func CheckListing(l model.Listing, emptyProven bool) (model.Listing, error) {
	if err := l.Validate(); err != nil {
		return model.Listing{}, &ModelProbeError{Class: ModelProbeMalformed, Err: err}
	}
	if len(l.Models) == 0 && !emptyProven {
		return model.Listing{}, ModelProbeFailure(ModelProbeEmpty, "the CLI listed no models")
	}
	return l, nil
}

// ModelProbeClassOf returns err's class; ModelProbeFailed for any other error.
func ModelProbeClassOf(err error) ModelProbeClass {
	var pe *ModelProbeError
	if errors.As(err, &pe) {
		return pe.Class
	}
	return ModelProbeFailed
}

// Models returns the ModelLister of the profile ref's CLI, or an error wrapping ErrUnsupported.
func (r *Registry) Models(ref string) (ModelLister, error) {
	_, a, ok := r.Lookup(ref)
	if !ok {
		return nil, fmt.Errorf("%w: unknown profile %q", ErrUnsupported, ref)
	}
	l, ok := a.(ModelLister)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot list its models", ErrUnsupported, a.Name())
	}
	return l, nil
}
