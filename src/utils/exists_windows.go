//go:build windows

package utils

import (
	"errors"
	"syscall"
)

const windowsErrorInvalidName syscall.Errno = 123

func isInvalidPathError(err error) bool {
	return errors.Is(err, windowsErrorInvalidName)
}
