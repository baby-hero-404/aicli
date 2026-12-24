package aicli

import (
	"context"
	"encoding/json"

	"github.com/baby-hero-404/aicli/cli/profileset"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
)

// Option is one choice of a call. What an option names binds the call; naming a thing twice is an
// error.
type Option func(*choices) error

type choices struct {
	sel    routing.Selection
	schema json.RawMessage
	keys   []string
	// profile is one more constraint on the provider.
	profile string
	given   map[string]bool
	// view is what the keys were checked against, for the plan of the same call.
	view *view
}

// collect applies the options for whoever calls.
func (c *Client) collect(ctx context.Context, opts []Option) (choices, error) {
	ch, err := collect(opts)
	if err == nil && len(ch.keys) > 0 {
		err = c.openChoices(ctx, &ch)
	}
	return ch, err
}

// constrain applies the named profile, which must be the one that serves op.
func (c *Client) constrain(ch *choices, op routing.Operation) error {
	if ch.profile == "" {
		return nil
	}
	prof, _ := profileset.Lookup(ch.profile)
	p, ok := c.provider(prof.CLI)
	if !ok || (ch.profile != p.Text && ch.profile != p.Agent) {
		return routing.Fail(routing.KindNoEligibleRoute, "nothing that you may use matches the profile")
	}
	for _, name := range []string{ch.sel.Provider, ch.sel.RawProvider} {
		if name != "" && name != p.Name {
			return routing.Fail(routing.KindSelectionConflict, "the profile belongs to another provider")
		}
	}
	if ch.profile != p.profile(op) {
		return routing.Fail(routing.KindUnsupportedCapability, "the profile is not for this kind of call")
	}
	if f := ch.sel.ProviderFallback; f != nil && *f {
		return routing.Fail(routing.KindSelectionConflict, "a profile leaves no other provider to fall back to")
	}
	no := false
	ch.sel.Provider, ch.sel.ProviderFallback = p.Name, &no // whatever the settings allow
	return nil
}

func collect(opts []Option) (choices, error) {
	c := choices{given: map[string]bool{}}
	for _, o := range opts {
		if o == nil {
			return choices{}, routing.Fail(routing.KindInvalidRequest, "an option is nil")
		}
		if err := o(&c); err != nil {
			return choices{}, err
		}
	}
	return c, c.sel.Validate()
}

// once refuses a second option of a kind, and an empty value.
func once(kind string, empty bool, set func(*choices)) Option {
	return func(c *choices) error {
		if c.given[kind] {
			return routing.Fail(routing.KindInvalidRequest, "the "+kind+" is given twice")
		}
		if empty {
			return routing.Fail(routing.KindInvalidRequest, "the "+kind+" is empty")
		}
		c.given[kind] = true
		set(c)
		return nil
	}
}

// WithProvider uses one CLI, by name.
func WithProvider(name string) Option {
	return once("provider", name == "", func(c *choices) { c.sel.Provider = name })
}

// WithTier uses models of one quality. It says nothing about reasoning effort.
func WithTier(t model.Tier) Option {
	return once("tier", t == "", func(c *choices) { c.sel.Tier = t })
}

// WithModel uses the model with this canonical ID, on any CLI that has it.
func WithModel(canonical string) Option {
	return once("model", canonical == "", func(c *choices) { c.sel.Model = canonical })
}

// WithRawModel uses exactly this spelling on exactly this CLI.
func WithRawModel(provider, id string) Option {
	return once("raw model", provider == "" || id == "", func(c *choices) { c.sel.RawProvider, c.sel.RawModel = provider, id })
}

// WithEffort uses a level of the canonical scale: low, medium, high, xhigh or max.
func WithEffort(e model.Effort) Option {
	return once("effort", e == "", func(c *choices) { c.sel.Effort = e })
}

// WithRawEffort uses one of the CLI's own levels. It needs WithRawModel and the host's permission.
func WithRawEffort(level string) Option {
	return once("raw effort", level == "", func(c *choices) { c.sel.RawEffort = level })
}

// WithProviderFallback says whether another provider may serve the call when the named one cannot.
func WithProviderFallback(allow bool) Option {
	return once("provider fallback", false, func(c *choices) { c.sel.ProviderFallback = &allow })
}

// WithModelFallback says whether another model may serve the call when the named one cannot.
func WithModelFallback(allow bool) Option {
	return once("model fallback", false, func(c *choices) { c.sel.ModelFallback = &allow })
}

// WithEffortFallback says whether the next lower effort may be used when the named one is not there.
func WithEffortFallback(allow bool) Option {
	return once("effort fallback", false, func(c *choices) { c.sel.EffortFallback = &allow })
}

// WithTierFallback says whether a lower tier may be used when the named one is out of quota.
func WithTierFallback(allow bool) Option {
	return once("tier fallback", false, func(c *choices) { c.sel.TierFallback = &allow })
}

// WithSchema asks for an answer that follows a JSON schema. aicli delivers the schema to the CLI and
// does not check the answer. The schema must come from trusted code.
func WithSchema(schema json.RawMessage) Option {
	return once("schema", len(schema) == 0, func(c *choices) { c.schema = schema })
}

// WithSelection gives all routing choices at once, for a caller that has them as data. It cannot be
// combined with the options above, except WithSchema.
func WithSelection(sel routing.Selection) Option {
	return func(c *choices) error {
		for k := range c.given {
			if k != "schema" {
				return routing.Fail(routing.KindInvalidRequest, "a selection cannot be combined with other choices")
			}
		}
		for _, k := range []string{"provider", "tier", "model", "raw model", "effort", "raw effort", "provider fallback", "model fallback", "effort fallback", "tier fallback"} {
			c.given[k] = true
		}
		c.sel = sel
		return nil
	}
}

// WithChoices takes choices as the keys that Client.ChoiceList gave out. They are opened when the call
// needs them and fail with KindChoiceExpired when they are no longer good for the caller.
func WithChoices(keys ...string) Option {
	return once("choice keys", len(keys) == 0, func(c *choices) { c.keys = keys })
}

// WithProfile limits a call to one profile of the host's list, by name. No other provider serves it,
// whatever the settings allow, so it cannot be combined with WithProviderFallback(true).
func WithProfile(ref string) Option {
	return once("profile", ref == "", func(c *choices) { c.profile = ref })
}
