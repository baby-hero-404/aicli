package aicli

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/internal/diag"
	"github.com/baby-hero-404/aicli/internal/dispatch"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run"
	"github.com/baby-hero-404/aicli/run/stream"
	"github.com/baby-hero-404/aicli/sandbox"
)

// Runner runs the CLIs; *run.Runner is one.
type Runner interface {
	account.Runner
	discovery.Runner
	// Evidence returns what is recorded about a profile on one CLI version.
	Evidence(profileRef, version string) cli.Evidence
	// Adapter returns the adapter of a profile's CLI, or nil.
	Adapter(profileRef string) cli.Adapter
}

var _ Runner = (*run.Runner)(nil)

// Provider is one CLI that the host offers, with the profiles it is run by.
type Provider struct {
	// Name is the CLI's name.
	Name string
	// Text is the profile for prompts without tools and Agent the one for jobs. An empty one means that
	// the provider does not serve such calls.
	Text, Agent string
}

// profile returns the profile that serves op.
func (p Provider) profile(op routing.Operation) string {
	if op == routing.OpAsk {
		return p.Text
	}
	return p.Agent
}

// Config configures a Client. Runner, Accounts, Models, Providers and Identity are required.
type Config struct {
	Runner   Runner
	Accounts account.Store
	// Models keeps the model lists of Accounts. The host refreshes them (package janitor); a call only
	// reads what is there.
	Models *discovery.Service
	// Providers in the host's order of preference.
	Providers []Provider
	// Identity says who calls, from ctx. Return the zero Subject on purpose for a caller who may only
	// use global accounts; an error stops the call.
	Identity func(ctx context.Context) (account.Subject, error)
	// Permissions says what the caller may choose; nil permits every provider with its reviewed models,
	// and nothing that needs the host's explicit permission. It is asked again before a CLI starts.
	Permissions func(ctx context.Context, s account.Subject) (routing.Permissions, error)
	// Settings are the host's own defaults.
	Settings routing.Settings
	// Policy keeps the administrator's settings and callers' preferences; nil means that nobody can save
	// any.
	Policy routing.PolicyStore

	// Text bounds Ask, waits and all attempts included.
	Text TextLimits
	// BusyGrace is how long a call waits for a login of a provider that is in use before it goes on to
	// the next (default 5 seconds). MaxDispatches is how often Ask may start a CLI (default 16).
	BusyGrace     time.Duration
	MaxDispatches int
	// AllowUnverifiedJobs also runs jobs on CLI versions without a record that they work there. A
	// prompt without tools always needs its record.
	AllowUnverifiedJobs bool

	// Workspace returns the job that belongs to a task key, for whoever calls: everything but the
	// prompt. conversationID is empty for a single run. Without it there are no task keys and no
	// conversations.
	Workspace func(ctx context.Context, s account.Subject, task, conversationID string) (Task, error)
	// Conversations enables conversations. Set Store, Routing.StateRoot, and what else should differ
	// from the defaults; the client fills in Routing.Dispatch, Accounts and Workspace. The Authorizer
	// defaults to conversation.OwnerOnly, with Subject.UserID as the principal.
	Conversations *conversation.Config
	// ChoiceKey encrypts the choice keys that ChoiceList hands out (32 bytes). Set the same one on every
	// instance; without it a key is only good for the client that made it.
	ChoiceKey []byte

	// Logger gets the records of planning and of every attempt: names from the configuration, account
	// IDs and reasons, never a prompt, an answer or CLI output. Nil discards them. Conversations without
	// a Logger of their own use it too.
	Logger *slog.Logger

	// Now is for tests.
	Now func() time.Time
}

// TextLimits bound one Ask; zero values mean the defaults of package run (180 seconds, 1 MiB per
// output stream).
type TextLimits struct {
	Timeout        time.Duration
	MaxOutputBytes int64
}

// Client serves prompts and jobs. It is safe for concurrent use.
type Client struct {
	cfg      Config
	pool     *account.Pool
	dispatch *dispatch.Dispatcher
	rotation routing.Rotation
	keys     cipher.AEAD
	convs    *conversation.Service // nil without conversations
}

