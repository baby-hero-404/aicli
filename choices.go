package aicli

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"slices"
	"time"

	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/routing"
)

// ChoiceTTL is how long a choice key is good for. It ends sooner when the model lists, the settings or the
// permissions behind it change.
const ChoiceTTL = 15 * time.Minute

// ChoiceList is a Catalog for a client that is not trusted: everything that can be chosen has a key, and
// only keys come back (WithChoices).
type ChoiceList struct {
	Revision  string    `json:"revision"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Tiers and Efforts are the ones that some model below has, lowest first; a model that runs only when
	// named adds no tier. Models are the canonical models, on whatever provider has them.
	Tiers     []Choice         `json:"tiers"`
	Efforts   []Choice         `json:"efforts"`
	Models    []Choice         `json:"models"`
	Providers []ProviderChoice `json:"providers"`
	// Fallbacks are the ones that a call may allow or forbid. One that the host forbids is not listed.
	Fallbacks []FallbackChoice `json:"fallbacks"`
}

// FallbackChoice is a constraint that a call may give up. Key allows it and DenyKey forbids it, for that
// call only; with neither the settings decide.
type FallbackChoice struct {
	Choice
	DenyKey string `json:"denyKey"`
}

// Choice is one thing to choose. Name is text for people.
type Choice struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// ProviderChoice is one provider with its own models.
type ProviderChoice struct {
	Choice
	Unavailable routing.Kind  `json:"unavailable,omitempty"`
	Stale       bool          `json:"stale,omitempty"`
	Static      bool          `json:"static,omitempty"`
	LiveAt      time.Time     `json:"liveAt,omitzero"`
	Models      []ModelChoice `json:"models"`
}

// ModelChoice is one model of one provider. Its key stands for exactly this spelling.
type ModelChoice struct {
	Choice
	// ID is the canonical ID, empty for a model that nobody reviewed.
	ID     string     `json:"id,omitempty"`
	RawID  string     `json:"rawId"`
	Tier   model.Tier `json:"tier,omitempty"`
	Hidden bool       `json:"hidden,omitempty"`
	// OnlyNamed models answer only when they are chosen, never for a tier or an effort alone.
	OnlyNamed bool `json:"onlyNamed,omitempty"`
	// Efforts are canonical levels. RawEfforts are the CLI's own; their keys go with this model's.
	Efforts    []model.Effort `json:"efforts"`
	RawEfforts []Choice       `json:"rawEfforts,omitempty"`
}

// choice is what a key says once it is opened.
type choice struct {
	User     string            `json:"u"`
	Revision string            `json:"r"`
	Until    time.Time         `json:"t"`
	Op       routing.Operation `json:"o"`
	Kind     string            `json:"k"`
	Provider string            `json:"p,omitempty"`
	Model    string            `json:"m,omitempty"`
	Value    string            `json:"v,omitempty"`
}

func choiceCipher(key []byte) (cipher.AEAD, error) {
	if key == nil {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, &routing.Error{Kind: routing.KindInternal, Detail: "no randomness for a key", Err: err}
		}
	}
	if len(key) != 32 {
		return nil, routing.Fail(routing.KindInvalidRequest, "ChoiceKey must have 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, &routing.Error{Kind: routing.KindInternal, Detail: "no cipher", Err: err}
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// ChoiceList returns the choices for one kind of call.
func (c *Client) ChoiceList(ctx context.Context, op routing.Operation) (ChoiceList, error) {
	v, err := c.view(ctx, nil)
	if err != nil {
		return ChoiceList{}, planError(ctx, err)
	}
	cat, err := c.catalog(v, op)
	if err != nil {
		return ChoiceList{}, err
	}
	who := v.who
	until := c.cfg.Now().Add(ChoiceTTL)
	out := ChoiceList{Revision: cat.Revision, ExpiresAt: until, Tiers: []Choice{}, Efforts: []Choice{}, Models: []Choice{}, Providers: []ProviderChoice{}, Fallbacks: []FallbackChoice{}}
	seal := func(x choice) string {
		x.User, x.Revision, x.Until, x.Op = who.subject.UserID, cat.Revision, until, op
		b, _ := json.Marshal(x) // strings and a time always marshal
		return base64.RawURLEncoding.EncodeToString(c.keys.Seal(nil, nil, b, nil))
	}
	var tiers []model.Tier
	var efforts []model.Effort
	var ids []string
	for _, p := range cat.Providers {
		pc := ProviderChoice{
			Choice:      Choice{Key: seal(choice{Kind: "provider", Provider: p.Name}), Name: p.Name},
			Unavailable: p.Unavailable, Stale: p.Stale, Static: p.Static, LiveAt: p.LiveAt, Models: []ModelChoice{},
		}
		for _, m := range p.Models {
			name := m.Name
			if name == "" {
				name = m.RawID
			}
			mc := ModelChoice{
				Choice: Choice{Key: seal(choice{Kind: "raw model", Provider: p.Name, Model: m.RawID}), Name: name},
				ID:     m.ID, RawID: m.RawID, Tier: m.Tier, Hidden: m.Hidden, OnlyNamed: m.OnlyNamed, Efforts: m.Efforts,
			}
			for _, raw := range m.RawEfforts {
				mc.RawEfforts = append(mc.RawEfforts, Choice{Key: seal(choice{Kind: "raw effort", Provider: p.Name, Model: m.RawID, Value: raw}), Name: raw})
			}
			pc.Models = append(pc.Models, mc)
			if m.Hidden {
				continue
			}
			efforts, ids = append(efforts, m.Efforts...), append(ids, m.ID)
			if !m.OnlyNamed {
				tiers = append(tiers, m.Tier) // a tier never leads to the others
			}
		}
		out.Providers = append(out.Providers, pc)
	}
	for _, t := range model.Tiers() {
		if slices.Contains(tiers, t) {
			out.Tiers = append(out.Tiers, Choice{Key: seal(choice{Kind: "tier", Value: string(t)}), Name: string(t)})
		}
	}
	for _, e := range model.Efforts() {
		if slices.Contains(efforts, e) {
			out.Efforts = append(out.Efforts, Choice{Key: seal(choice{Kind: "effort", Value: string(e)}), Name: string(e)})
		}
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if id != "" {
			out.Models = append(out.Models, Choice{Key: seal(choice{Kind: "model", Model: id}), Name: id})
		}
	}
	for _, f := range []struct {
		name   string
		forbid bool
	}{
		{"provider", who.perms.ForbidProviderFallback}, {"model", who.perms.ForbidModelFallback},
		{"effort", who.perms.ForbidEffortFallback}, {"tier", who.perms.ForbidTierFallback},
	} {
		if !f.forbid {
			out.Fallbacks = append(out.Fallbacks, FallbackChoice{
				Choice:  Choice{Key: seal(choice{Kind: "fallback", Value: f.name}), Name: f.name},
				DenyKey: seal(choice{Kind: "no fallback", Value: f.name}),
			})
		}
	}
	return out, nil
}

// openChoices turns keys into the choices they stand for. It says the same of every key that is not good:
// forged, foreign, old, or made from lists that have changed.
func (c *Client) openChoices(ctx context.Context, ch *choices) error {
	expired := routing.Fail(routing.KindChoiceExpired, "the choices have changed; fetch them again")
	v, err := c.view(ctx, nil)
	if err != nil {
		return planError(ctx, err)
	}
	var opened []choice
	for _, key := range ch.keys {
		raw, err := base64.RawURLEncoding.DecodeString(key)
		if err != nil {
			return expired
		}
		plain, err := c.keys.Open(nil, nil, raw, nil)
		var x choice
		if err != nil || json.Unmarshal(plain, &x) != nil || x.User != v.who.subject.UserID || !c.cfg.Now().Before(x.Until) {
			return expired
		}
		opened = append(opened, x)
	}
	for _, x := range opened {
		if x.Op != opened[0].Op || x.Revision != opened[0].Revision {
			return expired
		}
	}
	cat, err := c.catalog(v, opened[0].Op)
	if err != nil || cat.Revision != opened[0].Revision {
		return expired
	}
	ch.view = v
	for _, x := range opened {
		if err := x.apply(ch); err != nil {
			return err
		}
	}
	if err := ch.sel.Validate(); err != nil {
		return err
	}
	if ch.sel.RawEffort != "" && !slices.ContainsFunc(opened, func(x choice) bool {
		return x.Kind == "raw effort" && x.Provider == ch.sel.RawProvider && x.Model == ch.sel.RawModel
	}) {
		return routing.Fail(routing.KindSelectionConflict, "the effort belongs to another model")
	}
	return nil
}

func (x choice) apply(ch *choices) error {
	var o Option
	switch x.Kind {
	case "provider":
		o = WithProvider(x.Provider)
	case "model":
		o = WithModel(x.Model)
	case "raw model":
		o = WithRawModel(x.Provider, x.Model)
	case "tier":
		o = WithTier(model.Tier(x.Value))
	case "effort":
		o = WithEffort(model.Effort(x.Value))
	case "raw effort":
		o = WithRawEffort(x.Value)
	case "fallback", "no fallback":
		allow := x.Kind == "fallback"
		o = map[string]Option{
			"provider": WithProviderFallback(allow), "model": WithModelFallback(allow),
			"effort": WithEffortFallback(allow), "tier": WithTierFallback(allow),
		}[x.Value]
	}
	if o == nil {
		return routing.Fail(routing.KindChoiceExpired, "the choices have changed; fetch them again")
	}
	return o(ch)
}
