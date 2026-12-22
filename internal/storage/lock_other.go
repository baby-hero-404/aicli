//go:build !unix

package storage

import (
	"context"
	"errors"
)

// Lock is not available here.
func Lock(context.Context, string) (func(), error) {
	return nil, errors.New("the file store needs flock and supports unix systems only")
}
