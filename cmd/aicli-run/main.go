// Command aicli-run runs one headless turn of a CLI profile in a hardened container, with the
// invoking user's login for that CLI injected, and leaves the output and a small result file.
//
//	aicli-run --profile openai_codex --workspace /abs/ws --prompt-file prompt.md --out out/ \
//	    [--image IMG] [--tool-version codex=0.175.0] [--timeout 30m] [--idle-timeout 5m] \
//	    [--pids-limit 512] [--write-back] [--session-dir /abs/dir] -- exec --json -m MODEL -
//
// Everything after "--" replaces the profile's arguments. The prompt is fed to the CLI on stdin
// unless an argument contains {prompt_file}. Only the files the profile lists as CredentialFiles
// are read from HOME, HOME is never mounted, and no credential content is written to the output.
//
// --session-dir keeps the profile's state directories (for codex, ~/.codex) in a host directory
// between runs, so a later run can resume an earlier session. The login files are removed from
// that directory before and after every run; the rest of the state is not scrubbed.
//
// Exit status: 0 the run succeeded; 1 the run happened but did not succeed (or could not
// complete); 2 usage or pre-flight error, before any container is created.
//
// In the output directory: trace.log (the CLI's combined output, redacted) and run.json.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/baby-hero-404/aicli/profile"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/sandbox"
	dockerrt "github.com/baby-hero-404/aicli/sandbox/docker"
	"github.com/baby-hero-404/aicli/toolchain"
)

const (
	exitOK       = 0
	exitRunFail  = 1
	exitUsageErr = 2

	defaultPidsLimit = 512
	rawTraceName     = ".trace.raw"
	traceName        = "trace.log"
	resultName       = "run.json"
)

// deps are the parts of the environment the command reads, replaceable in tests.
type deps struct {
	newRuntime func(cfg dockerrt.Config) (sandbox.Runtime, error)
	home       func() (string, error)
	commit     func() commitInfo
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runCommand(ctx, os.Args[1:], os.Stdout, os.Stderr, deps{
		newRuntime: newDockerRuntime,
		home:       os.UserHomeDir,
		commit:     buildCommit,
	}))
}

// dockerConfig is the container hardening every aicli-run container gets.
func dockerConfig(image string, pidsLimit int64) dockerrt.Config {
	return dockerrt.Config{
		Image:       image,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		PidsLimit:   pidsLimit,
	}
}

// newDockerRuntime connects to Docker and wraps it so host-installed CLI versions are mounted.
func newDockerRuntime(cfg dockerrt.Config) (sandbox.Runtime, error) {
	docker, err := dockerrt.New(cfg)
	if err != nil {
		return nil, err
	}
	return toolchain.WrapDefault(docker)
}

type commitInfo struct {
	Revision string `json:"revision,omitempty"`
	Modified bool   `json:"modified,omitempty"`
}

func buildCommit() commitInfo {
	var c commitInfo
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				c.Revision = s.Value
			case "vcs.modified":
				c.Modified = s.Value == "true"
			}
		}
	}
	return c
}

// toolVersions is a repeatable flag of tool=version pairs.
type toolVersions map[string]string

func (t toolVersions) String() string { return fmt.Sprint(map[string]string(t)) }

func (t toolVersions) Set(v string) error {
	tool, version, ok := strings.Cut(v, "=")
	if !ok || tool == "" || version == "" {
		return fmt.Errorf("want tool=version, got %q", v)
	}
	t[tool] = version
	return nil
}

type options struct {
	profile, workspace, promptFile, out, image string
	timeout, idleTimeout                       time.Duration
	pidsLimit                                  int64
	sessionDir                                 string
	writeBack                                  bool
	tools                                      toolVersions
	args                                       []string
}

