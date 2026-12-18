//go:build !(linux || darwin)

package main

import (
	"errors"

	"github.com/baby-hero-404/aicli/sandbox"
)

func newHostRuntime() (sandbox.Runtime, error) {
	return nil, errors.New("the host runtime is supported on linux and darwin only")
}
