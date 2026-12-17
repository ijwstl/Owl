//go:build !windows

package workspace

import (
	"errors"
	"os"
	"syscall"
)

func isPathWalkableErr(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
