//go:build !akesi_no_tailcat && !croc_no_tailcat && windows

package sshshare

import (
	"context"
	"os"

	internalssh "github.com/homura-ai/akesi/internal/sshclient"
)

func watchWindowChanges(context.Context, *os.File) (<-chan internalssh.WindowSize, func()) {
	return nil, func() {}
}
