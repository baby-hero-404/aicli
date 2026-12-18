package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/baby-hero-404/aicli/profile"
)

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// envFlags is a repeatable NAME=VALUE flag.
type envFlags map[string]string

func (e *envFlags) String() string { return fmt.Sprint(map[string]string(*e)) }

func (e *envFlags) Set(v string) error {
	name, value, ok := strings.Cut(v, "=")
	if !ok || !envNameRe.MatchString(name) {
		return fmt.Errorf("want NAME=VALUE with a valid variable name, got %q", name)
	}
	if *e == nil {
		*e = envFlags{}
	}
	if _, dup := (*e)[name]; dup {
		return fmt.Errorf("variable %s given twice", name)
	}
	(*e)[name] = value
	return nil
}

// names returns the variable names, sorted; the values are never listed.
func (e envFlags) names() []string {
	out := make([]string, 0, len(e))
	for k := range e {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// envNames is a repeatable flag of variable names.
type envNames []string

func (n *envNames) String() string { return strings.Join(*n, ",") }

func (n *envNames) Set(v string) error {
	if !envNameRe.MatchString(v) {
		return fmt.Errorf("%q is not a valid variable name", v)
	}
	for _, have := range *n {
		if have == v {
			return fmt.Errorf("variable %s given twice", v)
		}
	}
	*n = append(*n, v)
	return nil
}

// credentialEnv reads the --pass-env variables from the environment. A name the profile does not
// list as a credential variable, or one that is unset or empty, is a usage error.
func credentialEnv(names envNames, p profile.Profile, getenv func(string) (string, bool)) (map[string]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(names))
	for _, name := range names {
		if !slices.Contains(p.CredentialEnv, name) {
			return nil, fmt.Errorf("--pass-env %s: not a credential variable of this profile", name)
		}
		v, ok := getenv(name)
		if !ok || v == "" {
			return nil, errors.New("--pass-env " + name + ": the variable is not set")
		}
		out[name] = v
	}
	return out, nil
}

func scrubAll(s *scrubber, in []string) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = s.Scrub(v)
	}
	return out
}
