//go:build windows

package utils

import (
	"errors"

	"golang.org/x/sys/windows"
)

func isInvalidPathError(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_NAME)
}
