package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// streamWriter is the client's side of a stream. It fails once it was sent failAt.
type streamWriter struct {
	mu     sync.Mutex
	header http.Header
	body   strings.Builder
	failAt string
}

func (s *streamWriter) Header() http.Header { return s.header }
func (s *streamWriter) WriteHeader(int)     {}
func (s *streamWriter) Flush()              {}

func (s *streamWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failAt != "" && strings.Contains(string(p), s.failAt) {
		return 0, errors.New("write tcp 192.0.2.7:443: broken pipe")
	}
	return s.body.Write(p)
}

func (s *streamWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body.String()
}

// The end of a stream is one record: why, how far it got and how long it was open.
func TestTheEndOfAStreamIsTold(t *testing.T) {
	for name, tt := range map[string]struct {
		failAt string
		end    func(cancel func(), stop func())
		cause  string
		level  string
		last   bool // whether anything was sent
	}{
		"the client goes away": {end: func(cancel, _ func()) { cancel() }, cause: "client_gone", level: "DEBUG", last: true},
		"the server stops":     {end: func(_, stop func()) { stop() }, cause: "ended", level: "DEBUG", last: true},
		"an event cannot be written": {
			failAt: "event: turn.completed", cause: "write_failed", level: "INFO", last: true,
		},
		"nothing can be written": {failAt: ": ok", cause: "write_failed", level: "INFO"},
	} {
		t.Run(name, func(t *testing.T) {
			l := &logBuffer{}
			host, h, _ := newLogged(t, func(c *Config) {
				c.Logger = slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
			})
			var c struct{ ID string }
			created := post(h, "/conversations", `{"task":"repo"}`, nil)
			if err := json.Unmarshal(created.Body.Bytes(), &c); err != nil || c.ID == "" {
				t.Fatal(created.Body)
			}
			if sent := post(h, "/conversations/"+c.ID+"/messages", `{"message":"PROMPT","clientMessageId":"m1"}`, nil); sent.Code != http.StatusAccepted {
				t.Fatal(sent.Body)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequest("GET", "/conversations/"+c.ID+"/stream", nil).WithContext(ctx)
			r.Header.Set("X-User", "alice")
			w := &streamWriter{header: http.Header{}, failAt: tt.failAt}
			done := make(chan struct{})
			go func() { defer close(done); h.ServeHTTP(w, r) }()
			if tt.end != nil {
				for deadline := time.Now().Add(5 * time.Second); !strings.Contains(w.String(), "event: turn.completed"); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("no end of the turn in %s", w)
					}
				}
				tt.end(cancel, func() { _ = host.Client.Close(t.Context()) })
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the stream did not end")
			}

			var closed []map[string]any
			for _, rec := range l.about(t, w.header.Get("X-Request-ID")) {
				if rec["msg"] == "stream: closed" {
					closed = append(closed, rec)
				}
			}
			if len(closed) != 1 {
				t.Fatalf("records %v", closed)
			}
			rec := closed[0]
			seq, _ := rec["last_seq"].(float64)
			_, timed := rec["duration_ms"].(float64)
			if rec["cause"] != tt.cause || rec["level"] != tt.level || rec["conversation_id"] != c.ID || seq > 0 != tt.last || !timed {
				t.Errorf("record %v", rec)
			}
			if s := l.String(); strings.Contains(s, "192.0.2.7") || strings.Contains(s, "PROMPT") {
				t.Errorf("the log says too much: %s", s)
			}
		})
	}
}
