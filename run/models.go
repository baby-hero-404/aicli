package run

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/rules"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Defaults of ModelLimits.
const (
	DefaultModelsTimeout   = 60 * time.Second
	DefaultModelsMaxOutput = 2 << 20
	DefaultModelsMaxPages  = 20
	// modelsExitGrace is how long a CLI may take to exit once it has answered and its stdin is closed.
	modelsExitGrace = 10 * time.Second
)

// ModelLimits bound one ListModels probe; zero values mean the defaults.
type ModelLimits struct {
	Timeout        time.Duration
	MaxOutputBytes int64
	MaxPages       int
}

// WithDefaults returns l with its zero values replaced.
func (l ModelLimits) WithDefaults() ModelLimits {
	if l.Timeout <= 0 {
		l.Timeout = DefaultModelsTimeout
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = DefaultModelsMaxOutput
	}
	if l.MaxPages <= 0 {
		l.MaxPages = DefaultModelsMaxPages
	}
	return l
}

// CLITarget names the CLI installation a probe runs, chosen by trusted code like the fields of the
// same names in Request.
type CLITarget struct {
	Profile      string
	Image        string
	NetworkMode  string
	ToolVersions map[string]string
}

// ModelsRequest asks a CLI about one login: its models or its quota.
type ModelsRequest struct {
	// CLITarget says which CLI runs. The CLI can only list a login's models with the network, so an
	// empty NetworkMode means bridge.
	CLITarget
	// CredentialFiles, CredentialEnv and LeaseID are those of Request. The caller must hold the
	// login exclusively: the CLI may refresh its token.
	CredentialFiles map[string]string
	CredentialEnv   map[string]string
	LeaseID         string
	// AllowUnverified runs the probe on a CLI version for which nothing is recorded (see
	// cli.ModelEvidence.Safe).
	AllowUnverified bool
	Limits          ModelLimits
}

// ModelsResult is what a probe learned.
type ModelsResult struct {
	// Version is the exact CLI version that ran.
	Version string
	Listing model.Listing
	// UpdatedCredentialFiles are the login files the CLI rewrote. They are returned beside an error
	// too, and must be stored: the token they replace may be spent.
	UpdatedCredentialFiles map[string]string
	// AuthInvalidConfirmed is true when the CLI said, in its own way, that the login is dead.
	AuthInvalidConfirmed bool
}

// CLIVersion returns the exact version of the CLI a target runs. It needs no login. The answer is
// cached as long as the runtime says that the program is the same.
func (r *Runner) CLIVersion(ctx context.Context, t CLITarget) (string, error) {
	reg, err := r.registry()
	if err != nil {
		return "", err
	}
	p, adapter, ok := reg.Lookup(t.Profile)
	if !ok {
		return "", fmt.Errorf("%w: unknown profile %q", ErrInvalidRequest, t.Profile)
	}
	req, cleanup, err := isolated(t, p.Command)
	if err != nil {
		return "", err
	}
	defer cleanup()
	layout, err := r.layout(req)
	if err != nil {
		return "", err
	}
	return r.probeVersion(ctx, versionProbe(req, t.Profile, layout), t.Profile, adapter)
}

// ModelEvidence returns what is recorded about listing models with a profile's CLI at version, or an
// error wrapping cli.ErrUnsupported when the CLI cannot do it.
func (r *Runner) ModelEvidence(profileRef, version string) (cli.ModelEvidence, error) {
	reg, err := r.registry()
	if err != nil {
		return cli.ModelEvidence{}, err
	}
	l, err := reg.Models(profileRef)
	if err != nil {
		return cli.ModelEvidence{}, err
	}
	return l.ModelEvidence(version), nil
}

// ListModels asks the CLI which models the login may use. No model runs, and the CLI gets no prompt,
// a fresh private workspace and HOME, and no session. A failure is a *cli.ModelProbeError, unless
// ctx ended, the request is invalid or the process may still be running (sandbox.ErrNotStopped). The
// result can be non-nil beside an error: see ModelsResult.UpdatedCredentialFiles.
func (r *Runner) ListModels(ctx context.Context, req ModelsRequest) (*ModelsResult, error) {
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	p, _, ok := reg.Lookup(req.Profile)
	if !ok {
		return nil, fmt.Errorf("%w: unknown profile %q", ErrInvalidRequest, req.Profile)
	}
	lister, err := reg.Models(req.Profile)
	if err != nil {
		return nil, &cli.ModelProbeError{Class: cli.ModelProbeUnsupported, Err: err}
	}
	version, err := r.askedVersion(ctx, reg, req)
	if err != nil {
		return nil, err
	}
	out := &ModelsResult{Version: version}
	evidence := lister.ModelEvidence(version)
	if !evidence.Safe && !req.AllowUnverified {
		return out, cli.ModelProbeFailure(cli.ModelProbeUnverified, "listing models is not verified for this CLI version")
	}

	limits := req.Limits.WithDefaults()
	probe := lister.ModelProbe(version, limits.MaxPages)
	if out.UpdatedCredentialFiles, out.AuthInvalidConfirmed, err = r.converse(ctx, reg, p, req, limits, probe.Args, probe.Dialogue); err != nil {
		return out, err
	}
	listing, err := probe.Dialogue.Result()
	if err != nil {
		return out, err
	}
	for i, e := range listing.Models {
		if meta, ok := evidence.Models[e.ID]; ok {
			listing.Models[i] = e.Supplement(meta)
		}
	}
	out.Listing = listing
	return out, nil
}

