// Package contracttest compares what the server writes with the example files in
// transport/testdata/contract. The TypeScript client reads the same files in its own tests, so a field
// that one side renames or adds fails a test until the other side knows it.
package contracttest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Update is the environment variable that makes the tests write the files instead of comparing them.
const Update = "AICLI_UPDATE_CONTRACT"

// dir is where the files are, seen from the packages under transport.
const dir = "../testdata/contract"

// JSON compares each value, as the server encodes it, with the example file of its name. Every field of
// every type in them must be set at least once: otherwise a new field would not be in an example.
func JSON(t *testing.T, examples map[string]any) {
	t.Helper()
	if unset := Unset(examples); len(unset) > 0 {
		t.Errorf("no example has %s", strings.Join(unset, ", "))
	}
	for name, v := range examples {
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		Bytes(t, name, append(raw, '\n'))
	}
}

// Bytes compares got with the example file name.
func Bytes(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join(dir, name)
	if os.Getenv(Update) != "" {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from what the server writes. If that is meant, run the test with %s=1 and then `make web-verify`.\ngot:\n%s", name, Update, got)
	}
}

// Unset names the encoded fields that have no value anywhere in v, as "type.field".
func Unset(v any) []string {
	seen := map[string]bool{}
	visit(reflect.ValueOf(v), seen)
	var out []string
	for field, set := range seen {
		if !set {
			out = append(out, field)
		}
	}
	slices.Sort(out)
	return out
}

func visit(v reflect.Value, seen map[string]bool) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			visit(v.Elem(), seen)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			visit(v.Index(i), seen)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			visit(v.MapIndex(k), seen)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			return
		}
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if f.Tag.Get("json") == "-" || !f.IsExported() && !f.Anonymous {
				continue
			}
			name := v.Type().Name() + "." + f.Name
			seen[name] = seen[name] || !v.Field(i).IsZero()
			visit(v.Field(i), seen)
		}
	}
}
