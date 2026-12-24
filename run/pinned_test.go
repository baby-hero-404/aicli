package run

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/pintest"
	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/sandboxmock"
)

// resolverRuntime is a mock runtime that can name the binary a command would start.
type resolverRuntime struct {
	*sandboxmock.Runtime
	id    atomic.Value // string
	calls atomic.Int32
}

func (r *resolverRuntime) BinaryIdentity(context.Context, sandbox.CommandRequest, string) (string, error) {
	r.calls.Add(1)
	v, _ := r.id.Load().(string)
	return v, nil
}

func codexNoToolsReq(t *testing.T) Request {
	t.Helper()
	p, _ := profileset.Lookup("openai_codex_notools")
	return Request{Profile: "openai_codex_notools", Command: p.Command, Args: p.Args, Prompt: "hi", PromptViaStdin: true, Workspace: t.TempDir(), TaskID: "pin"}
}

func probes(rt *sandboxmock.Runtime) (n int) {
	for _, r := range rt.Requests() {
		if r.InternalProbe {
			n++
		}
	}
	return n
}

func TestRun_PinnedVersionIsVerifiedBeforeTheRun(t *testing.T) {
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools") + "\n"}, {Stdout: `{"type":"turn.completed"}`}}}
	if res, err := (&Runner{Runtime: rt}).Run(context.Background(), codexNoToolsReq(t)); err != nil || res.ToolVersions["codex"] != pintest.Version("openai_codex_notools") {
		t.Fatalf("pinned result = %+v, err = %v", res, err)
	}
	reqs := rt.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d runtime calls, want a probe then the run", len(reqs))
	}
	probe := reqs[0]
	if !probe.InternalProbe || strings.Join(probe.Command, " ") != "codex --version" || probe.Profile != "openai_codex_notools" ||
		probe.MaxOutputBytes == 0 || probe.Stdin != nil {
		t.Errorf("probe = %+v", probe)
	}
	if reqs[1].InternalProbe || len(reqs[1].Stdin) == 0 {
		t.Errorf("the run = %+v", reqs[1])
	}
}

func TestRun_PinnedVersionMismatchStopsBeforeTheStdin(t *testing.T) {
	for name, probe := range map[string]*sandbox.CommandResult{
		"other version": {Stdout: "codex-cli 0.178.0"},
		"unparsable":    {Stdout: "codex dev build"},
		"nonzero exit":  {Stdout: "codex-cli " + pintest.Version("openai_codex_notools"), ExitCode: 127},
		"killed":        {Stdout: "codex-cli " + pintest.Version("openai_codex_notools"), Killed: true, KillReason: sandbox.KillReasonOutputLimit},
	} {
		t.Run(name, func(t *testing.T) {
			rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{probe}}
			_, err := (&Runner{Runtime: rt}).Run(context.Background(), codexNoToolsReq(t))
			if !errors.Is(err, ErrVersionMismatch) {
				t.Fatalf("err = %v, want ErrVersionMismatch", err)
			}
			if n := len(rt.Requests()); n != 1 {
				t.Errorf("%d runtime calls: the prompt must not be sent after a failed check", n)
			}
		})
	}
}

func TestRun_PinnedVersionCacheFollowsTheBinaryIdentity(t *testing.T) {
	inner := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}, {Stdout: "ok"}, {Stdout: "ok"}, {Stdout: "codex-cli 0.178.0"}}}
	rt := &resolverRuntime{Runtime: inner}
	rt.id.Store("file-v1")
	runner := &Runner{Runtime: rt}
	run := func() error { _, err := runner.Run(context.Background(), codexNoToolsReq(t)); return err }

	if err := run(); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if got := probes(inner); got != 1 {
		t.Errorf("%d probes for an unchanged binary, want 1", got)
	}
	rt.id.Store("file-v2") // an upgrade in place
	if err := run(); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("after the binary changed: %v, want a fresh probe that finds 0.178.0", err)
	}
	if got := probes(inner); got != 2 {
		t.Errorf("%d probes, want 2", got)
	}
	// An empty identity means nothing may be cached.
	rt.id.Store("")
	inner.Results = []*sandbox.CommandResult{{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}, {Stdout: "ok"}}
	before := probes(inner)
	_ = run()
	_ = run()
	if got := probes(inner) - before; got != 2 {
		t.Errorf("%d probes with no identity, want one per run", got)
	}
}

func TestRun_RuntimeWithoutResolverProbesEveryCall(t *testing.T) {
	v, ok := &sandbox.CommandResult{Stdout: "codex-cli " + pintest.Version("openai_codex_notools")}, &sandbox.CommandResult{Stdout: "ok"}
	rt := &sandboxmock.Runtime{Results: []*sandbox.CommandResult{v, ok, v, ok, v, ok}}
	runner := &Runner{Runtime: rt}
	for i := 0; i < 3; i++ {
		if _, err := runner.Run(context.Background(), codexNoToolsReq(t)); err != nil {
			t.Fatal(err)
		}
	}
	if got := probes(rt); got != 3 {
		t.Errorf("%d probes, want 3", got)
	}
}

func TestRun_UnpinnedProfilesAreNotProbed(t *testing.T) {
	rt := &sandboxmock.Runtime{}
	if _, err := (&Runner{Runtime: rt}).Run(context.Background(), baseReq(t)); err != nil {
		t.Fatal(err)
	}
	if probes(rt) != 0 {
		t.Error("a profile without a pinned version was probed")
	}
}
