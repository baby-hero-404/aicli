package run

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/internal/sealed"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
)

// listerCLI is a CLI whose models are listed by asking "list" and reading "model NAME" lines up to
// "end".
type listerCLI struct {
	silent   bool // it needs no question
	evidence cli.ModelEvidence
}

func (listerCLI) Name() string                               { return "fake" }
func (listerCLI) OutputFormat([]string) cli.Format           { return cli.FormatText }
func (listerCLI) ParseVersion(b []byte) (string, bool)       { return cli.FirstVersion(b) }
func (l listerCLI) ModelEvidence(v string) cli.ModelEvidence { return evidenceFor(l.evidence, v) }
func (listerCLI) DetectAuthInvalid(window string) bool       { return strings.Contains(window, "sign in") }
func (l listerCLI) ModelProbe(string, int) cli.ModelProbe {
	return cli.ModelProbe{Args: []string{"serve"}, Dialogue: &listDialogue{silent: l.silent}}
}

func evidenceFor(e cli.ModelEvidence, version string) cli.ModelEvidence {
	if version == "1.0.0" {
		return e
	}
	return cli.ModelEvidence{}
}

type listDialogue struct {
	silent, done bool
	models       []model.Entry
}

func (d *listDialogue) Open() []byte {
	if d.silent {
		return nil
	}
	return []byte("hello\n")
}

func (d *listDialogue) Line(line []byte) ([]byte, bool, error) {
	s := string(line)
	switch {
	case s == "ready":
		return []byte("list\n"), false, nil
	case s == "end":
		d.done = true
		return nil, true, nil
	case strings.HasPrefix(s, "model "):
		d.models = append(d.models, model.Entry{ID: s[len("model "):]})
		return nil, false, nil
	}
	return nil, false, cli.ModelProbeFailure(cli.ModelProbeMalformed, "unknown line")
}

func (d *listDialogue) Result() (model.Listing, error) {
	if !d.done && !d.silent {
		return model.Listing{}, cli.ModelProbeFailure(cli.ModelProbeIncomplete, "no end")
	}
	return cli.CheckListing(model.Listing{Source: model.SourceLive, Models: d.models}, false)
}

// scriptRuntime answers --version and hands every other run to script.
type scriptRuntime struct {
	sandbox.Runtime
	version string
	script  func(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error)

	mu       sync.Mutex
	requests []sandbox.CommandRequest
}

func (r *scriptRuntime) Run(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	if req.Command[len(req.Command)-1] == "--version" {
		return &sandbox.CommandResult{Stdout: "fake " + r.version}, nil
	}
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	return r.script(ctx, req)
}

func fakeRunner(t *testing.T, a cli.Adapter, rt *scriptRuntime) *Runner {
	t.Helper()
	p := profile.Profile{
		CLI: a.Name(), Command: "fakecli", Role: profile.RoleAgent, Args: []string{"-p", profile.PromptFileInstruction}, CredentialProvider: "cli:fake",
		CredentialFiles: []string{".fake/auth.json"}, CredentialEnv: []string{"FAKE_API_KEY"}, StateDirs: []string{".fake"},
	}
	reg, err := cli.NewRegistry(sealed.New(), []cli.Adapter{a}, map[string]profile.Profile{"fake": p})
	if err != nil {
		t.Fatal(err)
	}
	return &Runner{Runtime: rt, CLIs: reg}
}

// server plays the CLI's side of the dialogue: it answers "hello" and "list", then exits at EOF.
func server(listing string) func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error) {
	return func(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		sc := bufio.NewScanner(req.StdinStream)
		for sc.Scan() {
			switch sc.Text() {
			case "hello":
				_, _ = io.WriteString(req.Output, "rea")
				_, _ = io.WriteString(req.Output, "dy\n")
			case "list":
				_, _ = io.WriteString(req.Output, listing)
				if !strings.HasSuffix(listing, "end\n") {
					return &sandbox.CommandResult{}, nil // it stops halfway
				}
			}
		}
		return &sandbox.CommandResult{}, nil
	}
}

func safe() cli.ModelEvidence { return cli.ModelEvidence{Safe: true} }

