package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/conversation"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	"github.com/baby-hero-404/aicli/run/stream"
)

const maxPromptBytes = 16 << 20

// stopTimeout is how long an interrupted command waits for its turn to be recorded.
const stopTimeout = 20 * time.Second

// terminal is one invocation of a command that uses the host configuration.
type terminal struct {
	client         *aicli.Client
	args           []string
	json           bool
	stdin          io.Reader
	stdout, stderr io.Writer
}

// command is one entry of the command table. define adds its flags and returns what runs after they
// were parsed.
type command struct {
	usage  string
	define func(fs *flag.FlagSet) func(ctx context.Context, t *terminal) error
}

func commands() map[string]command {
	return map[string]command{
		"ask":                 {"[choices] [PROMPT]", askCommand},
		"run":                 {"--task KEY [choices] [PROMPT]", taskCommand},
		"conversation create": {"--task KEY [--title TEXT] [choices]", createCommand},
		"conversation send":   {"[choices] ID [PROMPT]", sendCommand},
		"conversation switch": {"(--provider NAME [choices] | --login ACCOUNT) ID", switchCommand},
		"models list":         {"[--for ask|jobs|chat]", modelsCommand},
		"models refresh":      {"ACCOUNT", refreshCommand},
		"policy show":         {"", showCommand((*aicli.Client).Policy)},
		"policy set":          {"[--reset FIELD] [FIELD=VALUE ...]", setCommand((*aicli.Client).Policy, (*aicli.Client).UpdatePolicy)},
		"preferences show":    {"", showCommand((*aicli.Client).Preferences)},
		"preferences set":     {"[--reset FIELD] [FIELD=VALUE ...]", setCommand((*aicli.Client).Preferences, (*aicli.Client).UpdatePreferences)},
	}
}

// findCommand splits args into a command name and the rest. ok is false for the form that starts with a
// flag, which runs one CLI directly.
func findCommand(args []string) (name string, rest []string, ok bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return "", args, false
	}
	switch args[0] {
	case "conversation", "models", "policy", "preferences":
		if len(args) > 1 {
			return args[0] + " " + args[1], args[2:], true
		}
	}
	return args[0], args[1:], true
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: aicli-run COMMAND [--config FILE] [--json] ...")
	table := commands()
	for _, name := range slices.Sorted(maps.Keys(table)) {
		fmt.Fprintf(w, "  aicli-run %s %s\n", name, table[name].usage)
	}
	fmt.Fprintln(w, "or, to run one CLI with the login in HOME: aicli-run --profile REF ... -- ARGS (see aicli-run -h)")
}

// runTerminal runs a command and returns the exit status: 0, or 2 for a wrong request, or 1.
func runTerminal(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer, d deps) int {
	cmd, ok := commands()[name]
	if !ok {
		fmt.Fprintf(stderr, "aicli-run: unknown command %q\n", name)
		usage(stderr)
		return exitUsageErr
	}
	fs := flag.NewFlagSet("aicli-run "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	t := &terminal{stdin: stdin, stdout: stdout, stderr: stderr}
	config := fs.String("config", "", "host configuration (default: $"+configEnv+")")
	verbose := fs.Bool("v", false, "log to stderr")
	fs.BoolVar(&t.json, "json", false, "print the result as JSON")
	action := cmd.define(fs)
	if err := fs.Parse(args); err != nil {
		return exitUsageErr
	}
	t.args = fs.Args()
	if *config == "" && d.getenv != nil {
		*config, _ = d.getenv(configEnv)
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "aicli-run:", err)
		return exitUsageErr
	}
	if *config == "" {
		return fail(errors.New("no host configuration: give --config or set " + configEnv))
	}
	cfg, err := readConfig(*config)
	if err != nil {
		return fail(err)
	}
	logger := slog.New(slog.DiscardHandler)
	if *verbose {
		logger = slog.New(slog.NewTextHandler(stderr, nil))
	}
	if t.client, err = openClient(cfg, d, logger); err != nil {
		return fail(err)
	}
	err = action(ctx, t)
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if cerr := t.client.Close(stop); err == nil && cerr != nil {
		err = cerr
	}
	code := report(stderr, err)
	switch routing.KindOf(err) {
	case routing.KindUnsupportedCapability, routing.KindCatalogUnavailable:
		noteHostTools(stderr, d)
	}
	return code
}

