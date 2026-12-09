//go:build !unix

package main

import "os"

// ownedByUser cannot check ownership on this platform.
func ownedByUser(os.FileInfo) error { return nil }
