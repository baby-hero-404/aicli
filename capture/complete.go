package capture

import "fmt"

// Stages of CompleteError.
const (
	// StageValidate: the captured files are not a login, or the user may not save it.
	StageValidate = "validate"
	// StageStore: the login could not be stored.
	StageStore = "store"
)

// CompleteError is what a completion hook (wsgorilla.Handler.OnComplete) returns to say where it
// failed and for which account. It is for the operator's log, not for the client.
type CompleteError struct {
	Stage     string
	AccountID string
	Err       error
}

func (e *CompleteError) Error() string { return fmt.Sprintf("%s login: %v", e.Stage, e.Err) }

// Unwrap returns the cause.
func (e *CompleteError) Unwrap() error { return e.Err }
