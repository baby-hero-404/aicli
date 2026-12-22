// Package sealed lets an exported constructor be called only from inside this module, tests
// included. A function that takes a Key cannot be called from another module: the type cannot be
// named there, and a literal cannot fill its unexported field.
package sealed

// Key proves that a call comes from this module.
type Key struct {
	_      [0]func()
	inside bool
}

// New returns a Key.
func New() Key { return Key{inside: true} }

// Valid reports whether k came from New.
func (k Key) Valid() bool { return k.inside }
