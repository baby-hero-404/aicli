package run

import (
	"encoding/base64"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/sandbox"
)

// result turns what the runtime returned into the run's Result.
func (c *call) result(out *sandbox.CommandResult, overlong int, err error) (*Result, error) {
	if c.sink != nil && c.sink.mismatch {
		// The run was cut short on purpose, so whatever the runtime returned is moot.
		const msg = "run: the CLI started a different session than the one to resume"
		return &Result{
			SessionMismatch: true, SessionID: c.sink.sessionID, ErrorKind: ErrorKindSessionMismatch, Error: msg, SafeError: msg,
			UpdatedCredentialFiles: refreshedLogin(c.layout.Home, out),
		}, notStopped(err)
	}
	if err != nil {
		// The CLI may have redeemed its token before it was stopped, so the new one must reach the
		// caller although the run failed.
		var res *Result
		if out != nil {
			res = &Result{
				ErrorKind: ErrorKindError, Error: "the run did not complete", SafeError: "the run did not complete",
				ExitCode: out.ExitCode, KillReason: stopReason(out, err), UpdatedCredentialFiles: refreshedLogin(c.layout.Home, out),
				Image: out.Image, NetworkMode: out.NetworkMode, ImageInfo: out.ImageInfo, ToolVersions: out.ToolVersions,
			}
		}
		return res, fmt.Errorf("run: sandbox run failed: %w", err)
	}
	var st *streamState
	if c.sink != nil {
		st = &streamState{completed: c.sink.completed, failed: c.sink.failed, skipped: c.sink.skipped + overlong,
			final: c.sink.final.String(), denied: c.sink.denied, diagnostic: c.sink.failureDetail(), forbiddenTool: stateless(c.named) && c.sink.otherTool}
	}
	res := classify(c.reg, c.req, c.layout.Home, out, c.quoted, st)
	res.Output, res.Command, res.FinalMessage = c.redactor.redact(res.Output), c.redactor.redact(res.Command), c.redactor.redact(res.FinalMessage)
	if c.prof.PinnedVersion != "" && res.ToolVersions[c.prof.CLI] == "" {
		versions := make(map[string]string, len(res.ToolVersions)+1)
		maps.Copy(versions, res.ToolVersions)
		versions[c.prof.CLI] = c.prof.PinnedVersion
		res.ToolVersions = versions
	}
	res.SchemaApplied = c.schemaApplied
	res.Images = out.Collected
	res.Image, res.NetworkMode, res.ImageInfo = out.Image, out.NetworkMode, out.ImageInfo
	if c.sink != nil {
		res.SessionID, res.ReportedModel, res.RateLimit = c.sink.sessionID, c.sink.model, c.sink.rateLimit
		res.UndecodableLines, res.OverlongLines = c.sink.skipped, overlong
		res.SkippedLines = res.UndecodableLines + res.OverlongLines
		if c.req.ResumeSessionID != "" && c.sink.sessionID == "" && !stoppedBeforeSession(res.ErrorKind) {
			res.SessionMismatch = true
			if !res.Success {
				return res, nil
			}
			const msg = "the CLI did not report the session ID of a resumed run"
			res.Success, res.ErrorKind, res.Error, res.SafeError = false, ErrorKindSessionMismatch, msg, msg
		}
	}
	return res, nil
}

// stoppedBeforeSession reports whether kind explains by itself why a resumed run named no session, such
// as a dead login: the session may still be there.
func stoppedBeforeSession(kind ErrorKind) bool {
	switch kind {
	case "", ErrorKindExit, ErrorKindTurnFailed, ErrorKindIncompleteStream:
		return false
	}
	return true
}

// toolNotAllowed is the error of a run that used a tool although its profile has none, or only others.
const toolNotAllowed = "the CLI used a tool that its profile does not allow"

// stateless reports whether p answers one prompt and keeps nothing: every tool is off but p.OnlyTools.
func stateless(p profile.Profile) bool { return p.NoTools || p.Role == profile.RoleImage }