// noteHostTools names the installed CLIs that replace those of the image: an old one is a common reason
// why a CLI has no record or no model list, and the error cannot say so.
func noteHostTools(stderr io.Writer, d deps) {
	if d.hostTools == nil {
		return
	}
	tools, err := d.hostTools()
	if err != nil {
		return // the run itself reports a store that cannot be read
	}
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		fmt.Fprintf(stderr, "aicli-run: note: %s %s, installed on this machine, replaces the image's (see aicli-tools list)\n", name, tools[name])
	}
}

// report prints an error with its kind, and nothing of what is behind it: that may be CLI output.
func report(stderr io.Writer, err error) int {
	if err == nil {
		return exitOK
	}
	var e *routing.Error
	if !errors.As(err, &e) {
		fmt.Fprintln(stderr, "aicli-run:", err)
		return exitRunFail
	}
	fmt.Fprintf(stderr, "aicli-run: %s: %s\n", e.Kind, e.Detail)
	if !e.RetryAfter.IsZero() {
		fmt.Fprintln(stderr, "aicli-run: try again after", e.RetryAfter.Format(time.RFC3339))
	}
	if e.Kind == routing.KindInvalidRequest || e.Kind == routing.KindSelectionConflict {
		return exitUsageErr
	}
	return exitRunFail
}

func invalid(detail string) error { return routing.Fail(routing.KindInvalidRequest, detail) }

// selection adds the flags that choose a route. They take names; the client checks them against the
// same lists and settings as every other caller's.
func selection(fs *flag.FlagSet) func() []aicli.Option {
	var sel routing.Selection
	var profile string
	fs.StringVar(&sel.Provider, "provider", "", "use this CLI")
	fs.StringVar(&sel.Model, "model", "", "use the model with this shared name")
	fs.StringVar(&sel.RawModel, "raw-model", "", "use exactly this model name of the CLI given with --provider")
	fs.StringVar((*string)(&sel.Tier), "tier", "", "use models of this quality: low, medium or high")
	fs.StringVar((*string)(&sel.Effort), "effort", "", "reasoning effort: low, medium, high, xhigh or max")
	fs.StringVar(&sel.RawEffort, "raw-effort", "", "one of the CLI's own effort levels, with --raw-model")
	fs.StringVar(&profile, "profile", "", "use only this profile")
	for _, f := range []struct {
		name string
		to   **bool
	}{
		{"provider", &sel.ProviderFallback}, {"model", &sel.ModelFallback}, {"effort", &sel.EffortFallback}, {"tier", &sel.TierFallback},
	} {
		fs.BoolFunc(f.name+"-fallback", "whether another "+f.name+" may serve the call (=false forbids it)", func(v string) error {
			if v != "true" && v != "false" {
				return errors.New("want true or false")
			}
			allow := v == "true"
			*f.to = &allow
			return nil
		})
	}
	return func() []aicli.Option {
		if sel.RawModel != "" {
			sel.RawProvider = sel.Provider
		}
		opts := []aicli.Option{aicli.WithSelection(sel)}
		if profile != "" {
			opts = append(opts, aicli.WithProfile(profile))
		}
		return opts
	}
}

// prompt is the argument at position i, or stdin when it is missing or "-".
func (t *terminal) prompt(i int) (string, error) {
	if len(t.args) > i+1 {
		return "", invalid("too many arguments; quote the prompt")
	}
	if len(t.args) == i+1 && t.args[i] != "-" {
		return t.args[i], nil
	}
	b, err := io.ReadAll(io.LimitReader(t.stdin, maxPromptBytes+1))
	if err != nil {
		return "", fmt.Errorf("read the prompt: %w", err)
	}
	if len(b) > maxPromptBytes {
		return "", invalid("the prompt is too long")
	}
	return string(b), nil
}

