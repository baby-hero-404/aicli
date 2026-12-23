package codexmodels

import (
	"encoding/json"
	"strings"

	"github.com/baby-hero-404/aicli/cli"
)

// session is the JSON-RPC exchange with an app server, one question at a time.
type session struct {
	version string
	nextID  int    // of the answer that is awaited
	home    string // codex's state directory, once it introduced itself
	// mayRefuse: the awaited answer may be an error, which receive then returns as null.
	mayRefuse bool
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func (s *session) open() []byte {
	s.nextID = initializeID
	return request(initializeID, "initialize", map[string]any{
		"clientInfo": map[string]string{"name": clientName, "title": clientName, "version": "0"},
	})
}

// receive takes one line. It returns the awaited answer, or what to write back at once, or neither
// for a notification. first says that the answer was the server's introduction.
func (s *session) receive(line []byte) (result json.RawMessage, first bool, reply []byte, err error) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeMalformed, "a line is not a JSON message")
	}
	if m.Method != "" {
		switch {
		case m.Method == refreshMethod:
			return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeAuth, "the CLI asked for new tokens")
		case len(m.ID) > 0:
			// A probe answers no questions. Refusing lets the server carry on or fail.
			return nil, false, encode(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "not supported"}}), nil
		}
		return nil, false, nil, nil
	}
	var id int
	if json.Unmarshal(m.ID, &id) != nil || id != s.nextID {
		return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeMalformed, "an answer to no question")
	}
	if s.mayRefuse && len(m.Error) > 0 {
		s.nextID++
		return json.RawMessage("null"), false, nil, nil
	}
	if len(m.Error) > 0 || len(m.Result) == 0 {
		if strings.Contains(string(m.Error), "authentication required") {
			return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeAuth, "the CLI says that nobody is signed in")
		}
		return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeFailed, "the CLI refused the request")
	}
	s.nextID++
	if id != initializeID {
		return m.Result, false, nil, nil
	}
	var r struct {
		UserAgent string `json:"userAgent"`
		CodexHome string `json:"codexHome"`
	}
	if json.Unmarshal(m.Result, &r) != nil {
		return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeMalformed, "bad initialize answer")
	}
	// "aicli/0.177.3 (Debian ...) ...": the client's name with the server's version.
	if v, ok := strings.CutPrefix(r.UserAgent, clientName+"/"); ok {
		if v, _, _ = strings.Cut(v, " "); v != s.version {
			return nil, false, nil, cli.ModelProbeFailure(cli.ModelProbeVersion, "another version answered")
		}
	}
	s.home = r.CodexHome
	return m.Result, true, nil, nil
}

// ask returns the next question.
func (s *session) ask(method string, params map[string]any) []byte {
	return request(s.nextID, method, params)
}

// initialized ends the introduction; it goes before the first question.
func initialized() []byte {
	return encode(map[string]any{"method": "initialized", "params": map[string]any{}})
}
