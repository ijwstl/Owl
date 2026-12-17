//go:build windows

package workspace

import (
	"errors"
	"os"
	"syscall"
)

const (
	winErrPathNotFound syscall.Errno = 3
	winErrDirectory    syscall.Errno = 267
)

func isPathWalkableErr(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOTDIR) ||
		errors.Is(err, winErrPathNotFound) ||
		errors.Is(err, winErrDirectory)
}
