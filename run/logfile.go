package run

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/baby-hero-404/aicli/run/stream"
)

// logFile writes Request.LogFilePath. Like the events, text is held until its line is complete and
// redacted as a whole, so the file never holds a secret, whatever happens to the process.
type logFile struct {
	mu   sync.Mutex
	f    *os.File
	sink eventSink
	next io.Writer // the caller's own writer, which gets the output as it is; may be nil
	// nextFailed is set once next failed; it gets nothing more.
	nextFailed bool
	err        error // the first failed write to f
}

func openLogFile(path string, redactor *valueRedactor, next io.Writer) (*logFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("run: create the log directory: %w", err)
	}
	// Appended to: a retried run must not erase the previous attempt.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("run: open the log file: %w", err)
	}
	l := &logFile{f: f, next: next}
	l.sink = eventSink{redactor: redactor, onEvent: func(ev stream.Event) {
		if _, err := f.WriteString(ev.Text); err != nil && l.err == nil {
			l.err = err
		}
	}}
	return l, nil
}

// Write implements io.Writer. A full disk costs the log, never the run or the caller's writer.
func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.next != nil && !l.nextFailed {
		_, err := l.next.Write(p)
		l.nextFailed = err != nil
	}
	l.sink.text.Write(p)
	l.sink.sendCompleteLines()
	return len(p), nil
}

// Close writes the unfinished last line and closes the file. An error means that the file is incomplete.
func (l *logFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sink.flushText()
	return errors.Join(l.f.Close(), l.err)
}