func (t *terminal) only(n int, what string) error {
	if len(t.args) != n {
		return invalid(what)
	}
	return nil
}

func (t *terminal) printJSON(v any) error {
	enc := json.NewEncoder(t.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func describe(provider, canonical, raw string, tier model.Tier, effort model.Effort, rawEffort string) string {
	s := provider + " " + raw
	if canonical != "" && canonical != raw {
		s += " (" + canonical + ")"
	}
	if tier != "" {
		s += ", " + string(tier)
	}
	switch {
	case effort != "":
		s += ", effort " + string(effort)
	case rawEffort != "":
		s += ", effort " + rawEffort
	}
	return s
}

func (t *terminal) printResult(res aicli.Result, err error) error {
	if err != nil {
		if res.Route.Provider != "" {
			fmt.Fprintf(t.stderr, "aicli-run: tried %d times, last with %s\n", res.Dispatches, describe(res.Route.Provider, res.Route.Model, res.Route.RawModel, res.Route.Tier, res.Route.Effort, res.Route.RawEffort))
		}
		for i, a := range res.Attempts {
			fmt.Fprintf(t.stderr, "aicli-run: attempt %d: %s %s: %s after %s\n", i+1, a.Provider, a.RawModel, a.Reason, a.Elapsed.Round(100*time.Millisecond))
		}
		return err
	}
	if t.json {
		return t.printJSON(res)
	}
	fmt.Fprintln(t.stdout, res.Text)
	fmt.Fprintf(t.stderr, "aicli-run: answered by %s\n", describe(res.Route.Provider, res.Route.Model, res.Route.RawModel, res.Route.Tier, res.Route.Effort, res.Route.RawEffort))
	for _, f := range res.Dropped {
		fmt.Fprintf(t.stderr, "aicli-run: your saved %s did not fit this call\n", f)
	}
	return nil
}

func askCommand(fs *flag.FlagSet) func(context.Context, *terminal) error {
	opts := selection(fs)
	return func(ctx context.Context, t *terminal) error {
		prompt, err := t.prompt(0)
		if err != nil {
			return err
		}
		return t.printResult(t.client.Ask(ctx, prompt, opts()...))
	}
}

func (t *terminal) progress(e stream.Event) {
	if e.Kind == stream.KindToolUse && e.Tool != nil {
		fmt.Fprintln(t.stderr, "aicli-run: tool", e.Tool.Name)
	}
}

func taskCommand(fs *flag.FlagSet) func(context.Context, *terminal) error {
	opts := selection(fs)
	task := fs.String("task", "", "task of the host configuration (required)")
	return func(ctx context.Context, t *terminal) error {
		prompt, err := t.prompt(0)
		if err != nil {
			return err
		}
		return t.printResult(t.client.RunTask(ctx, *task, prompt, t.progress, opts()...))
	}
}

func createCommand(fs *flag.FlagSet) func(context.Context, *terminal) error {
	opts := selection(fs)
	var set aicli.ConversationSettings
	fs.StringVar(&set.Task, "task", "", "task of the host configuration (required)")
	fs.StringVar(&set.Title, "title", "", "title")
	fs.BoolVar(&set.LockModel, "lock-model", false, "messages may not choose another model")
	fs.BoolVar(&set.LockEffort, "lock-effort", false, "messages may not choose another effort")
	return func(ctx context.Context, t *terminal) error {
		if err := t.only(0, "unexpected argument"); err != nil {
			return err
		}
		h, err := t.client.NewConversation(ctx, set, opts()...)
		if err != nil {
			return err
		}
		info, err := h.Info(ctx)
		if err != nil {
			return err
		}
		if !t.json {
			fmt.Fprintln(t.stdout, h.ID())
		}
		return t.printRoute(h.ID(), info.Route)
	}
}

func (t *terminal) printRoute(id string, r conversation.RouteView) error {
	if t.json {
		return t.printJSON(struct {
			ID           string                 `json:"id"`
			Route        conversation.TurnRoute `json:"route"`
			SwitchTo     string                 `json:"switchTo,omitempty"`
			AnotherLogin bool                   `json:"anotherLogin,omitempty"`
		}{id, r.Now, r.SwitchTo, r.AnotherLogin})
	}
	fmt.Fprintf(t.stderr, "aicli-run: bound to %s\n", describeTurn(r.Now))
	if r.SwitchTo != "" {
		fmt.Fprintf(t.stderr, "aicli-run: the next message goes to %s\n", r.SwitchTo)
	}
	if r.AnotherLogin {
		fmt.Fprintf(t.stderr, "aicli-run: the next message goes to another login of %s\n", r.Now.Provider)
	}
	return nil
}

func describeTurn(r conversation.TurnRoute) string {
	return describe(r.Provider, r.Model, r.RawModel, r.Tier, r.Effort, r.RawEffort)
}

// anyLogin is what --login takes for any login but the one in use.
const anyLogin = "other"

func switchCommand(fs *flag.FlagSet) func(context.Context, *terminal) error {
	opts := selection(fs)
	login := fs.String("login", "", "stay with the provider and go on under this account; \""+anyLogin+"\" takes any other one")
	return func(ctx context.Context, t *terminal) error {
		if err := t.only(1, "give one conversation ID"); err != nil {
			return err
		}
		h := t.client.Conversation(t.args[0])
		change := func() (conversation.RouteView, error) { return h.SwitchProvider(ctx, opts()...) }
		if *login != "" {
			alone := true
			fs.Visit(func(f *flag.Flag) { alone = alone && slices.Contains([]string{"login", "json", "v"}, f.Name) })
			if !alone {
				return invalid("--login keeps the provider and the model, so it takes no other choices")
			}
			id := *login
			if id == anyLogin {
				id = ""
			}
			change = func() (conversation.RouteView, error) { return h.SwitchLogin(ctx, id) }
		}
		r, err := change()
		if err != nil {
			return err
		}
		return t.printRoute(t.args[0], r)
	}
}

func sendCommand(fs *flag.FlagSet) func(context.Context, *terminal) error {
	opts := selection(fs)
	messageID := fs.String("message-id", "", "makes the command safe to repeat: the same ID is not sent twice (default: a new one)")
	return func(ctx context.Context, t *terminal) error {
		if len(t.args) == 0 {
			return invalid("give a conversation ID")
		}
		prompt, err := t.prompt(1)
		if err != nil {
			return err
		}
		if *messageID == "" {
			*messageID = rand.Text()
		}
		// A turn whose process died would keep the conversation busy; only expired ones are touched.
		if _, err := t.client.ConversationService().RecoverStale(ctx); err != nil {
			return aicli.ConversationError(ctx, err)
		}
		h := t.client.Conversation(t.args[0])
		turn, repeated, err := h.Send(ctx, prompt, *messageID, opts()...)
		if err != nil {
			return err
		}
		if repeated {
			// The turn belongs to another process. If that one died, or dies now, nobody but this command
			// is there to end the turn once it expired.
			defer recoverWhile(ctx, t.client.ConversationService())()
		}
		text, told, err := t.follow(ctx, h, turn.ID)
		if ctx.Err() != nil {
			// The turn runs in this process, so it is ended before the process is.
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
			defer cancel()
			ctx = stop
			if err := h.Cancel(ctx, turn.ID); err != nil && routing.KindOf(err) != routing.KindConflict {
				return err
			}
		} else if err != nil {
			return err
		}
		if turn, err = h.Wait(ctx, turn.ID); err != nil {
			return err
		}
		if t.json {
			out := map[string]any{"turn": turn.ID, "status": turn.Status, "repeated": repeated, "text": text}
			if turn.Route != nil {
				out["route"] = turn.Route
			}
			if told != "" {
				out["history"] = told
			}
			if turn.Failure != "" {
				out["error"] = map[string]string{"code": string(turn.Failure), "message": turn.Reason}
			}
			if err := t.printJSON(out); err != nil {
				return err
			}
		} else if r := turn.Route; r != nil {
			fmt.Fprintf(t.stderr, "aicli-run: answered by %s\n", describeTurn(*r))
			if s := describeHistory(told); s != "" {
				fmt.Fprintf(t.stderr, "aicli-run: %s\n", s)
			}
		}
		return aicli.TurnError(turn)
	}
}

// describeHistory says what a new session was told about the conversation (conversation.MetaHistory).
func describeHistory(told string) string {
	switch told {
	case conversation.HistoryComplete:
		return "the new session was told the whole conversation"
	case conversation.HistorySummary:
		return "the new session was told the latest messages and a summary of the older ones"
	case conversation.HistoryPartial:
		return "the new session was not told everything: older messages did not fit and could not be summarized"
	}
	return ""
}

// recoverEvery is how often a command that waits for another process's turn looks whether it expired.
const recoverEvery = 2 * time.Second

// recoverWhile keeps ending expired turns until the returned function is called.
func recoverWhile(ctx context.Context, s *conversation.Service) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(recoverEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				// The service logs what it cannot recover, and the next tick tries again.
				_, _ = s.RecoverStale(ctx)
			}
		}
	}()
	return func() { cancel(); <-done }
}