func TestListModels(t *testing.T) {
	const file = ".fake/auth.json"
	evidence := safe()
	evidence.Models = map[string]model.Entry{"a": {ContextWindow: model.Observe(int64(9))}}
	rt := &scriptRuntime{version: "1.0.0"}
	play := server("model a\nmodel b\nend\n")
	rt.script = func(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		res, err := play(ctx, req)
		res.UpdatedCredentialFiles = map[string]string{sandbox.HomeDir + "/" + file: "new"}
		return res, err
	}
	got, err := fakeRunner(t, listerCLI{evidence: evidence}, rt).ListModels(context.Background(), ModelsRequest{
		CLITarget: CLITarget{Profile: "fake", Image: "img", ToolVersions: map[string]string{"fake": "1.0.0"}},
		LeaseID:   "l1", CredentialFiles: map[string]string{file: "old"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.0.0" || got.Listing.Source != model.SourceLive || strings.Join(got.Listing.IDs(), ",") != "a,b" {
		t.Errorf("result = %+v", got)
	}
	if c := got.Listing.Models[0].ContextWindow; c.Value != 9 || c.Origin != model.Verified {
		t.Errorf("verified fact = %+v", c)
	}
	if got.UpdatedCredentialFiles[file] != "new" {
		t.Errorf("credentials = %v", got.UpdatedCredentialFiles)
	}

	if len(rt.requests) != 2 {
		t.Fatalf("%d runs, want --version and the probe", len(rt.requests))
	}
	if v := rt.requests[0]; len(v.CredentialFiles) > 0 || v.LeaseID != "" {
		t.Errorf("the version check got the login: %+v", v)
	}
	req := rt.requests[1]
	if strings.Join(req.Command, " ") != "fakecli serve" || req.LeaseID != "l1" || req.Image != "img" || req.NetworkMode != sandbox.NetworkModeBridge ||
		req.Timeout != DefaultModelsTimeout || req.MaxOutputBytes != DefaultModelsMaxOutput || len(req.SessionMounts) > 0 || req.StateDir != "" || req.Profile != "" {
		t.Errorf("probe request = %+v", req)
	}
	if _, err := os.Stat(req.Workspace); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the private workspace is still there: %v", err)
	}
}

func TestListModelsFailures(t *testing.T) {
	const file = ".fake/auth.json"
	updated := map[string]string{sandbox.HomeDir + "/" + file: "new"}
	hang := func(ctx context.Context, _ sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		<-ctx.Done()
		return &sandbox.CommandResult{ExitCode: 137, UpdatedCredentialFiles: updated}, ctx.Err()
	}
	ends := func(res sandbox.CommandResult, err error) func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		return func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error) {
			res.UpdatedCredentialFiles = updated
			return &res, err
		}
	}
	with := func(f func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error)) func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		return func(ctx context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
			res, err := f(ctx, req)
			res.UpdatedCredentialFiles = updated
			return res, err
		}
	}
	tests := []struct {
		name      string
		script    func(context.Context, sandbox.CommandRequest) (*sandbox.CommandResult, error)
		class     cli.ModelProbeClass
		is        error
		confirmed bool
	}{
		{"malformed", with(server("model a\n<html>secret</html>\nend\n")), cli.ModelProbeMalformed, nil, false},
		{"ends early", with(server("model a\n")), cli.ModelProbeIncomplete, nil, false},
		{"empty", with(server("end\n")), cli.ModelProbeEmpty, nil, false},
		{"hangs", hang, cli.ModelProbeTimeout, nil, false},
		{"idle", ends(sandbox.CommandResult{Killed: true, KillReason: sandbox.KillReasonIdleTimeout}, nil), cli.ModelProbeTimeout, nil, false},
		{"too much output", ends(sandbox.CommandResult{Killed: true, OutputLimitExceeded: true}, nil), cli.ModelProbeTooLarge, nil, false},
		{"exits with an error", ends(sandbox.CommandResult{ExitCode: 2, Stderr: "secret"}, nil), cli.ModelProbeFailed, nil, false},
		{"signed out", ends(sandbox.CommandResult{ExitCode: 1, Stderr: "please sign in"}, nil), cli.ModelProbeAuth, nil, true},
		{"daemon lost", ends(sandbox.CommandResult{}, errors.New("connection reset")), cli.ModelProbeFailed, nil, false},
		{"not stopped", ends(sandbox.CommandResult{}, errors.Join(context.DeadlineExceeded, sandbox.ErrNotStopped)), "", sandbox.ErrNotStopped, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt := &scriptRuntime{version: "1.0.0", script: tt.script}
			got, err := fakeRunner(t, listerCLI{evidence: safe()}, rt).ListModels(context.Background(), ModelsRequest{
				CLITarget: CLITarget{Profile: "fake"}, CredentialFiles: map[string]string{file: "old"}, Limits: ModelLimits{Timeout: 100 * time.Millisecond},
			})
			var pe *cli.ModelProbeError
			switch {
			case err == nil:
				t.Fatal("no error")
			case tt.is != nil && (!errors.Is(err, tt.is) || errors.As(err, &pe)):
				t.Errorf("err = %v", err)
			case tt.is == nil && (!errors.As(err, &pe) || pe.Class != tt.class):
				t.Errorf("err = %v, want class %s", err, tt.class)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("the error quotes the CLI: %v", err)
			}
			if got == nil || got.UpdatedCredentialFiles[file] != "new" || len(got.Listing.Models) > 0 || got.AuthInvalidConfirmed != tt.confirmed {
				t.Errorf("result = %+v, want the refreshed login and no list", got)
			}
		})
	}
}

