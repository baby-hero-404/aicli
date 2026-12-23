package httpx_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/baby-hero-404/aicli/transport/internal/httpx"
)

var generated = regexp.MustCompile(`^[0-9a-f]{32}$`)

type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) logger() *slog.Logger { return slog.New(slog.NewJSONHandler(l, nil)) }

func (l *logs) records(t *testing.T) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for line := range strings.Lines(l.buf.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		out = append(out, rec)
	}
	return out
}

func TestObserveRequestID(t *testing.T) {
	for _, tt := range []struct {
		name, supplied, want string // no want: a generated ID
	}{
		{"generated", "", ""},
		{"from the host", "proxy-1.a_B", "proxy-1.a_B"},
		{"with a line break", "a\nb", ""},
		{"with a space", "a b", ""},
		{"too long", strings.Repeat("a", 129), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var l logs
			h := httpx.Observe(http.NewServeMux(), l.logger(), func(*http.Request) string { return tt.supplied })
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			id := w.Header().Get("X-Request-ID")
			if tt.want != "" && id != tt.want || tt.want == "" && !generated.MatchString(id) {
				t.Errorf("ID %q", id)
			}
			if recs := l.records(t); len(recs) != 1 || recs[0]["request_id"] != id || recs[0]["status"] != 404.0 {
				t.Errorf("records %v", recs)
			}
		})
	}
}

func TestObserveRecord(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /things/{id}", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	mux.HandleFunc("GET /silent", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /broken", func(w http.ResponseWriter, _ *http.Request) {
		body := httpx.NewErrorBody(w, "internal", "internal error")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(body)
	})
	mux.HandleFunc("GET /panics", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	for _, tt := range []struct {
		path, route, level, code string
		status                   float64
	}{
		{"/things/7?ticket=SECRET", "GET /things/{id}", "INFO", "", 200},
		{"/silent", "GET /silent", "INFO", "", 200},
		{"/broken", "GET /broken", "WARN", "internal", 500},
		{"/panics", "GET /panics", "WARN", "panic", 500},
	} {
		t.Run(tt.path, func(t *testing.T) {
			var l logs
			srv := httptest.NewServer(httpx.Observe(mux, l.logger(), nil))
			var body string
			resp, err := http.Get(srv.URL + tt.path)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				body = string(b)
			}
			srv.Close() // waits for the handler, so for its record
			recs := l.records(t)
			if len(recs) != 1 {
				t.Fatalf("records %v", recs)
			}
			rec := recs[0]
			code, _ := rec["code"].(string)
			if rec["msg"] != "http: request" || rec["method"] != "GET" || rec["route"] != tt.route || rec["level"] != tt.level || code != tt.code || rec["status"] != tt.status {
				t.Errorf("record %v", rec)
			}
			if _, ok := rec["duration_ms"].(float64); !ok {
				t.Errorf("no duration in %v", rec)
			}
			if strings.Contains(l.buf.String(), "SECRET") {
				t.Error("the query is in the record")
			}
			if tt.path == "/broken" && !strings.Contains(body, `"requestId":"`+rec["request_id"].(string)+`"`) {
				t.Errorf("body %s", body)
			}
		})
	}
}

// Without the server's own ResponseWriter, http.MaxBytesReader cannot tell the server to hang up.
func TestObserveKeepsTheServersWriterWithinReach(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		var v any
		if e := httpx.Decode(w, r, 8, &v); e != nil {
			w.WriteHeader(e.Status)
		}
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(httpx.Observe(mux, slog.New(slog.DiscardHandler), nil))
	defer srv.Close()
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`"`+strings.Repeat("a", 100)+`"`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close {
		t.Errorf("status %d, close %v", resp.StatusCode, resp.Close)
	}
	if resp, err = http.Get(srv.URL); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
