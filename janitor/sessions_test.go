package janitor

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
)

type fakeCleaner struct {
	calls atomic.Int32
	err   error
}

func (f *fakeCleaner) CleanSessions(context.Context) (int, error) { f.calls.Add(1); return 1, f.err }

// A failure of the task does not keep the next ones from running.
func TestSessionsAreCleaned(t *testing.T) {
	cleaner, models := &fakeCleaner{err: errors.New("disk")}, &fakeRefresher{}
	New(Config{Sessions: cleaner, Models: models, Logger: slog.New(slog.DiscardHandler)}).RunOnce(t.Context())
	if cleaner.calls.Load() != 1 || models.calls.Load() != 1 {
		t.Errorf("%d cleanings, %d refreshes", cleaner.calls.Load(), models.calls.Load())
	}
}
