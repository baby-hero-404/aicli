// Package modelstest plays recorded output to a cli.ModelDialogue, for the tests of the adapters.
package modelstest

import (
	"bytes"
	"os"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/model"
)

// Play feeds output to d line by line until it is done and returns what d wrote (Open included) and
// its result.
func Play(d cli.ModelDialogue, output []byte) (sent []string, l model.Listing, err error) {
	if first := d.Open(); first != nil {
		sent = append(sent, string(first))
	}
	for line := range bytes.Lines(output) {
		reply, done, err := d.Line(bytes.TrimSuffix(line, []byte("\n")))
		if err != nil {
			return sent, model.Listing{}, err
		}
		if len(reply) > 0 {
			sent = append(sent, string(reply))
		}
		if done {
			break
		}
	}
	l, err = d.Result()
	return sent, l, err
}

// File reads a recording.
func File(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
