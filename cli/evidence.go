package cli

// Evidence is what was recorded about one profile on one exact CLI version. The zero value means that
// nothing was, which is not the same as knowing that it fails.
type Evidence struct {
	// Text: the profile answered a prompt from stdin while canary files, tools and tool servers stayed
	// untouched. AnyModel: the CLI itself was shown to enforce this, whatever model answers.
	Text, AnyModel bool
	// Agent: a job with tools ran unattended in the sandbox. Stream: its event stream was decoded.
	Agent, Stream bool
	// Schema: an output schema was delivered. Resume: a session was continued, and ResumeOtherLogin
	// that this works after another login took over the session's files.
	Schema, Resume, ResumeOtherLogin bool
	// APIKey says that all of this also holds for a login that is an API key. Without it the records are
	// of runs with login files only.
	APIKey bool
	// ResumeModel and ResumeEffort: a session was continued with another model, or another effort, than
	// it was started with.
	ResumeModel, ResumeEffort bool
}

// Evidencer holds the reviewed records of an adapter. They never carry over to another version.
type Evidencer interface {
	Evidence(profileRef, version string) Evidence
}

// Evidence returns what is recorded for the profile ref at version; nothing when its adapter keeps no
// records, or when the profile is pinned to another version, on which alone it runs.
func (r *Registry) Evidence(ref, version string) Evidence {
	if p, a, ok := r.Lookup(ref); ok && version != "" && (p.PinnedVersion == "" || p.PinnedVersion == version) {
		if e, ok := a.(Evidencer); ok {
			return e.Evidence(ref, version)
		}
	}
	return Evidence{}
}

// QuotaScoper tells what a quota message covers, for a CLI that says so.
type QuotaScoper interface {
	// QuotaScope is asked about output in which DetectQuota found a limit.
	QuotaScope(combined string) QuotaScope
}
