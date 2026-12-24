package cli

// ModelPolicy is what a provider's own terms say about one of its models, whatever the CLI's version.
type ModelPolicy struct {
	// OnlyNamed keeps the model out of automatic selection: it runs only when a call names it.
	OnlyNamed bool
	// QuotaGroup names the limit that the model shares with the others of the group; empty when it shares
	// none that is known. It means something within one login only.
	QuotaGroup string
}

// ModelPolicer is implemented by the adapter of a provider that does not treat all its models alike.
type ModelPolicer interface {
	// ModelPolicy is asked about the CLI's own ID of a model, also one that nobody has seen before.
	ModelPolicy(id string) ModelPolicy
}

// PolicyOf returns what a says about the model id; the zero value when it has nothing to say.
func PolicyOf(a Adapter, id string) ModelPolicy {
	if p, ok := a.(ModelPolicer); ok {
		return p.ModelPolicy(id)
	}
	return ModelPolicy{}
}