// streamState is what the event stream of a structured run reported.
type streamState struct {
	diagnostic        string
	forbiddenTool     bool
	completed, failed bool
	skipped           int
	final             string
	denied            int
}

// classify works out how a run ended. st is nil unless the run's stdout was an event stream;
// st.completed means the CLI's event stream reported a
// successful turn: with a clean exit as well, the output is the assistant's own text and tool
// output (a reply about HTTP 429 or "401 Unauthorized"), so the failure signatures are not
// searched for in it.
//
// With a stream, a repeated stdout line is normal, so the post-run loop check looks at stderr
// only, as the runtime's live watchdog does; and success additionally needs a completed turn
// and no undecodable line, so a truncated stream is never taken for a finished one.
func classify(reg *cli.Registry, req Request, home string, out *sandbox.CommandResult, quotedCommand string, st *streamState) *Result {
	structured := st != nil
	streamCompleted := st != nil && st.completed
	combined, files := extractCaptured(joinOutput(out.Stdout, out.Stderr))
	telemetry, telemetryOK := ParseTelemetry(combined)

	loopSource := combined
	if structured {
		loopSource = out.Stderr
	}
	// The runtime knows why it stopped the command; the output is only searched when it did not.
	reason := out.KillReason
	if !out.Killed {
		reason = ""
		if DetectLoop(loopSource) {
			reason = sandbox.KillReasonLoopDetected
		}
	}
	killed := out.Killed || reason != ""
	cleanSuccess := streamCompleted && !st.failed && st.skipped == 0 && out.ExitCode == 0 && !killed
	diagnostics := combined
	if structured {
		diagnostics = joinOutput(st.diagnostic, out.Stderr)
	}
	var confidence rules.AuthInvalidConfidence
	var quota bool
	var cooldown time.Duration
	if !cleanSuccess {
		confidence = reg.DetectAuthInvalid(req.Profile, diagnostics)
		// Auth failure is permanent while quota is transient, so it wins when both match: a
		// quota cooldown must not mask a credential that will never work.
		if confidence == rules.AuthInvalidNone {
			quota, cooldown = reg.DetectQuotaExceeded(req.Profile, diagnostics, out.ExitCode)
		}
	}
	scope := cli.QuotaScopeUnknown
	if quota {
		scope = reg.QuotaScope(req.Profile, diagnostics)
	}
	authInvalid := confidence != rules.AuthInvalidNone
	confirmed := confidence == rules.AuthInvalidConfirmed
	// Checked regardless of exit code: some CLIs print a question and exit 0.
	awaiting := !cleanSuccess && !killed && !authInvalid && rules.DetectAwaitingInput(lastNonEmptyLine(diagnostics))

	incomplete := structured && (!st.completed || st.failed || st.skipped > 0 || st.forbiddenTool)
	res := &Result{
		Success:  out.ExitCode == 0 && !killed && !out.OutputLimitExceeded && !awaiting && !authInvalid && !incomplete,
		ExitCode: out.ExitCode,
		Output:   RedactSecrets(combined),
		Command:  RedactSecrets(quotedCommand),

		KillReason: reason, LoopKilled: reason == sandbox.KillReasonLoopDetected, IdleTimeoutHit: reason == sandbox.KillReasonIdleTimeout,
		QuotaExceeded: quota, QuotaCooldown: cooldown, QuotaScope: scope,
		AuthInvalid: authInvalid, AuthInvalidConfirmed: confirmed,
		AwaitingInput: awaiting, Files: files,
		UpdatedCredentialFiles: relativeToHome(home, out.UpdatedCredentialFiles),
		OutputTruncated:        out.OutputTruncated, OutputLimitExceeded: out.OutputLimitExceeded,
		ToolVersions: out.ToolVersions,
	}
	if st != nil {
		res.TurnCompleted = st.completed
		res.FinalMessage = RedactSecrets(strings.TrimSpace(st.final))
		res.ToolsDenied = st.denied
	}
	if telemetryOK {
		res.Telemetry = &telemetry
	}
	// The error is a fixed sentence per kind: it never carries the CLI's own output, which can
	// hold a prompt, a token or a customer's data. The output is in Result.Output for callers
	// that handle it deliberately.
	switch {
	case out.OutputLimitExceeded:
		res.ErrorKind, res.Error = ErrorKindOutputLimit, "output exceeded the size limit; killed"
	case reason == sandbox.KillReasonIdleTimeout:
		res.ErrorKind, res.Error = ErrorKindIdleTimeout, "no stdout/stderr activity within the idle timeout; killed as stalled"
	case reason == sandbox.KillReasonOOM:
		res.ErrorKind, res.Error = ErrorKindOutOfMemory, "the sandbox ran out of memory; killed"
	case reason == sandbox.KillReasonLoopDetected:
		res.ErrorKind, res.Error = ErrorKindLoop, "repeated error output detected; killed as a stuck loop"
	case killed:
		res.ErrorKind, res.Error = ErrorKindError, "the runtime stopped the run"
	case structured && st.forbiddenTool:
		res.ErrorKind, res.Error = ErrorKindError, toolNotAllowed
	case confirmed:
		res.ErrorKind, res.Error = ErrorKindAuth, "credential not authenticated (permanent, will not retry)"
	case authInvalid:
		res.ErrorKind, res.Error = ErrorKindAuth, "possible auth failure, unconfirmed signature (will retry)"
	case quota:
		res.ErrorKind, res.Error = ErrorKindQuota, "rate limit or quota exceeded (will cool down and retry)"
	case awaiting:
		res.ErrorKind, res.Error = ErrorKindAwaitingInput, "process appears to be waiting for input"
	case out.ExitCode != 0:
		res.ErrorKind, res.Error = ErrorKindExit, fmt.Sprintf("cli exited with status %d%s", out.ExitCode, exitReason(out.ExitCode))
	case incomplete && st.skipped > 0:
		res.ErrorKind, res.Error = ErrorKindIncompleteStream, fmt.Sprintf("the event stream had %d line(s) that could not be decoded", st.skipped)
	case incomplete && st.failed:
		res.ErrorKind, res.Error = ErrorKindTurnFailed, "the CLI reported a failed turn"
	case incomplete:
		res.ErrorKind, res.Error = ErrorKindIncompleteStream, "the event stream ended without a completed turn"
	}
	res.SafeError = res.Error
	return res
}

