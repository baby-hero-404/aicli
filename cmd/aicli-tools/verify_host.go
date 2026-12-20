//go:build linux || darwin

package main

import (
	"os"

	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/host"
)

// newHostRuntime returns the host runtime with tools allowed: verify-notools exists to prove a
// profile tool-free, so the guard that refuses unproven profiles cannot apply to it.
func newHostRuntime() (sandbox.Runtime, error) {
	return host.New(host.Config{AllowTools: true, PATH: os.Getenv("PATH")})
}
