//go:build unix

package filestore

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Remove deletes <id>.lock while holding it. A waiter blocked on the old file must not enter the
// critical section beside a newcomer that created and locked a fresh file.
func TestLockSurvivesTheLockFileBeingRemoved(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "accounts"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var inside, violations atomic.Int32
	var wg sync.WaitGroup
	deadline := time.Now().Add(1500 * time.Millisecond)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				err := s.locked(context.Background(), "a", func() error {
					if inside.Add(1) != 1 {
						violations.Add(1)
					}
					time.Sleep(time.Millisecond)
					// Remove unlinks the lock file as the last thing it does, after its work.
					inside.Add(-1)
					_ = os.Remove(s.path("a", lockExt))
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if v := violations.Load(); v != 0 {
		t.Fatalf("%d times two holders were inside the lock at once", v)
	}
}
