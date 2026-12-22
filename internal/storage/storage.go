// Package storage opens the private directories that aicli's file stores own. Each holds a marker
// file naming what it stores and in which format, so a store never writes to, cleans up or
// reinterprets a directory made by another version or by something else.
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MarkerName is the marker file inside a storage directory.
const MarkerName = ".aicli-format"

const (
	markerTmp      = MarkerName + ".tmp"
	maxMarkerBytes = 4 << 10
)

// ErrUnsupported means a directory exists but does not hold the expected storage format. Nothing
// in it was changed.
var ErrUnsupported = errors.New("storage: unsupported storage location")

// Format identifies what a directory stores.
type Format struct {
	// Kind names the content, for example "accounts".
	Kind string `json:"kind"`
	// Version is the format version; only an exact match is opened.
	Version int `json:"version"`
	// Foreign reports whether a file name cannot belong to this format (for example a record of
	// an older one). A directory holding such a file is refused even with a valid marker.
	Foreign func(name string) bool `json:"-"`
}

// Open makes sure dir is a private directory in format f. A missing or empty directory is created
// and marked. Anything else (another kind or version, a nonempty directory without a marker, a
// file f calls foreign) is refused with ErrUnsupported before anything is written.
func Open(dir string, f Format) error {
	if !filepath.IsAbs(dir) {
		return errors.New("storage: the directory must be an absolute path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("storage: create %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	switch {
	case err != nil:
		return fmt.Errorf("storage: %w", err)
	case !info.IsDir():
		return fmt.Errorf("storage: %s is not a directory (a symbolic link is refused)", dir)
	case info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("storage: %s is accessible to other users (mode %o); chmod 700 it", dir, info.Mode().Perm())
	}
	// The listing is taken before the marker is read. If another process marks the directory and
	// starts writing in between, its marker is found below and its files are not mistaken for
	// unmarked content.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	marked, err := checkMarker(dir, f)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == MarkerName, strings.HasPrefix(name, markerTmp):
			// A temporary marker is another process starting, or one that crashed while starting.
		case !marked:
			return fmt.Errorf("%w: %s is not empty and has no %s file, so it was made by an older version or by something else; use a new directory", ErrUnsupported, dir, MarkerName)
		case f.Foreign != nil && f.Foreign(name):
			return fmt.Errorf("%w: %s also holds files of another format (%s); use a new directory", ErrUnsupported, dir, name)
		}
	}
	if marked {
		return nil
	}
	return mark(dir, f)
}

// checkMarker reports whether dir has a marker, failing when it is not f's.
func checkMarker(dir string, f Format) (bool, error) {
	path := filepath.Join(dir, MarkerName)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxMarkerBytes {
		return false, fmt.Errorf("%w: %s is not a valid marker", ErrUnsupported, path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("storage: %w", err)
	}
	var got Format
	if json.Unmarshal(b, &got) != nil || got.Kind == "" {
		return false, fmt.Errorf("%w: %s is not a valid marker", ErrUnsupported, path)
	}
	if got.Kind != f.Kind || got.Version != f.Version {
		return false, fmt.Errorf("%w: %s holds %s format %d, this version of aicli needs %s format %d", ErrUnsupported, dir, got.Kind, got.Version, f.Kind, f.Version)
	}
	return true, nil
}

// mark writes the marker. It is linked into place, so no reader sees half a marker and only one of
// several processes starting together creates it.
func mark(dir string, f Format) error {
	b, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	tmp, err := os.CreateTemp(dir, markerTmp+"*") // mode 0600
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err = io.WriteString(tmp, string(b)+"\n"); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("storage: write the marker: %w", err)
	}
	if err := os.Link(tmp.Name(), filepath.Join(dir, MarkerName)); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("storage: write the marker: %w", err)
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	ok, err := checkMarker(dir, f)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("storage: the marker of %s disappeared", dir)
	}
	return nil
}
