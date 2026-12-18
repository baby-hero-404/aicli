//go:build darwin

package host

import "syscall"

// procAttr puts the child in its own process group. macOS has no parent-death signal.
func procAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func pinThread() func() { return func() {} }
