//go:build linux

package host

import (
	"runtime"
	"syscall"
)

// procAttr puts the child in its own process group and, on Linux, has the kernel kill it if this
// process dies, so a crashed or killed service does not leave CLIs running unattended.
func procAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// pinThread keeps the calling goroutine on one OS thread until the returned function runs:
// Pdeathsig fires when the thread that started the child exits, not when the process does.
func pinThread() func() {
	runtime.LockOSThread()
	return runtime.UnlockOSThread
}
