//go:build !windows

package utils

func isInvalidPathError(error) bool {
	return false
}
