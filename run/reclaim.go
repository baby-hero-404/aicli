package run

import (
	"context"
	"fmt"

	"github.com/baby-hero-404/aicli/sandbox"
)

// Holder returns where the runtime keeps its runs; sandbox.ErrCannotReclaim if it cannot find an
// abandoned one again.
func (r *Runner) Holder(ctx context.Context) (sandbox.Holder, error) {
	rc, err := sandbox.ReclaimerOf(r.Runtime)
	if err != nil {
		return sandbox.Holder{}, err
	}
	return rc.Holder(ctx)
}

// Reclaim stops what still runs under a lease whose worker is gone and returns the login files it
// left, HOME-relative path -> content (see sandbox.Reclaimer).
func (r *Runner) Reclaim(ctx context.Context, leaseID string) (map[string]string, error) {
	rc, err := sandbox.ReclaimerOf(r.Runtime)
	if err != nil {
		return nil, err
	}
	layout, err := r.layout(Request{})
	if err != nil {
		return nil, err
	}
	files, err := rc.Reclaim(ctx, leaseID)
	if err != nil {
		return nil, fmt.Errorf("run: reclaim: %w", err)
	}
	return relativeToHome(layout.Home, files), nil
}

// Discard deletes the login files a lease left, once they have been stored.
func (r *Runner) Discard(ctx context.Context, leaseID string) error {
	rc, err := sandbox.ReclaimerOf(r.Runtime)
	if err != nil {
		return err
	}
	return rc.Discard(ctx, leaseID)
}
