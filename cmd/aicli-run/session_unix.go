//go:build unix

package main

import (
	"errors"
	"os"
	"syscall"
)

// ownedByUser fails when the directory belongs to another user.
func ownedByUser(st os.FileInfo) error {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return errors.New("is not owned by the invoking user")
	}
	return nil
}
