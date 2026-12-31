package utils

import (
	"context"
	"fmt"
	"io"
	"os"
)

type symlinkWarningOutputKey struct{}

// WithSymlinkWarningOutput preserves omission diagnostics when a caller
// suppresses ordinary progress output, without changing archive API signatures.
func WithSymlinkWarningOutput(ctx context.Context, output io.Writer) context.Context {
	return context.WithValue(ctx, symlinkWarningOutputKey{}, output)
}

func symlinkWarningOutput(ctx context.Context) io.Writer {
	if output, ok := ctx.Value(symlinkWarningOutputKey{}).(io.Writer); ok && output != nil {
		return output
	}
	return os.Stderr
}

// WarnSkippedSymlink reports an intentional omission even when progress is quiet.
// Quoting keeps untrusted names from inserting terminal controls or extra lines.
func WarnSkippedSymlink(ctx context.Context, name, target string) {
	fmt.Fprintf(symlinkWarningOutput(ctx), "Warning: skipping symlink %q -> %q: absolute targets are unsupported\n", name, target)
}

// ReportSkippedSymlinks keeps omissions separate from transferred-file totals.
func ReportSkippedSymlinks(ctx context.Context, count int) {
	if count > 0 {
		fmt.Fprintf(symlinkWarningOutput(ctx), "Skipped %d symlink(s) with absolute targets.\n", count)
	}
}

// IsSpecialFile reports whether mode belongs to a named pipe, socket, or device.
// These have no contents to transfer, and opening a pipe can block forever.
func IsSpecialFile(mode os.FileMode) bool {
	return mode&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice) != 0
}

// WarnSkippedSpecialFile reports an intentional omission even when progress is quiet.
func WarnSkippedSpecialFile(ctx context.Context, name string) {
	fmt.Fprintf(symlinkWarningOutput(ctx), "Warning: skipping %q: pipes, sockets, and devices are unsupported\n", name)
}
