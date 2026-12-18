//go:build !linux

package main

func makeStdinRaw() func() { return func() {} }