// QuotaResult is one reading of a login's quota.
type QuotaResult struct {
	// Version is the exact CLI version that ran.
	Version string
	Limits  []cli.QuotaLimit
	// UpdatedCredentialFiles are as in ModelsResult.
	UpdatedCredentialFiles map[string]string
}

// QuotaVerified reports whether ReadQuota may ask a profile's CLI at version. The error wraps
// cli.ErrUnsupported when the CLI cannot report its quota at all.
func (r *Runner) QuotaVerified(profileRef, version string) (bool, error) {
	reg, err := r.registry()
	if err != nil {
		return false, err
	}
	q, err := reg.Quota(profileRef)
	if err != nil {
		return false, err
	}
	return q.QuotaVerified(version), nil
}

// ReadQuota asks the CLI how much of the login's quota is used. It runs and fails like ListModels;
// req.Limits.MaxPages has no meaning.
func (r *Runner) ReadQuota(ctx context.Context, req ModelsRequest) (*QuotaResult, error) {
	reg, err := r.registry()
	if err != nil {
		return nil, err
	}
	p, _, ok := reg.Lookup(req.Profile)
	if !ok {
		return nil, fmt.Errorf("%w: unknown profile %q", ErrInvalidRequest, req.Profile)
	}
	reader, err := reg.Quota(req.Profile)
	if err != nil {
		return nil, &cli.ModelProbeError{Class: cli.ModelProbeUnsupported, Err: err}
	}
	version, err := r.askedVersion(ctx, reg, req)
	if err != nil {
		return nil, err
	}
	out := &QuotaResult{Version: version}
	if !reader.QuotaVerified(version) && !req.AllowUnverified {
		return out, cli.ModelProbeFailure(cli.ModelProbeUnverified, "reading the quota is not verified for this CLI version")
	}
	probe := reader.QuotaProbe(version)
	if out.UpdatedCredentialFiles, _, err = r.converse(ctx, reg, p, req, req.Limits.WithDefaults(), probe.Args, probe.Dialogue); err != nil {
		return out, err
	}
	out.Limits, err = probe.Dialogue.Limits()
	return out, err
}

// askedVersion checks req's login and returns the version of the CLI that a probe would run.
func (r *Runner) askedVersion(ctx context.Context, reg *cli.Registry, req ModelsRequest) (string, error) {
	if err := checkCredentialEnv(reg, Request{Profile: req.Profile, CredentialEnv: req.CredentialEnv}); err != nil {
		return "", err
	}
	version, err := r.CLIVersion(ctx, req.CLITarget)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &cli.ModelProbeError{Class: cli.ModelProbeFailed, Detail: "the CLI's version is unknown", Err: err}
	}
	return version, nil
}