// A probe is not known to be safe on a version nobody recorded, so the login stays untouched.
func TestListModelsNeedsEvidence(t *testing.T) {
	for _, version := range []string{"1.0.0", "1.0.1"} {
		t.Run(version, func(t *testing.T) {
			rt := &scriptRuntime{version: version, script: server("model a\nend\n")}
			r := fakeRunner(t, listerCLI{evidence: safe()}, rt)
			req := ModelsRequest{CLITarget: CLITarget{Profile: "fake"}}
			_, err := r.ListModels(context.Background(), req)
			if version == "1.0.0" {
				if err != nil {
					t.Errorf("recorded version: %v", err)
				}
				return
			}
			if cli.ModelProbeClassOf(err) != cli.ModelProbeUnverified || len(rt.requests) != 1 {
				t.Errorf("err = %v after %d runs", err, len(rt.requests))
			}
			req.AllowUnverified = true
			if _, err := r.ListModels(context.Background(), req); err != nil {
				t.Errorf("allowed by the host: %v", err)
			}
		})
	}
	// Of the real CLIs only these versions have a record.
	for _, tt := range []struct {
		ref, version string
		safe         bool
	}{{"openai_codex", "0.180.0", true}, {"openai_codex", "0.177.3", true}, {"openai_codex", "0.179.0", false}, {"antigravity", "1.6.1", true}, {"antigravity", "1.6.3", true}, {"antigravity", "1.6.2", false}, {"claude_code", "2.1.357", false}} {
		e, err := (&Runner{}).ModelEvidence(tt.ref, tt.version)
		if err != nil || e.Safe != tt.safe || e.AliasOnly || len(e.Efforts)+len(e.Models) > 0 {
			t.Errorf("%s: %+v, %v", tt.ref, e, err)
		}
	}
}

func TestListModelsUnsupported(t *testing.T) {
	r := fakeRunner(t, plainCLI{}, &scriptRuntime{version: "1.0.0"})
	if _, err := r.ListModels(context.Background(), ModelsRequest{CLITarget: CLITarget{Profile: "fake"}}); cli.ModelProbeClassOf(err) != cli.ModelProbeUnsupported || !errors.Is(err, cli.ErrUnsupported) {
		t.Errorf("err = %v", err)
	}
	if _, err := r.ListModels(context.Background(), ModelsRequest{CLITarget: CLITarget{Profile: "nope"}}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("unknown profile: %v", err)
	}
	if _, err := r.ListModels(context.Background(), ModelsRequest{CLITarget: CLITarget{Profile: "fake"}, CredentialEnv: map[string]string{"OTHER": "x"}}); err == nil {
		t.Error("an unknown credential variable was accepted")
	}
}

type plainCLI struct{}

func (plainCLI) Name() string                         { return "fake" }
func (plainCLI) OutputFormat([]string) cli.Format     { return cli.FormatText }
func (plainCLI) ParseVersion(b []byte) (string, bool) { return cli.FirstVersion(b) }

func TestListModelsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	rt := &scriptRuntime{version: "1.0.0", script: func(ctx context.Context, _ sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		cancel()
		<-ctx.Done()
		return &sandbox.CommandResult{}, ctx.Err()
	}}
	_, err := fakeRunner(t, listerCLI{evidence: safe()}, rt).ListModels(ctx, ModelsRequest{CLITarget: CLITarget{Profile: "fake"}})
	var pe *cli.ModelProbeError
	if !errors.Is(err, context.Canceled) || errors.As(err, &pe) {
		t.Errorf("err = %v", err)
	}
}

// A CLI that is asked nothing must see a closed stdin, and its last line may lack a newline.
func TestListModelsWithoutQuestions(t *testing.T) {
	rt := &scriptRuntime{version: "1.0.0", script: func(_ context.Context, req sandbox.CommandRequest) (*sandbox.CommandResult, error) {
		if req.StdinStream != nil || req.Stdin != nil {
			return nil, fmt.Errorf("stdin is open")
		}
		_, _ = io.WriteString(req.Output, "model a\nmodel b")
		return &sandbox.CommandResult{}, nil
	}}
	got, err := fakeRunner(t, listerCLI{silent: true, evidence: safe()}, rt).ListModels(context.Background(), ModelsRequest{CLITarget: CLITarget{Profile: "fake"}})
	if err != nil || len(got.Listing.Models) != 2 {
		t.Errorf("%+v, %v", got, err)
	}
}

// The real CLIs in the test image, with no login and no network.
func TestDockerListModelsSignedOut(t *testing.T) {
	if os.Getenv("AICLI_DOCKER_TESTS") != "1" {
		t.Skip("set AICLI_DOCKER_TESTS=1 to run Docker integration tests")
	}
	rt, err := dockerrt.New(dockerrt.Config{Image: os.Getenv("AICLI_TEST_IMAGE")})
	if err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]struct {
		class     cli.ModelProbeClass
		minModels int
	}{
		"openai_codex": {"", 5},
		"claude_code":  {"", 3},
		"antigravity":  {cli.ModelProbeAuth, 0},
	} {
		t.Run(ref, func(t *testing.T) {
			t.Parallel()
			got, err := (&Runner{Runtime: rt}).ListModels(context.Background(), ModelsRequest{
				CLITarget: CLITarget{Profile: ref, NetworkMode: sandbox.NetworkModeNone}, AllowUnverified: true,
			})
			if want.class != "" {
				if cli.ModelProbeClassOf(err) != want.class {
					t.Errorf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Listing.Models) < want.minModels || got.Listing.Source != model.SourceUnknown {
				t.Errorf("listing = %+v", got.Listing)
			}
		})
	}
}
