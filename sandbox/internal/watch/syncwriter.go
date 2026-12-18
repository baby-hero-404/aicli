package watch

import (
	"io"
	"sync"
)

// SyncWriter serializes writes to w, so two goroutines (the stdout and stderr copiers) can share
// it. A failing w is remembered and later writes are dropped: the process producing the output
// must not be disturbed by its log.
type SyncWriter struct {
	mu     sync.Mutex
	w      io.Writer
	failed bool
}

// NewSyncWriter returns a SyncWriter over w.
func NewSyncWriter(w io.Writer) *SyncWriter { return &SyncWriter{w: w} }

// Write implements io.Writer; it always reports success.
func (s *SyncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.failed {
		if _, err := s.w.Write(p); err != nil {
			s.failed = true
		}
	}
	return len(p), nil
}
