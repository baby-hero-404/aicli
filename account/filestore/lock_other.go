//go:build !unix

package filestore

import (
	"context"
	"errors"
)

func lockFile(context.Context, string) (func(), error) {
	return nil, errors.New("the file store needs flock and supports unix systems only")
}
