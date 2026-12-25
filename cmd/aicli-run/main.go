// Command aicli-run serves prompts, jobs and conversations from the terminal, and runs single CLIs.
//
// The commands ask, run, conversation, models, policy and preferences use the accounts, tasks and rights
// of a host configuration (--config or AICLI_CONFIG) through aicli.Client:
//
//	aicli-run ask --tier high "Summarize ..."
//	aicli-run run --task repo "Fix the failing test"
//	id=$(aicli-run conversation create --task repo) && aicli-run conversation send "$id" "Start with ..."
//
// They exit with 0; 2 when the request itself is wrong; and 1 when it could not be served.
//
// Started with flags instead of a command, aicli-run runs one headless turn of one CLI profile in a
// hardened container, with the invoking user's login for that CLI injected, and leaves the output and a
// small result file.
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
// Login: by default the profile's login files are read from HOME. --auth-dir reads them from
// another directory instead; --pass-env NAME passes an API key from this process's environment
// (only names the profile lists as CredentialEnv). Two sources at once, or --write-back with an
// explicit one, are usage errors. --env NAME=VALUE sets a plain environment variable (never a
// credential: those go through --pass-env). --network none|bridge picks the container network,
// --model picks a model, --resume ID continues a session kept with --session-dir.
//
// Exit status of this form: 0 the run succeeded; 1 the run happened but did not succeed (or could not
// complete); 2 usage or pre-flight error, before any container is created.
//
// In the output directory: trace.log (stdout and stderr interleaved), stdout.log, stderr.log,
// events.jsonl (the decoded events, when the CLI has a decoder) and run.json, all with secrets
// removed while they are written.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/account/filestore"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/builtin"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/internal/diag"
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

	defaultPidsLimit   = 512
	defaultMemory      = "4g"
	defaultCPUs        = 2.0
	legacyRawTraceName = ".trace.raw"
	traceName          = "trace.log"
	stdoutName         = "stdout.log"
	stderrName         = "stderr.log"
	eventsName         = "events.jsonl"
	resultName         = "run.json"
)

// deps are the parts of the environment the command reads, replaceable in tests.
type deps struct {
	newRuntime func(cfg dockerrt.Config) (sandbox.Runtime, error)
	home       func() (string, error)
	commit     func() commitInfo
	getenv     func(string) (string, bool)
	// openAccountStore opens the directory store given with --account-store.
	openAccountStore func(dir string) (account.Store, error)
	// hostTools gives the versions of the host-installed CLIs that replace those of the image; nil means
	// that nobody asks.
	hostTools func() (map[string]string, error)
	// newRunner replaces run.Runner under the commands that use a host configuration.
	newRunner func(rt sandbox.Runtime) aicli.Runner
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d := deps{
		newRuntime: newDockerRuntime,
		home:       os.UserHomeDir,
		commit:     buildCommit,
		getenv:     os.LookupEnv,
		hostTools:  hostTools,
		openAccountStore: func(dir string) (account.Store, error) {
			opts, err := filestore.OptionsFromEnv(os.LookupEnv)
			if err != nil {
				return nil, err
			}
			return filestore.New(dir, nil, opts...)
		},
	}
	if name, rest, ok := findCommand(os.Args[1:]); ok {
		os.Exit(runTerminal(ctx, name, rest, os.Stdin, os.Stdout, os.Stderr, d))
	}
	os.Exit(runCommand(ctx, os.Args[1:], os.Stdout, os.Stderr, d))
}

// dockerConfig is the container hardening every aicli-run container gets.
func dockerConfig(image string, pidsLimit, memoryBytes int64, cpus float64) dockerrt.Config {
	if pidsLimit <= 0 {
		pidsLimit = -1 // the flag's 0 means no cap; the runtime's 0 means its default
	}
	return dockerrt.Config{
		Image:       image,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		PidsLimit:   pidsLimit,
		MemoryBytes: memoryBytes,
		NanoCPUs:    int64(cpus * 1e9),
	}
}

