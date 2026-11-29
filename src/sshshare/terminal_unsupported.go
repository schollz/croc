//go:build !akesi_no_tailcat && !croc_no_tailcat && windows

package sshshare

import (
	"context"
	"errors"
)

var errHostingUnsupported = errors.New("hosting akesi ssh is not supported on this platform")

func startTerminal(context.Context, []string, string, WindowSize) (*terminalHub, error) {
	return nil, errHostingUnsupported
}

func normalizePTYReadError(err error) error { return err }