func parseOptions(args []string, stderr io.Writer) (*options, error) {
	opt := &options{tools: toolVersions{}}
	fs := flag.NewFlagSet("aicli-run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opt.profile, "profile", "", "profile ref, e.g. openai_codex (required)")
	fs.StringVar(&opt.workspace, "workspace", "", "absolute host directory exposed at /workspace (required)")
	fs.StringVar(&opt.promptFile, "prompt-file", "", "file holding the prompt (required)")
	fs.StringVar(&opt.out, "out", "", "output directory for trace.log and run.json (required)")
	fs.StringVar(&opt.image, "image", "", "container image (default: the runtime's default)")
	fs.Var(opt.tools, "tool-version", "pin a host-installed CLI version, tool=version (repeatable)")
	fs.DurationVar(&opt.timeout, "timeout", 0, "absolute time limit (default: run.DefaultTimeout)")
	fs.DurationVar(&opt.idleTimeout, "idle-timeout", 0, "kill a run that prints nothing for this long (default: the runtime's)")
	fs.Int64Var(&opt.pidsLimit, "pids-limit", defaultPidsLimit, "process cap in the container; 0 means no cap")
	fs.BoolVar(&opt.writeBack, "write-back", false, "write a login file the CLI refreshed back to the host, only if the host file is unchanged")

	fs.StringVar(&opt.sessionDir, "session-dir", "", "absolute host directory that keeps the CLI's state between runs, created 0700; apart from the workspace")

	sep := slices.Index(args, "--")
	if sep < 0 {
		return nil, errors.New(`missing "--" followed by the CLI arguments`)
	}
	if err := fs.Parse(args[:sep]); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q before \"--\"", fs.Arg(0))
	}
	opt.args = args[sep+1:]
	for _, f := range []struct{ name, value string }{
		{"profile", opt.profile}, {"workspace", opt.workspace}, {"prompt-file", opt.promptFile}, {"out", opt.out},
	} {
		if f.value == "" {
			return nil, fmt.Errorf("--%s is required", f.name)
		}
	}
	if len(opt.args) == 0 {
		return nil, errors.New(`no CLI arguments after "--"`)
	}
	if !filepath.IsAbs(opt.workspace) {
		return nil, errors.New("--workspace must be an absolute path")
	}
	return opt, nil
}

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	opt, err := parseOptions(args, stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "aicli-run:", err)
		}
		return exitUsageErr
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "aicli-run:", err)
		return exitUsageErr
	}

	p, ok := profile.Lookup(opt.profile)
	if !ok {
		return fail(fmt.Errorf("unknown profile %q", opt.profile))
	}
	if len(p.CredentialFiles) == 0 {
		return fail(fmt.Errorf("profile %q has no known login file to inject", opt.profile))
	}
	if st, err := os.Stat(opt.workspace); err != nil || !st.IsDir() {
		return fail(fmt.Errorf("workspace %s is not a directory", opt.workspace))
	}
	prompt, err := os.ReadFile(opt.promptFile)
	if err != nil {
		return fail(fmt.Errorf("read prompt file: %w", err))
	}
	home, err := d.home()
	if err != nil {
		return fail(fmt.Errorf("find HOME: %w", err))
	}
	creds, err := readCredentials(home, p.CredentialFiles)
	if err != nil {
		return fail(err)
	}
	if opt.sessionDir != "" {
		if err := prepareSessionDir(opt.sessionDir, opt.workspace); err != nil {
			return fail(err)
		}
		// A login left by an earlier run that was killed must not be read as session state.
		if err := removeLogins(opt.sessionDir, p.CredentialFiles); err != nil {
			return fail(err)
		}
	}
	if err := os.MkdirAll(opt.out, 0o700); err != nil {
		return fail(fmt.Errorf("create output directory: %w", err))
	}
	rawTrace := filepath.Join(opt.out, rawTraceName)
	if err := os.WriteFile(rawTrace, nil, 0o600); err != nil {
		return fail(fmt.Errorf("create trace file: %w", err))
	}
	rt, err := d.newRuntime(dockerConfig(opt.image, opt.pidsLimit))
	if err != nil {
		return fail(fmt.Errorf("create runtime: %w", err))
	}

	scrub := newScrubber(creds)
	req := run.Request{
		Profile: opt.profile, Command: p.Command, Args: opt.args,
		Prompt: string(prompt), PromptViaStdin: !slices.ContainsFunc(opt.args, func(a string) bool { return strings.Contains(a, "{prompt_file}") }),
		Workspace: opt.workspace, Image: opt.image, Timeout: opt.timeout, IdleTimeout: opt.idleTimeout,
		CredentialFiles: credentialMap(creds), ToolVersions: opt.tools,
		TaskID: newTaskID(), LogFilePath: rawTrace, SessionDir: opt.sessionDir,
	}
	start := time.Now()
	res, runErr := (&run.Runner{Runtime: rt}).Run(ctx, req)
	elapsed := time.Since(start)
	// The runtime has already read back any login the CLI refreshed (res.UpdatedCredentialFiles).
	var cleanupErr error
	if opt.sessionDir != "" {
		cleanupErr = removeLogins(opt.sessionDir, p.CredentialFiles)
	}

	out := resultFile{
		Profile: opt.profile, DurationMS: elapsed.Milliseconds(),
		ToolVersions: map[string]string(opt.tools), CredentialFiles: credNames(creds),
		WroteBack: writeBackDisabled, AICLICommit: d.commit(), SessionDir: opt.sessionDir,
	}
	var updated map[string]string
	switch {
	case runErr != nil:
		out.Error = scrub.Scrub(runErr.Error())
		if ctx.Err() != nil {
			out.Error = "interrupted: " + out.Error
		}
	default:
		out.Command = scrub.Scrub(res.Command)
		out.ExitCode, out.Success, out.Error = res.ExitCode, res.Success, scrub.Scrub(res.Error)
		out.QuotaExceeded, out.AuthInvalid, out.AuthInvalidConfirmed = res.QuotaExceeded, res.AuthInvalid, res.AuthInvalidConfirmed
		out.IdleTimeout, out.LoopKilled, out.AwaitingInput = res.IdleTimeoutHit, res.LoopKilled, res.AwaitingInput
		updated = res.UpdatedCredentialFiles
	}
	if opt.writeBack {
		out.WroteBack = writeBack(creds, updated)
	}

	fallback := ""
	if res != nil {
		fallback = res.Output
	}
	if err := finishTrace(opt.out, rawTrace, fallback, scrub); err != nil {
		fmt.Fprintln(stderr, "aicli-run:", scrub.Scrub(err.Error()))
		return exitRunFail
	}
	if err := writeResult(filepath.Join(opt.out, resultName), out); err != nil {
		fmt.Fprintln(stderr, "aicli-run:", scrub.Scrub(err.Error()))
		return exitRunFail
	}
	fmt.Fprintf(stderr, "aicli-run: success=%t exit_code=%d out=%s\n", out.Success, out.ExitCode, opt.out)
	if cleanupErr != nil {
		fmt.Fprintln(stderr, "aicli-run: the login may still be in the session directory:", scrub.Scrub(cleanupErr.Error()))
		return exitRunFail
	}
	if out.Success {
		return exitOK
	}
	return exitRunFail
}
