package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/baby-hero-404/aicli"
	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/conversation"
	convstore "github.com/baby-hero-404/aicli/conversation/filestore"
	"github.com/baby-hero-404/aicli/discovery"
	modelstore "github.com/baby-hero-404/aicli/discovery/filestore"
	"github.com/baby-hero-404/aicli/internal/storage"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
	policystore "github.com/baby-hero-404/aicli/routing/filestore"
	"github.com/baby-hero-404/aicli/run"
)

// configEnv names the host configuration when --config is not given.
const configEnv = "AICLI_CONFIG"

// hostConfig is the file that says who the terminal acts as and what it may use. Whoever can write it
// decides that, so it belongs to the host's administrator.
type hostConfig struct {
	// Subject is required, so that nobody uses accounts without having said as whom.
	Subject *struct {
		User   string   `json:"user"`
		Groups []string `json:"groups"`
		Admin  bool     `json:"admin"`
	} `json:"subject"`
	// AccountStore is the directory aicli-auth signs in to. State holds model lists, settings,
	// conversations and CLI sessions. Both are absolute.
	AccountStore string `json:"account_store"`
	State        string `json:"state"`
	Image        string `json:"image"`
	Memory       string `json:"memory"`
	// Providers in order of preference; empty means every built-in CLI.
	Providers []providerConfig `json:"providers"`
	// Tasks are what --task can name.
	Tasks map[string]taskConfig `json:"tasks"`
	// Settings are the host's defaults, below those of `policy set`.
	Settings routing.Settings `json:"settings"`
	// ModelRules are the reviewed models. StaticModels are lists that somebody verified for one exact
	// CLI version, for logins whose own list cannot be had.
	ModelRules   []model.Rule           `json:"model_rules"`
	StaticModels []discovery.StaticList `json:"static_models"`
	// SwitchTo are the providers that may be shown a conversation that began elsewhere.
	SwitchTo []string `json:"switch_to"`
	// AllowUnverifiedJobs is aicli.Config.AllowUnverifiedJobs.
	AllowUnverifiedJobs bool     `json:"allow_unverified_jobs"`
	TextTimeout         duration `json:"text_timeout"`
}

type providerConfig struct {
	Name string `json:"name"`
	// Text and Agent are profile names; without either the built-in ones are used.
	Text  string `json:"text"`
	Agent string `json:"agent"`
	// The rest is routing.ProviderPermission.
	Models     []string            `json:"models"`
	Hidden     []string            `json:"hidden"`
	Aliases    []string            `json:"aliases"`
	RawEfforts map[string][]string `json:"raw_efforts"`
}

type taskConfig struct {
	Workspace   string   `json:"workspace"`
	ReadOnly    bool     `json:"read_only"`
	Network     string   `json:"network"`
	Timeout     duration `json:"timeout"`
	IdleTimeout duration `json:"idle_timeout"`
}

// duration is written as in "30m".
type duration time.Duration

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`want a duration such as "30m"`)
	}
	v, err := time.ParseDuration(s)
	if err != nil || v < 0 {
		return fmt.Errorf("want a duration such as \"30m\", got %q", s)
	}
	*d = duration(v)
	return nil
}

func builtinProviders() []providerConfig {
	return []providerConfig{
		{Name: "claude", Text: "claude_code_notools", Agent: "claude_code"},
		{Name: "codex", Text: "openai_codex_notools", Agent: "openai_codex"},
		{Name: "agy", Agent: "antigravity"},
	}
}

func readConfig(path string) (*hostConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the configuration: %w", err)
	}
	var c hostConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: something follows the configuration", path)
	}
	switch {
	case c.Subject == nil:
		return nil, fmt.Errorf("%s: subject is required; {} means global accounts only", path)
	case !filepath.IsAbs(c.AccountStore), !filepath.IsAbs(c.State):
		return nil, fmt.Errorf("%s: account_store and state must be absolute paths", path)
	}
	for key, t := range c.Tasks {
		if !filepath.IsAbs(t.Workspace) {
			return nil, fmt.Errorf("%s: the workspace of task %q must be an absolute path", path, key)
		}
	}
	builtins := builtinProviders()
	if len(c.Providers) == 0 {
		c.Providers = builtins
	}
	for i, p := range c.Providers {
		if p.Text != "" || p.Agent != "" {
			continue
		}
		for _, b := range builtins {
			if b.Name == p.Name {
				c.Providers[i].Text, c.Providers[i].Agent = b.Text, b.Agent
			}
		}
	}
	return &c, nil
}

func (c *hostConfig) subject() account.Subject {
	return account.Subject{UserID: c.Subject.User, Groups: c.Subject.Groups, IsAdmin: c.Subject.Admin}
}