// follow prints a turn's answer while it is written. It returns the answer, and what a new session was told
// about the conversation (conversation.MetaHistory).
func (t *terminal) follow(ctx context.Context, h *aicli.Conversation, turnID string) (answer, told string, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := h.Subscribe(ctx, 0)
	if err != nil {
		return "", "", err
	}
	var text strings.Builder
	afterTool := false
	for e := range events {
		if e.TurnID != turnID {
			continue
		}
		switch e.Kind {
		case stream.KindAssistantText:
			said := e.Text
			if afterTool && text.Len() > 0 {
				said = "\n\n" + said // another message than the one before the tool
			}
			afterTool = false
			text.WriteString(said)
			if !t.json {
				fmt.Fprint(t.stdout, said)
			}
		case stream.KindToolUse:
			afterTool = true
			t.progress(stream.Event{Kind: e.Kind, Tool: e.Tool})
		case stream.KindTurnCompleted, stream.KindTurnFailed, stream.KindTurnCancelled:
			if !t.json && text.Len() > 0 {
				fmt.Fprintln(t.stdout)
			}
			return text.String(), e.Meta[conversation.MetaHistory], nil
		}
	}
	return text.String(), "", nil
}

func modelsCommand(fs *flag.FlagSet) func(context.Context, *terminal) error {
	op := fs.String("for", string(routing.OpAsk), "the kind of call: ask, jobs or chat")
	return func(ctx context.Context, t *terminal) error {
		if err := t.only(0, "unexpected argument"); err != nil {
			return err
		}
		cat, err := t.client.Catalog(ctx, routing.Operation(*op))
		if err != nil {
			return err
		}
		if t.json {
			return t.printJSON(cat)
		}
		w := tabwriter.NewWriter(t.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "PROVIDER\tMODEL\tRAW MODEL\tTIER\tEFFORTS\tNOTE")
		for _, p := range cat.Providers {
			var notes []string
			if p.Stale {
				notes = append(notes, "stale")
			}
			if p.Static {
				notes = append(notes, "static")
			}
			if p.Unavailable != "" {
				fmt.Fprintf(w, "%s\t-\t-\t-\t-\t%s\n", p.Name, p.Unavailable)
			}
			for _, m := range p.Models {
				note := notes
				if m.Hidden {
					note = append(slices.Clone(note), "hidden")
				}
				if m.OnlyNamed {
					note = append(slices.Clone(note), "only when named")
				}
				var efforts []string
				for _, e := range m.Efforts {
					efforts = append(efforts, string(e))
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, dash(m.ID), m.RawID, dash(string(m.Tier)), dash(strings.Join(append(efforts, m.RawEfforts...), ",")), dash(strings.Join(note, ",")))
			}
		}
		return w.Flush()
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func refreshCommand(*flag.FlagSet) func(context.Context, *terminal) error {
	return func(ctx context.Context, t *terminal) error {
		if err := t.only(1, "give one account ID"); err != nil {
			return err
		}
		return t.client.Refresh(ctx, t.args[0])
	}
}

type settingsOutput struct {
	Revision  uint64                           `json:"revision"`
	Settings  routing.Settings                 `json:"settings"`
	Effective routing.Settings                 `json:"effective"`
	Sources   map[routing.Field]routing.Source `json:"sources"`
	Editable  []routing.Field                  `json:"editable"`
}

// printSettings prints JSON with or without --json: the values are.
func (t *terminal) printSettings(s aicli.Settings) error {
	return t.printJSON(settingsOutput{s.Revision, s.Own, s.Effective.Settings, s.Effective.Origin, s.Editable})
}

type (
	readSettings   = func(*aicli.Client, context.Context) (aicli.Settings, error)
	changeSettings = func(*aicli.Client, context.Context, routing.Patch, uint64) (aicli.Settings, error)
)

func showCommand(read readSettings) func(*flag.FlagSet) func(context.Context, *terminal) error {
	return func(*flag.FlagSet) func(context.Context, *terminal) error {
		return func(ctx context.Context, t *terminal) error {
			if err := t.only(0, "unexpected argument"); err != nil {
				return err
			}
			s, err := read(t.client, ctx)
			if err != nil {
				return err
			}
			return t.printSettings(s)
		}
	}
}

func setCommand(read readSettings, change changeSettings) func(*flag.FlagSet) func(context.Context, *terminal) error {
	return func(fs *flag.FlagSet) func(context.Context, *terminal) error {
		var reset []routing.Field
		fs.Func("reset", "remove the override of this field (repeatable)", func(f string) error {
			reset = append(reset, routing.Field(f))
			return nil
		})
		revision := fs.Int64("revision", -1, "change only this revision, as printed by show (default: the current one)")
		return func(ctx context.Context, t *terminal) error {
			set, err := parseSettings(t.args)
			if err != nil {
				return err
			}
			if len(t.args)+len(reset) == 0 {
				return invalid("nothing to change")
			}
			at := uint64(max(*revision, 0))
			if *revision < 0 {
				cur, err := read(t.client, ctx)
				if err != nil {
					return err
				}
				at = cur.Revision
			}
			s, err := change(t.client, ctx, routing.Patch{Set: set, Reset: reset}, at)
			if err != nil {
				return err
			}
			return t.printSettings(s)
		}
	}
}

// parseSettings reads FIELD=VALUE pairs. A value is JSON; text that is not needs no quotes.
func parseSettings(pairs []string) (routing.Settings, error) {
	fields := map[string]json.RawMessage{}
	for _, p := range pairs {
		name, value, ok := strings.Cut(p, "=")
		if _, twice := fields[name]; !ok || twice {
			return routing.Settings{}, invalid("want FIELD=VALUE, each field once")
		}
		raw := json.RawMessage(value)
		if !json.Valid(raw) {
			raw, _ = json.Marshal(value) // a string always has a JSON form
		}
		fields[name] = raw
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return routing.Settings{}, fmt.Errorf("read the settings: %w", err)
	}
	var s routing.Settings
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return routing.Settings{}, &routing.Error{Kind: routing.KindInvalidRequest, Detail: "a field is unknown or its value has the wrong form", Err: err}
	}
	return s, nil
}