func exitReason(code int) string {
	switch code {
	case 126:
		return " (command cannot execute: permission denied)"
	case 127:
		return " (command not found)"
	case 130:
		return " (terminated by SIGINT)"
	case 137:
		return " (killed by SIGKILL; it may have run out of memory)"
	case 139:
		return " (segmentation fault)"
	case 143:
		return " (terminated by SIGTERM)"
	}
	return ""
}

// extractCaptured pulls capture blocks out of combined output, returning the output without
// them and the decoded files keyed by requested path.
func extractCaptured(combined string) (string, map[string]string) {
	files := make(map[string]string)
	for {
		start := strings.Index(combined, captureStart)
		if start < 0 {
			break
		}
		end := strings.Index(combined[start:], captureEnd)
		if end < 0 {
			break
		}
		end += start
		block := combined[start+len(captureStart) : end]
		rel, encoded := block, ""
		if nl := strings.IndexByte(block, '\n'); nl >= 0 {
			rel, encoded = block[:nl], block[nl+1:]
		}
		rel, encoded = strings.TrimSpace(rel), strings.TrimSpace(encoded)
		if rel != "" && encoded != "" {
			if decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(encoded, "\n", "")); err == nil {
				files[rel] = string(decoded)
			}
		}
		combined = combined[:start] + combined[end+len(captureEnd):]
	}
	if len(files) == 0 {
		return combined, nil
	}
	return combined, files
}

func joinOutput(stdout, stderr string) string {
	if strings.TrimSpace(stderr) == "" {
		return stdout
	}
	if stdout == "" {
		return stderr
	}
	return stdout + "\n" + stderr
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}
