package sandbox

import (
	"context"
	"errors"
)

// Holder names the place where a run keeps its process and its staged credential files: the
// machine of the caller and the runtime (for a container runtime, which daemon). Only a runtime
// with an equal Holder can tell what became of that run. The zero Holder means "unknown".
type Holder struct {
	Machine string `json:"machine,omitempty"`
	Runtime string `json:"runtime,omitempty"`
}

// ErrCannotReclaim means the runtime cannot find what a dead worker left behind.
var ErrCannotReclaim = errors.New("sandbox: the runtime cannot reclaim abandoned runs")

// Reclaimer is implemented by a Runtime that can find, by CommandRequest.LeaseID, the runs of a
// worker that died before it could stop them and read back their credential files. It also keeps the
// files of a run that ended, if the command changed them, until Discard: the caller may die, or fail
// to store them, after Run returned. So does a run that may not have stopped (ErrNotStopped).
type Reclaimer interface {
	// Holder returns where this runtime runs things. It stays the same across restarts.
	Holder(ctx context.Context) (Holder, error)
	// Reclaim stops everything still running under leaseID and confirms that it is gone
	// (ErrNotStopped if it cannot). Then it returns the credential files staged for it as they
	// are now, changed or not, keyed as in CommandRequest.CredentialFiles; none means they did
	// not survive. It deletes no credential file, so it can be repeated until Discard.
	Reclaim(ctx context.Context, leaseID string) (map[string]string, error)
	// Discard deletes the credential files staged under leaseID, once they have been stored.
	Discard(ctx context.Context, leaseID string) error
}

// ReclaimerOf returns the Reclaimer of rt, or of the runtime it wraps (an Unwrap method), or
// ErrCannotReclaim.
func ReclaimerOf(rt Runtime) (Reclaimer, error) {
	for rt != nil {
		if r, ok := rt.(Reclaimer); ok {
			return r, nil
		}
		w, ok := rt.(interface{ Unwrap() Runtime })
		if !ok {
			break
		}
		rt = w.Unwrap()
	}
	return nil, ErrCannotReclaim
}
