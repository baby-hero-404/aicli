package routing

import (
	"context"
	"errors"
)

// Errors of a PolicyStore.
var (
	// ErrConflict: the settings changed since the caller read them.
	ErrConflict = errors.New("routing: the settings were changed meanwhile")
	// ErrCorruptSettings: stored settings cannot be read. They are never taken for empty ones, which
	// could allow more.
	ErrCorruptSettings = errors.New("routing: the stored settings are corrupt")
)

// Scope says whose settings a record holds. The zero value is the administrator's layer.
type Scope struct {
	// Subject is the caller whose own preferences these are.
	Subject string
}

// Stored is one saved layer.
type Stored struct {
	// Revision is 0 when nothing was ever saved, and grows with every write.
	Revision uint64   `json:"revision"`
	Settings Settings `json:"settings"`
}

// PolicyStore keeps the administrator's settings and the callers' preferences: only what they
// override, never the merged result. The host may implement it; storetest checks the contract. All
// methods are safe for concurrent use.
type PolicyStore interface {
	// Load returns the saved layer, or the zero Stored when there is none.
	Load(ctx context.Context, scope Scope) (Stored, error)
	// Save replaces the layer if its revision is still expected, else it changes nothing and returns
	// ErrConflict. It returns the new revision. A layer without a set field is kept, so that its
	// revision goes on growing.
	Save(ctx context.Context, scope Scope, settings Settings, expected uint64) (uint64, error)
}
