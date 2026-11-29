package utils

import (
	"os"
	"strings"
)

const (
	envPrefix       = "AKESI_"
	legacyEnvPrefix = "CROC_"
)

// LookupEnv reads an AKESI_ environment variable. When it is unset, the
// CROC_ variable with the same suffix is used, so settings written for croc
// keep working.
func LookupEnv(name string) (string, bool) {
	if value, ok := os.LookupEnv(name); ok {
		return value, true
	}
	if suffix, ok := strings.CutPrefix(name, envPrefix); ok {
		return os.LookupEnv(legacyEnvPrefix + suffix)
	}
	return "", false
}

// Getenv is LookupEnv without the presence flag.
func Getenv(name string) string {
	value, _ := LookupEnv(name)
	return value
}