// NewClient checks cfg and returns a Client. It starts nothing.
func NewClient(cfg Config) (*Client, error) {
	if cfg.Runner == nil || cfg.Accounts == nil || cfg.Models == nil || cfg.Identity == nil {
		return nil, routing.Fail(routing.KindInvalidRequest, "Runner, Accounts, Models and Identity are required")
	}
	if cfg.Text.Timeout < 0 || cfg.Text.MaxOutputBytes < 0 || cfg.MaxDispatches < 0 || cfg.BusyGrace < 0 {
		return nil, routing.Fail(routing.KindInvalidRequest, "a limit is negative")
	}
	for _, p := range cfg.Providers {
		for _, ref := range []string{p.Text, p.Agent} {
			prof, ok := profileset.Lookup(ref)
			if ref != "" && (!ok || prof.CLI != p.Name) {
				return nil, routing.Fail(routing.KindInvalidRequest, "a profile is unknown or belongs to another provider")
			}
		}
		if p.Text == "" && p.Agent == "" {
			return nil, routing.Fail(routing.KindInvalidRequest, "a provider has no profile")
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Text.Timeout == 0 {
		cfg.Text.Timeout = run.DefaultOneShotTimeout
	}
	cfg.Providers, cfg.Settings = slices.Clone(cfg.Providers), cfg.Settings.Clone()
	c := &Client{cfg: cfg}
	base := c.basePermissions()
	if err := errors.Join(base.Validate(), cfg.Settings.Validate(base)); err != nil {
		return nil, fmt.Errorf("aicli: configuration: %w", err)
	}
	c.pool = &account.Pool{Store: cfg.Accounts, Runner: cfg.Runner, Now: cfg.Now, Logger: cfg.Logger}
	c.dispatch = &dispatch.Dispatcher{Pool: c.pool, Models: cfg.Models, Grace: cfg.BusyGrace, Limit: cfg.MaxDispatches, Logger: cfg.Logger, Now: cfg.Now}
	var err error
	if c.keys, err = choiceCipher(cfg.ChoiceKey); err != nil {
		return nil, err
	}
	if cfg.Conversations != nil {
		if c.convs, err = c.newConversations(*cfg.Conversations); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// Close ends the running turns of conversations, as conversation.Service.Close does.
func (c *Client) Close(ctx context.Context) error {
	if c.convs == nil {
		return nil
	}
	return c.convs.Close(ctx)
}

func (c *Client) basePermissions() routing.Permissions {
	var p routing.Permissions
	for _, x := range c.cfg.Providers {
		p.Providers = append(p.Providers, routing.ProviderPermission{Name: x.Name})
	}
	return p
}

func (c *Client) provider(name string) (Provider, bool) {
	i := slices.IndexFunc(c.cfg.Providers, func(p Provider) bool { return p.Name == name })
	if i < 0 {
		return Provider{}, false
	}
	return c.cfg.Providers[i], true
}

// caller is who calls and what they may do, looked up for each call.
type caller struct {
	subject account.Subject
	perms   routing.Permissions
}

func (c *Client) caller(ctx context.Context) (caller, error) {
	s, err := c.cfg.Identity(ctx)
	if err != nil {
		var known *routing.Error
		if errors.As(err, &known) {
			return caller{}, err
		}
		return caller{}, &routing.Error{Kind: routing.KindUnauthenticated, Detail: "nobody is signed in", Err: err}
	}
	perms := c.basePermissions()
	if c.cfg.Permissions != nil {
		if perms, err = c.cfg.Permissions(ctx, s); err != nil {
			return caller{}, &routing.Error{Kind: routing.KindForbidden, Detail: "the permissions are not known", Err: err}
		}
		// A provider the client was not built with cannot be permitted.
		perms.Providers = slices.DeleteFunc(slices.Clone(perms.Providers), func(p routing.ProviderPermission) bool {
			_, ok := c.provider(p.Name)
			return !ok
		})
	}
	return caller{subject: s, perms: perms}, nil
}

// Route says how a call was served.
type Route struct {
	Provider string `json:"provider"`
	// Model is the canonical ID, empty for a model without a reviewed rule, and RawModel the CLI's.
	Model    string     `json:"model,omitempty"`
	RawModel string     `json:"raw_model"`
	Tier     model.Tier `json:"tier,omitempty"`
	// Effort is the canonical level and RawEffort what the CLI was told. Both are empty when it kept
	// its own default, whatever that is. EffortFrom says which settings chose the level.
	Effort     model.Effort   `json:"effort,omitempty"`
	RawEffort  string         `json:"raw_effort,omitempty"`
	EffortFrom routing.Source `json:"effort_from,omitempty"`
	// Relaxed says which choices of the call were given up, as it allowed.
	Relaxed routing.Relaxed `json:"relaxed,omitzero"`
	// ReportedModel is what the CLI said it ran, if it did; it is not derived from the request.
	ReportedModel string `json:"reported_model,omitempty"`
}

// Attempt is one start of a CLI for a call. Which account it used is only in the log.
type Attempt struct {
	Provider string `json:"provider"`
	RawModel string `json:"raw_model"`
	// Reason is why it failed, empty for an answer.
	Reason  routing.Kind  `json:"reason,omitempty"`
	Started time.Time     `json:"started"`
	Elapsed time.Duration `json:"-"`
}

// Usage is what the CLI reported.
type Usage struct {
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"cost_usd"`
}

// Result is the outcome of a call. Beside an error it still says what was tried; Text is then empty.
type Result struct {
	Text string `json:"text"`
	// Requested is what the call named, and Route what served it (the last attempt, if it failed).
	Requested routing.Selection `json:"-"`
	Route     Route             `json:"route,omitzero"`
	// Attempts says what was tried, in order, and why the call moved on.
	Attempts []Attempt `json:"attempts,omitempty"`
	// Dispatches is how many times a CLI was started.
	Dispatches int           `json:"dispatches"`
	Elapsed    time.Duration `json:"-"`
	// SchemaDelivered means that the CLI got the schema, not that the text follows it.
	SchemaDelivered bool `json:"schema_delivered,omitempty"`
	// Usage is nil when the CLI reported none.
	Usage *Usage `json:"usage,omitempty"`
	// Dropped are saved preferences that this call had no room for.
	Dropped []routing.Field `json:"dropped,omitempty"`
}

func routeOf(r dispatch.Route) Route {
	c := r.Candidate
	return Route{
		Provider: c.Provider, Model: c.Canonical, RawModel: c.Model, Tier: c.Tier,
		Effort: c.Effort, RawEffort: c.CLIEffort, EffortFrom: c.EffortFrom, Relaxed: c.Relaxed, ReportedModel: r.ReportedModel,
	}
}

func attemptsOf(r dispatch.Route) []Attempt {
	var out []Attempt
	for _, a := range r.Attempts {
		out = append(out, Attempt{Provider: a.Provider, RawModel: a.Model, Reason: a.Reason, Started: a.Started, Elapsed: a.Elapsed})
	}
	return out
}

// withRunID gives one call the ID that its records have in common.
func withRunID(ctx context.Context) context.Context {
	return diag.With(ctx, slog.String("run_id", diag.NewID()))
}

func usageOf(t *run.Telemetry) *Usage {
	if t == nil {
		return nil
	}
	return &Usage{Tokens: t.TokensUsed, CostUSD: t.CostUSD}
}

// Ask answers a prompt without tools, files or a session. It goes on to another login, model or
// provider only as far as the call and the settings allow, and only after a quota limit or a login that
// is surely dead: any other failure is reported, because the prompt may have been worked on.
//
// Errors are *routing.Error.
func (c *Client) Ask(ctx context.Context, prompt string, opts ...Option) (Result, error) {
	started, ctx := c.cfg.Now(), withRunID(ctx)
	ch, err := c.collect(ctx, opts)
	if err == nil {
		err = c.constrain(&ch, routing.OpAsk)
	}
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(prompt) == "" {
		return Result{}, routing.Fail(routing.KindInvalidRequest, "the prompt is empty")
	}
	if err := checkSchema(ch.schema); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Text.Timeout)
	defer cancel()
	call, plan, err := c.plan(ctx, planRequest{op: routing.OpAsk, sel: ch.sel, schema: len(ch.schema) > 0, view: ch.view})
	if err != nil {
		return Result{}, planError(ctx, err)
	}
	res, route, err := c.dispatch.Text(ctx, call, func(cand routing.Candidate, _ account.Account) run.OneShotRequest {
		p, _ := c.provider(cand.Provider)
		return run.OneShotRequest{Profile: p.Text, Prompt: prompt, OutputSchema: ch.schema, MaxOutputBytes: c.cfg.Text.MaxOutputBytes}
	})
	out := Result{Requested: ch.sel, Route: routeOf(route), Attempts: attemptsOf(route), Dispatches: route.Dispatches, Dropped: plan.Dropped, Elapsed: c.cfg.Now().Sub(started)}
	if err != nil {
		return out, err
	}
	out.Text, out.SchemaDelivered, out.Usage = res.FinalMessage, res.SchemaApplied, usageOf(res.Telemetry)
	return out, nil
}

// SourceDir is where a read-only job finds its files.
const SourceDir = "/source"

// Task is one job with tools in a sandbox. Everything but the prompt comes from the host.
type Task struct {
	Prompt string
	// Workspace is the host directory the job works in, which it may change. With ReadOnly it is
	// mounted at SourceDir, where nothing can write to it, and the job gets an empty directory of its
	// own that is deleted afterwards; a runtime that cannot enforce this runs nothing.
	Workspace string
	ReadOnly  bool
	// Image and NetworkMode are passed to the runtime.
	Image, NetworkMode string
	// Timeout and IdleTimeout default to run.DefaultTimeout and sandbox.DefaultIdleTimeout.
	Timeout, IdleTimeout time.Duration
	// OnEvent, if set, follows the job. See run.Request.OnEvent.
	OnEvent func(stream.Event)
}

// Run runs a job on the first login that can take it. Once a CLI was started nothing is tried again:
// what it did to the workspace is not undone.
func (c *Client) Run(ctx context.Context, task Task, opts ...Option) (Result, error) {
	started, ctx := c.cfg.Now(), withRunID(ctx)
	ch, err := c.collect(ctx, opts)
	if err == nil {
		err = c.constrain(&ch, routing.OpJob)
	}
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(task.Prompt) == "" || task.Workspace == "" {
		return Result{}, routing.Fail(routing.KindInvalidRequest, "a job needs a prompt and a workspace")
	}
	if err := checkSchema(ch.schema); err != nil {
		return Result{}, err
	}
	req := run.Request{
		Prompt: task.Prompt, Workspace: task.Workspace, Image: task.Image, NetworkMode: task.NetworkMode,
		Timeout: task.Timeout, IdleTimeout: task.IdleTimeout, OutputSchema: ch.schema, OnEvent: task.OnEvent,
	}
	if req.OnEvent == nil {
		// Without the event stream a CLI prints text that does not tell its answer from the rest.
		req.OnEvent = func(stream.Event) {}
	}
	if task.ReadOnly {
		if err := sandbox.CheckUserReadOnlyMount(task.Workspace, SourceDir, nil); err != nil {
			return Result{}, &routing.Error{Kind: routing.KindInvalidRequest, Detail: "the workspace cannot be mounted read-only", Err: err}
		}
		scratch, err := os.MkdirTemp("", "aicli-job-")
		if err != nil {
			return Result{}, &routing.Error{Kind: routing.KindInternal, Detail: "no scratch directory", Err: err}
		}
		defer os.RemoveAll(scratch)
		req.Workspace, req.ReadOnlyMounts = scratch, map[string]string{SourceDir: task.Workspace}
		req.Prompt = "The files are in " + SourceDir + " and cannot be changed.\n\n" + task.Prompt
	}
	call, plan, err := c.plan(ctx, planRequest{op: routing.OpJob, sel: ch.sel, schema: len(ch.schema) > 0, view: ch.view})
	if err != nil {
		return Result{}, planError(ctx, err)
	}
	res, route, err := c.dispatch.Job(ctx, call, func(cand routing.Candidate, _ account.Account) (run.Request, error) {
		p, _ := c.provider(cand.Provider)
		return withProfile(req, p.Agent), nil
	})
	out := Result{Requested: ch.sel, Route: routeOf(route), Attempts: attemptsOf(route), Dispatches: route.Dispatches, Dropped: plan.Dropped, Elapsed: c.cfg.Now().Sub(started)}
	if res != nil {
		out.SchemaDelivered, out.Usage = res.SchemaApplied, usageOf(res.Telemetry)
	}
	if err != nil {
		return out, err
	}
	out.Text = res.FinalMessage
	return out, nil
}

// RunTask runs the job that the host keeps under a task key.
func (c *Client) RunTask(ctx context.Context, key, prompt string, onEvent func(stream.Event), opts ...Option) (Result, error) {
	task, err := c.task(ctx, key, "")
	if err != nil {
		return Result{}, err
	}
	task.Prompt, task.OnEvent = prompt, onEvent
	return c.Run(ctx, task, opts...)
}

func (c *Client) task(ctx context.Context, key, conversationID string) (Task, error) {
	who, err := c.caller(ctx)
	if err != nil {
		return Task{}, err
	}
	if c.cfg.Workspace == nil {
		return Task{}, routing.Fail(routing.KindUnsupportedCapability, "there are no tasks to choose from")
	}
	t, err := c.cfg.Workspace(ctx, who.subject, key, conversationID)
	var known *routing.Error
	if err != nil && !errors.As(err, &known) {
		err = &routing.Error{Kind: routing.KindForbidden, Detail: "you may not work on this task", Err: err}
	}
	return t, err
}

// withProfile fills in how a profile starts its CLI.
func withProfile(req run.Request, ref string) run.Request {
	p, _ := profileset.Lookup(ref)
	req.Profile, req.Command, req.Args = ref, p.Command, p.Args
	return req
}

func checkSchema(schema json.RawMessage) error {
	var obj map[string]any
	if len(schema) > 0 && (json.Unmarshal(schema, &obj) != nil || obj == nil) {
		return routing.Fail(routing.KindInvalidRequest, "the schema is not a JSON object")
	}
	return nil
}

// planError gives an error from before the first attempt its kind.
func planError(ctx context.Context, err error) error {
	var known *routing.Error
	switch {
	case errors.As(err, &known):
		return err
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &routing.Error{Kind: routing.KindTimeout, Detail: "the deadline was reached", Err: err}
	case ctx.Err() != nil:
		return &routing.Error{Kind: routing.KindCancelled, Detail: "the call was cancelled", Err: err}
	}
	return &routing.Error{Kind: routing.KindInternal, Detail: "the call could not be planned", Err: err}
}