// converse runs the CLI once with nothing but the login and lets d talk to it. It returns the login
// files the CLI rewrote, beside an error too, and whether the CLI said that the login is dead.
func (r *Runner) converse(ctx context.Context, reg *cli.Registry, p profile.Profile, req ModelsRequest, limits ModelLimits, args []string, d cli.Dialogue) (updated map[string]string, dead bool, err error) {
	base, cleanup, err := isolated(req.CLITarget, p.Command)
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	layout, err := r.layout(base)
	if err != nil {
		return nil, false, err
	}
	_, env, err := sessionLayout(Request{Profile: req.Profile}, layout, reg)
	if err != nil {
		return nil, false, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	talk := newDialogue(d, cancel)
	cr := sandbox.CommandRequest{
		TaskID: base.TaskID, LeaseID: req.LeaseID, Workspace: base.Workspace, Image: req.Image,
		NetworkMode: req.NetworkMode, ToolVersions: req.ToolVersions,
		Command: append([]string{p.Command}, args...), Env: env,
		CredentialFiles: credentialTargets(layout.Home, req.CredentialFiles),
		CredentialEnv:   req.CredentialEnv, CredentialProfile: req.Profile,
		Timeout: limits.Timeout, IdleTimeout: limits.Timeout, MaxOutputBytes: limits.MaxOutputBytes,
		StructuredStdout: true, Output: talk, InternalProbe: true,
	}
	if cr.NetworkMode == sandbox.NetworkModeDefault {
		cr.NetworkMode = sandbox.NetworkModeBridge
	}
	if first := d.Open(); first != nil {
		talk.stdin.Write(first)
		cr.StdinStream = talk.stdin
	}
	res, runErr := r.Runtime.Run(runCtx, cr)
	dialogueErr := talk.finish(runErr == nil && res.ExitCode == 0 && !res.Killed)
	updated = refreshedLogin(layout.Home, res)

	switch {
	case notStopped(runErr) != nil:
		return updated, false, notStopped(runErr)
	case ctx.Err() != nil:
		return updated, false, ctx.Err()
	case res != nil && res.OutputLimitExceeded:
		return updated, false, cli.ModelProbeFailure(cli.ModelProbeTooLarge, "the CLI printed too much")
	case dialogueErr != nil:
		return updated, false, dialogueErr
	case errors.Is(runErr, context.DeadlineExceeded), errors.Is(runErr, context.Canceled), // the latter: it did not exit
		res != nil && res.KillReason == sandbox.KillReasonIdleTimeout:
		return updated, false, cli.ModelProbeFailure(cli.ModelProbeTimeout, "the CLI did not finish in time")
	case runErr != nil:
		return updated, false, &cli.ModelProbeError{Class: cli.ModelProbeFailed, Detail: "the CLI could not run", Err: runErr}
	case res.Killed || res.ExitCode != 0:
		if level := reg.DetectAuthInvalid(req.Profile, joinOutput(res.Stdout, res.Stderr)); level != rules.AuthInvalidNone {
			return updated, level == rules.AuthInvalidConfirmed, cli.ModelProbeFailure(cli.ModelProbeAuth, "the CLI says that nobody is signed in")
		}
		return updated, false, cli.ModelProbeFailure(cli.ModelProbeFailed, "the CLI ended with an error")
	}
	return updated, false, nil
}

// isolated returns the base of a request that touches nothing but a private, empty workspace.
func isolated(t CLITarget, command string) (Request, func(), error) {
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Request{}, nil, fmt.Errorf("run: task id: %w", err)
	}
	workspace, err := os.MkdirTemp("", "aicli-probe-")
	if err != nil {
		return Request{}, nil, fmt.Errorf("run: probe workspace: %w", err)
	}
	return Request{
		Profile: t.Profile, Command: command, Workspace: workspace, TaskID: "probe-" + hex.EncodeToString(id[:]),
		Image: t.Image, NetworkMode: t.NetworkMode, ToolVersions: t.ToolVersions,
	}, func() { _ = os.RemoveAll(workspace) }, nil
}

// dialogue feeds a CLI's stdout to a cli.ModelDialogue and its replies back to stdin. It is the
// io.Writer the runtime copies stdout to.
type dialogue struct {
	stdin  *replies
	cancel context.CancelFunc

	mu    sync.Mutex
	d     cli.Dialogue
	buf   []byte
	over  bool // nothing more is read
	err   error
	timer *time.Timer
}

func newDialogue(d cli.Dialogue, cancel context.CancelFunc) *dialogue {
	return &dialogue{d: d, cancel: cancel, stdin: newReplies()}
}

// Write implements io.Writer. It never fails and never blocks on the CLI. The runtime's output limit
// bounds the buffer.
func (t *dialogue) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over {
		return len(b), nil
	}
	t.buf = append(t.buf, b...)
	for !t.over {
		line, rest, found := bytes.Cut(t.buf, []byte("\n"))
		if !found {
			break
		}
		t.buf = rest
		t.line(line)
	}
	return len(b), nil
}

func (t *dialogue) line(line []byte) {
	if len(bytes.TrimSpace(line)) == 0 {
		return
	}
	reply, done, err := t.d.Line(line)
	if err != nil || done {
		t.over, t.err = true, err
		// The CLI exits by itself when its input ends, so that it can finish writing its login.
		t.stdin.Close()
		t.timer = time.AfterFunc(modelsExitGrace, t.cancel)
		return
	}
	t.stdin.Write(reply)
}

// finish ends the dialogue after the run and returns why it failed, if it did. After a clean exit
// the last line counts even without a newline; otherwise it may have been cut.
func (t *dialogue) finish(clean bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if clean && !t.over && len(t.buf) > 0 {
		t.line(t.buf)
	}
	t.over = true
	if t.timer != nil {
		t.timer.Stop()
	}
	t.stdin.Close()
	return t.err
}

// replies is a queue that is written without blocking and read as a stream.
type replies struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	closed bool
}

func newReplies() *replies {
	r := &replies{}
	r.cond = sync.NewCond(&r.mu)
	return r
}

func (r *replies) Write(b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.buf = append(r.buf, b...)
		r.cond.Broadcast()
	}
}

func (r *replies) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.cond.Broadcast()
}

// Read implements io.Reader.
func (r *replies) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(r.buf) == 0 && !r.closed {
		r.cond.Wait()
	}
	if len(r.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// Evidence returns what is recorded about a profile on one CLI version.
func (r *Runner) Evidence(profileRef, version string) cli.Evidence {
	reg, err := r.registry()
	if err != nil {
		return cli.Evidence{}
	}
	return reg.Evidence(profileRef, version)
}

// Adapter returns the adapter of a profile's CLI, or nil for an unknown profile.
func (r *Runner) Adapter(profileRef string) cli.Adapter {
	reg, err := r.registry()
	if err != nil {
		return nil
	}
	_, a, _ := reg.Lookup(profileRef)
	return a
}