// parseMemory reads a size such as 4g, 512m, 64k or a plain byte count. "0" means no limit.
func parseMemory(v string) (int64, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	mult := int64(1)
	for suffix, m := range map[string]int64{"k": 1 << 10, "m": 1 << 20, "g": 1 << 30} {
		if strings.HasSuffix(v, suffix) {
			v, mult = strings.TrimSuffix(v, suffix), m
			break
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/mult {
		return 0, fmt.Errorf("--memory: want a size such as 4g, 512m or a byte count, got %q", v)
	}
	return n * mult, nil
}

// newDockerRuntime connects to Docker and wraps it so host-installed CLI versions are mounted.
func newDockerRuntime(cfg dockerrt.Config) (sandbox.Runtime, error) {
	docker, err := dockerrt.New(cfg)
	if err != nil {
		return nil, err
	}
	reg, err := builtin.New()
	if err != nil {
		return nil, err
	}
	return toolchain.WrapDefault(docker, reg.Tools()...)
}

// hostTools lists the installed CLIs that newDockerRuntime mounts over the image's.
func hostTools() (map[string]string, error) {
	reg, err := builtin.New()
	if err != nil {
		return nil, err
	}
	store, err := toolchain.OpenDefault(reg.Tools()...)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, name := range store.Tools() {
		v, err := store.Current(name)
		if err != nil {
			return nil, err
		}
		if v != "" {
			out[name] = v
		}
	}
	return out, nil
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

// roMounts is a repeatable flag of HOST:CONTAINER read-only mounts.
type roMounts []roMount

type roMount struct{ host, target string }

func (r *roMounts) String() string { return fmt.Sprint(*r) }

func (r *roMounts) Set(v string) error {
	host, target, ok := strings.Cut(v, ":")
	if !ok || host == "" || target == "" || strings.Contains(target, ":") {
		return fmt.Errorf("want HOST:CONTAINER, got %q", v)
	}
	*r = append(*r, roMount{host: host, target: target})
	return nil
}

// readOnlyMounts validates the --ro-mount values against the policy and against the container
// paths aicli-run itself uses (login files and session state), and returns target -> host.
func readOnlyMounts(mounts roMounts, p profile.Profile, withSession bool) (map[string]string, error) {
	reserved := []string{sandbox.HomeDir}
	for _, f := range p.CredentialFiles {
		reserved = append(reserved, sandbox.HomeDir+"/"+f)
	}
	if withSession {
		for _, d := range p.StateDirs {
			reserved = append(reserved, sandbox.HomeDir+"/"+d)
		}
	}
	out := make(map[string]string, len(mounts))
	for _, m := range mounts {
		if _, dup := out[m.target]; dup {
			return nil, fmt.Errorf("--ro-mount target %q given twice", m.target)
		}
		if err := sandbox.CheckUserReadOnlyMount(m.host, m.target, reserved); err != nil {
			return nil, err
		}
		reserved = append(reserved, m.target)
		out[m.target] = m.host
	}
	return out, nil
}

type options struct {
	profile, workspace, promptFile, out, image string
	timeout, idleTimeout                       time.Duration
	pidsLimit                                  int64
	readonlyRootfs                             bool
	memory                                     string
	cpus                                       float64
	sessionDir                                 string
	network, model, resume, authDir            string
	accountStore, account                      string
	env                                        envFlags
	passEnv                                    envNames
	writeBack                                  bool
	roMounts                                   roMounts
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
	fs.BoolVar(&opt.readonlyRootfs, "readonly-rootfs", false, "make the image's file system read-only; HOME and /tmp are then in memory")
	fs.StringVar(&opt.memory, "memory", defaultMemory, "memory limit of the container, e.g. 4g or 512m; 0 means no limit")
	fs.Float64Var(&opt.cpus, "cpus", defaultCPUs, "CPU limit of the container; 0 means no limit")
	fs.BoolVar(&opt.writeBack, "write-back", false, "write a login file the CLI refreshed back to the host, only if the host file is unchanged")

	fs.StringVar(&opt.network, "network", "", "container network: none or bridge (default: the runtime's)")
	fs.StringVar(&opt.model, "model", "", "model for the CLI, when its adapter can set one")
	fs.Func("resume", "session ID to continue; needs --session-dir", func(id string) error {
		if strings.TrimSpace(id) == "" {
			return errors.New("empty session ID")
		}
		opt.resume = id
		return nil
	})
	fs.StringVar(&opt.accountStore, "account-store", "", "absolute directory of an account store: the login is leased from it")
	fs.StringVar(&opt.account, "account", "", "account ID in --account-store to use (default: the store picks; a resumed session keeps its account)")
	fs.StringVar(&opt.authDir, "auth-dir", "", "absolute directory to read the profile's login files from instead of HOME")
	fs.Var(&opt.env, "env", "set a plain environment variable, NAME=VALUE (repeatable); never for credentials")
	fs.Var(&opt.passEnv, "pass-env", "pass this API-key variable of the profile's credential_env from the current environment (repeatable)")
	fs.Var(&opt.roMounts, "ro-mount", "mount a host path read-only at a container path, HOST:CONTAINER (repeatable); not under the host HOME")
	fs.StringVar(&opt.sessionDir, "session-dir", "", "absolute host directory that keeps the CLI's state between runs, created 0700; apart from the workspace")

	sep := slices.Index(args, "--")
	if sep < 0 {
		sep = len(args)
	}
	if err := fs.Parse(args[:sep]); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q before \"--\"", fs.Arg(0))
	}
	if sep < len(args) {
		opt.args = args[sep+1:]
	} else if opt.resume == "" {
		return nil, errors.New(`missing "--" followed by the CLI arguments`)
	}
	for _, f := range []struct{ name, value string }{
		{"profile", opt.profile}, {"workspace", opt.workspace}, {"prompt-file", opt.promptFile}, {"out", opt.out},
	} {
		if f.value == "" {
			return nil, fmt.Errorf("--%s is required", f.name)
		}
	}
	if sep < len(args) && len(opt.args) == 0 {
		return nil, errors.New(`no CLI arguments after "--"`)
	}
	if !filepath.IsAbs(opt.workspace) {
		return nil, errors.New("--workspace must be an absolute path")
	}
	switch {
	case opt.account != "" && opt.accountStore == "":
		return nil, errors.New("--account needs --account-store")
	case opt.accountStore != "" && !filepath.IsAbs(opt.accountStore):
		return nil, errors.New("--account-store must be an absolute path")
	case opt.accountStore != "" && (opt.authDir != "" || len(opt.passEnv) > 0):
		return nil, errors.New("--account-store, --auth-dir and --pass-env are mutually exclusive login sources")
	case opt.accountStore != "" && opt.writeBack:
		return nil, errors.New("--write-back works only with the login files read from HOME; an account store keeps its own")
	case opt.authDir != "" && len(opt.passEnv) > 0:
		return nil, errors.New("--auth-dir and --pass-env are mutually exclusive login sources")
	case opt.authDir != "" && !filepath.IsAbs(opt.authDir):
		return nil, errors.New("--auth-dir must be an absolute path")
	case opt.writeBack && (opt.authDir != "" || len(opt.passEnv) > 0):
		return nil, errors.New("--write-back works only with the login files read from HOME")
	case opt.resume != "" && opt.sessionDir == "":
		return nil, errors.New("--resume needs --session-dir: the session lives there")
	case opt.network != "" && opt.network != sandbox.NetworkModeNone && opt.network != sandbox.NetworkModeBridge:
		return nil, fmt.Errorf("--network must be %s or %s", sandbox.NetworkModeNone, sandbox.NetworkModeBridge)
	}
	return opt, nil
}

// fillFromResult copies what the run reported into run.json.
func fillFromResult(out *resultFile, res *run.Result, scrub *scrubber) {
	out.Command = scrub.Scrub(res.Command)
	out.KillReason = res.KillReason
	out.ExitCode, out.Success, out.Error = res.ExitCode, res.Success, scrub.Scrub(res.Error)
	out.QuotaExceeded, out.AuthInvalid, out.AuthInvalidConfirmed = res.QuotaExceeded, res.AuthInvalid, res.AuthInvalidConfirmed
	out.IdleTimeout, out.LoopKilled, out.AwaitingInput = res.IdleTimeoutHit, res.LoopKilled, res.AwaitingInput
	out.ErrorKind, out.TurnCompleted, out.SessionID = string(res.ErrorKind), res.TurnCompleted, scrub.Scrub(res.SessionID)
	out.ToolsDenied, out.Telemetry = res.ToolsDenied, res.Telemetry
	out.SkippedLines, out.UndecodableLines, out.OverlongLines = res.SkippedLines, res.UndecodableLines, res.OverlongLines
	if res.ToolVersions != nil {
		out.ExecutedToolVersions = res.ToolVersions
	}
	if res.ImageInfo.Ref != "" {
		out.Image = res.ImageInfo
	} else if strings.HasPrefix(res.Image, "sha256:") {
		out.Image.ID = res.Image
	}
	if res.NetworkMode != "" {
		out.NetworkMode = res.NetworkMode
	}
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

	p, ok := profileset.Lookup(opt.profile)
	if !ok {
		return fail(fmt.Errorf("unknown profile %q", opt.profile))
	}
	if opt.resume != "" {
		if len(opt.args) == 0 {
			opt.args = slices.Clone(p.Args)
		}
		reg, err := builtin.New()
		if err != nil {
			return fail(err)
		}
		if _, err := reg.ResumeInvocation(opt.profile, opt.resume, opt.args); err != nil {
			return fail(err)
		}
		// A resume needs a machine-readable session ID even when the default
		// command would print plain text.
		_, adapter, _ := reg.Lookup(opt.profile)
		if _, ok := cli.DecoderFor(adapter, opt.args); !ok {
			st, ok := adapter.(cli.Streamer)
			if !ok {
				return fail(fmt.Errorf("profile %q cannot print a session ID", opt.profile))
			}
			opt.args, err = st.StreamingArgs(p, opt.args)
			if err != nil {
				return fail(err)
			}
		}
	}
	if len(opt.passEnv) == 0 && opt.accountStore == "" && len(p.CredentialFiles) == 0 {
		return fail(fmt.Errorf("profile %q has no known login file to inject", opt.profile))
	}
	getenv := d.getenv
	if getenv == nil {
		getenv = os.LookupEnv
	}
	credEnv, err := credentialEnv(opt.passEnv, p, getenv)
	if err != nil {
		return fail(err)
	}
	for name := range opt.env {
		if slices.Contains(p.CredentialEnv, name) {
			return fail(fmt.Errorf("--env %s: a credential variable goes through --pass-env", name))
		}
		if sandbox.ProtectedEnvName(name, p.Env(sandbox.HomeDir)) {
			return fail(fmt.Errorf("--env %s: this variable is set by aicli and cannot be overridden", name))
		}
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
	var creds []credFile
	if len(credEnv) == 0 && opt.accountStore == "" {
		loginRoot := home
		if opt.authDir != "" {
			loginRoot = opt.authDir
		}
		if creds, err = readCredentials(loginRoot, p); err != nil {
			return fail(err)
		}
	}
	mounts, err := readOnlyMounts(opt.roMounts, p, opt.sessionDir != "")
	if err != nil {
		return fail(err)
	}
	if opt.sessionDir != "" {
		if err := prepareSessionDir(opt.sessionDir, opt.workspace); err != nil {
			return fail(err)
		}
	}
	pin, err := pinnedAccount(opt.account, opt.sessionDir, opt.resume != "", opt.accountStore != "")
	if err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(opt.out, 0o700); err != nil {
		return fail(fmt.Errorf("create output directory: %w", err))
	}
	// An earlier version streamed the unscrubbed output to a raw file first; a leftover of one
	// must not stay next to the new run's scrubbed trace.
	if err := os.Remove(filepath.Join(opt.out, legacyRawTraceName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("remove stale raw trace: %w", err))
	}
	memoryBytes, err := parseMemory(opt.memory)
	if err != nil {
		return fail(err)
	}
	if opt.cpus < 0 || opt.cpus > 0 && opt.cpus*1e9 < 1 || math.IsNaN(opt.cpus) || opt.cpus*1e9 >= math.MaxInt64 {
		return fail(errors.New("--cpus must be a finite non-negative CPU limit within range"))
	}
	config := dockerConfig(opt.image, opt.pidsLimit, memoryBytes, opt.cpus)
	config.ReadonlyRootfs = opt.readonlyRootfs
	rt, err := d.newRuntime(config)
	if err != nil {
		return fail(fmt.Errorf("create runtime: %w", err))
	}

	secretValues := make([]string, 0, len(credEnv))
	for _, v := range credEnv {
		secretValues = append(secretValues, v)
	}
	scrub := newScrubber(creds, secretValues...)
	// The logs are started over, so the result of the run before must not stay beside them.
	if err := os.Remove(filepath.Join(opt.out, resultName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("remove the old %s: %w", resultName, err))
	}
	logs := map[string]*traceWriter{}
	for _, name := range []string{traceName, stdoutName, stderrName} {
		w, err := openTrace(filepath.Join(opt.out, name), scrub)
		if err != nil {
			return fail(fmt.Errorf("create %s: %w", name, err))
		}
		defer w.Close()
		logs[name] = w
	}
	trace := logs[traceName]
	events, err := openEvents(filepath.Join(opt.out, eventsName), scrub)
	if err != nil {
		return fail(fmt.Errorf("create %s: %w", eventsName, err))
	}
	defer events.Close()
	runID := diag.NewID()
	ctx = diag.With(ctx, slog.String("run_id", runID))
	req := run.Request{
		Profile: opt.profile, Command: p.Command, Args: opt.args,
		Prompt: string(prompt), PromptViaStdin: !slices.ContainsFunc(opt.args, func(a string) bool { return strings.Contains(a, "{prompt_file}") }),
		Workspace: opt.workspace, Image: opt.image, Timeout: opt.timeout, IdleTimeout: opt.idleTimeout,
		CredentialFiles: credentialMap(creds), ToolVersions: opt.tools,
		TaskID: "aicli-run-" + runID, LogWriter: trace, SessionDir: opt.sessionDir, ReadOnlyMounts: mounts,
		StdoutLog: logs[stdoutName], StderrLog: logs[stderrName], OnDecodedEvent: events.Add,
		NetworkMode: opt.network, Env: opt.env, CredentialEnv: credEnv, Model: opt.model, ResumeSessionID: opt.resume,
	}
	runner := &run.Runner{Runtime: rt}
	start := time.Now()
	var res *run.Result
	var runErr error
	var accountID string
	var noAccount *account.NoAccountError
	credentialNames := slices.Sorted(maps.Keys(credEnv))
	if opt.sessionDir != "" && opt.accountStore == "" {
		if err := removeLogins(opt.sessionDir, p.CredentialFiles); err != nil {
			return fail(err)
		}
	}
	if opt.accountStore != "" {
		store, err := d.openAccountStore(opt.accountStore)
		if err != nil {
			return fail(fmt.Errorf("open the account store: %w", err))
		}
		budget := opt.timeout
		if budget <= 0 {
			budget = run.DefaultTimeout
		}
		runCtx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		leased := &leasedRunner{Runner: runner, loginFiles: p.CredentialFiles}
		logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
		pool := &account.Pool{Store: store, Runner: leased, Logger: logger, OnLease: func(l *account.Lease) {
			scrub.addCredentials(l.Creds)
			leased.accountID = l.Account.ID
			credentialNames = slices.Sorted(maps.Keys(l.Creds.Env))
		}}
		res, accountID, runErr = pool.Run(runCtx, req, pin)
		if errors.As(runErr, &noAccount) && (noAccount.Kind == account.KindAuth || noAccount.Kind == account.KindUncertain) && opt.resume != "" {
			return fail(runErr)
		}
	} else {
		res, runErr = runner.Run(ctx, req)
	}
	elapsed := time.Since(start)
	// The runtime has already read back any login the CLI refreshed (res.UpdatedCredentialFiles).
	var cleanupErr error
	if opt.sessionDir != "" && opt.accountStore == "" {
		cleanupErr = removeLogins(opt.sessionDir, p.CredentialFiles)
	}

	out := resultFile{
		SchemaVersion: resultSchemaVersion, RunID: runID, Argv: scrubAll(scrub, opt.args), Model: opt.model,
		EnvNames: opt.env.names(), CredentialEnv: credentialNames, NetworkMode: opt.network,
		Profile: opt.profile, DurationMS: elapsed.Milliseconds(),
		ToolVersions: map[string]string(opt.tools), CredentialFiles: credNames(creds),
		WroteBack: writeBackDisabled, AICLICommit: d.commit(), SessionDir: opt.sessionDir,
		ReadOnlyMounts: make([]resultMount, 0, len(mounts)), Image: sandbox.ImageInfo{Ref: opt.image},
		ExecutedToolVersions: map[string]string{}, ExitCode: -1,
	}
	if out.Image.Ref == "" {
		out.Image.Ref = dockerrt.DefaultImage
	}
	if out.CredentialEnv == nil {
		out.CredentialEnv = []string{}
	}
	for _, m := range opt.roMounts {
		out.ReadOnlyMounts = append(out.ReadOnlyMounts, resultMount{Host: m.host, Container: m.target})
	}
	out.AccountID = accountID
	var updated map[string]string
	switch {
	case runErr != nil && res != nil && errors.Is(runErr, account.ErrCredentialWriteBack):
		// The CLI ran, but the refreshed login could not be kept: the account must sign in again.
		fillFromResult(&out, res, scrub)
		out.Success, out.ErrorKind = false, "credential_write_back"
		out.Error = "the refreshed login could not be stored; the account must sign in again"
	case runErr != nil:
		if res != nil {
			fillFromResult(&out, res, scrub)
			out.Success = false
		}
		out.Error = scrub.Scrub(runErr.Error())
		switch {
		case noAccount != nil:
			out.ErrorKind = noAccount.Kind
			out.QuotaExceeded = noAccount.Kind == account.KindQuota
		case errors.Is(runErr, context.DeadlineExceeded), errors.Is(runErr, context.Canceled):
			out.ErrorKind = string(run.ErrorKindTimeout)
		default:
			out.ErrorKind = string(run.ErrorKindError)
		}
		if ctx.Err() != nil {
			out.Error = "interrupted: " + out.Error
		}
	default:
		fillFromResult(&out, res, scrub)
		updated = res.UpdatedCredentialFiles
	}
	if opt.writeBack {
		out.WroteBack = writeBack(creds, updated)
	}

	fallback := ""
	if res != nil {
		fallback = res.Output
	}
	// A full disk costs the logs, not what the run did.
	if err := errors.Join(logs[stdoutName].Finish(""), logs[stderrName].Finish(""), trace.Finish(fallback), events.Finish()); err != nil {
		out.LogIncomplete = true
		fmt.Fprintln(stderr, "aicli-run: the logs are incomplete:", scrub.Scrub(err.Error()))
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
	if errors.Is(runErr, run.ErrInvalidRequest) {
		return exitUsageErr
	}
	if out.Success {
		return exitOK
	}
	return exitRunFail
}