func (c *hostConfig) permissions() routing.Permissions {
	p := routing.Permissions{EditPolicy: c.Subject.Admin}
	for _, x := range c.Providers {
		p.Providers = append(p.Providers, routing.ProviderPermission{Name: x.Name, Models: x.Models, Hidden: x.Hidden, Aliases: x.Aliases, RawEfforts: x.RawEfforts})
	}
	return p
}

func (c *hostConfig) workspace(_ context.Context, _ account.Subject, key, _ string) (aicli.Task, error) {
	t, ok := c.Tasks[key]
	if !ok {
		return aicli.Task{}, routing.Fail(routing.KindForbidden, "the configuration has no such task")
	}
	return aicli.Task{
		Workspace: t.Workspace, ReadOnly: t.ReadOnly, NetworkMode: t.Network,
		Timeout: time.Duration(t.Timeout), IdleTimeout: time.Duration(t.IdleTimeout),
	}, nil
}

// checkState refuses a state directory that something else uses, before any store writes to it. Each store
// checks its own part again, with the format.
func checkState(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the state directory: %w", err)
	}
	for _, e := range entries {
		if !slices.Contains([]string{"models", "routing", "conversations", "sessions"}, e.Name()) {
			return fmt.Errorf("%w: the state directory also holds %s; use a new one", storage.ErrUnsupported, e.Name())
		}
		part := filepath.Join(dir, e.Name())
		files, err := os.ReadDir(part)
		if err != nil {
			return fmt.Errorf("read the state directory: %w", err)
		}
		if len(files) > 0 && !slices.ContainsFunc(files, func(f os.DirEntry) bool { return strings.HasPrefix(f.Name(), storage.MarkerName) }) {
			return fmt.Errorf("%w: %s was made by an older version or by something else; use a new state directory", storage.ErrUnsupported, part)
		}
	}
	return nil
}

// openClient builds the client that the configuration describes.
func openClient(c *hostConfig, d deps, logger *slog.Logger) (*aicli.Client, error) {
	memory := c.Memory
	if memory == "" {
		memory = defaultMemory
	}
	bytes, err := parseMemory(memory)
	if err != nil {
		return nil, err
	}
	if err := checkState(c.State); err != nil {
		return nil, err
	}
	store, err := d.openAccountStore(c.AccountStore)
	if err != nil {
		return nil, fmt.Errorf("open the account store: %w", err)
	}
	if err := os.MkdirAll(c.State, 0o700); err != nil {
		return nil, fmt.Errorf("create the state directory: %w", err)
	}
	cache, err := modelstore.New(filepath.Join(c.State, "models"))
	if err != nil {
		return nil, err
	}
	policy, err := policystore.New(filepath.Join(c.State, "routing"))
	if err != nil {
		return nil, err
	}
	conversations, err := convstore.New(filepath.Join(c.State, "conversations"))
	if err != nil {
		return nil, err
	}
	rules, err := model.NewRules(c.ModelRules...)
	if err != nil {
		return nil, err
	}
	rt, err := d.newRuntime(dockerConfig(c.Image, defaultPidsLimit, bytes, defaultCPUs))
	if err != nil {
		return nil, fmt.Errorf("create runtime: %w", err)
	}
	var runner aicli.Runner = &run.Runner{Runtime: rt}
	if d.newRunner != nil {
		runner = d.newRunner(rt)
	}
	models, err := discovery.New(discovery.Config{Accounts: store, Cache: cache, Runner: runner, Rules: rules, Static: c.StaticModels, Logger: logger})
	if err != nil {
		return nil, err
	}
	var transfer *conversation.Transfer
	if len(c.SwitchTo) > 0 {
		transfer = &conversation.Transfer{Grant: func(_ context.Context, _ conversation.Principal, _ conversation.Conversation, provider string) (bool, error) {
			return slices.Contains(c.SwitchTo, provider), nil
		}}
	}
	var providers []aicli.Provider
	for _, p := range c.Providers {
		providers = append(providers, aicli.Provider{Name: p.Name, Text: p.Text, Agent: p.Agent})
	}
	return aicli.NewClient(aicli.Config{
		Runner: runner, Accounts: models.Watch(store), Models: models, Providers: providers,
		Identity:    func(context.Context) (account.Subject, error) { return c.subject(), nil },
		Permissions: func(context.Context, account.Subject) (routing.Permissions, error) { return c.permissions(), nil },
		Settings:    c.Settings, Policy: policy, Text: aicli.TextLimits{Timeout: time.Duration(c.TextTimeout)},
		AllowUnverifiedJobs: c.AllowUnverifiedJobs, Workspace: c.workspace,
		Logger: logger,
		Conversations: &conversation.Config{
			Store:   conversations,
			Routing: &conversation.Routing{StateRoot: filepath.Join(c.State, "sessions"), MoveLogins: true, Transfer: transfer},
		},
	})
}
