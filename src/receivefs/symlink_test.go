package receivefs

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestNormalizeSymlinkTarget(t *testing.T) {
	tests := []struct {
		dir, target, want string
		failure           error
	}{
		{"d/sub", "../real.txt", "../real.txt", nil},
		{"d/sub", "./../real.txt", "../real.txt", nil},
		{"d/sub", ".././../real.txt", "../../real.txt", nil},
		{"d/sub", "../..", "../..", nil},
		{"d/sub", "..", "..", nil},
		{"d/sub", "../.", "..", nil},
		{".", ".", ".", nil},
		{".", "./", ".", nil},
		{"d/sub", `..\real.txt`, "../real.txt", nil},
		{"d/sub", "missing/target", "missing/target", nil},
		{"d/sub", "../../../x", "", ErrUnsafePath},
		{".", "..", "", ErrUnsafePath},
		{"d/sub", "a/../x", "", ErrUnsafePath},
		{"d/sub", "./a/../../x", "", ErrUnsafePath},
		{"d/sub", "..//etc/hosts", "", ErrUnsafePath},
		{"d/sub", "../.ssh/key", "", ErrSensitivePath},
		{"d/sub", "../.gnupg/key", "", ErrSensitivePath},
		{"d/sub", "/etc/hosts", "", ErrAbsoluteSymlinkTarget},
		{"d/sub", `\etc\hosts`, "", ErrAbsoluteSymlinkTarget},
		{"d/sub", `C:\Windows\file`, "", ErrAbsoluteSymlinkTarget},
		{"d/sub", "C:/Windows/file", "", ErrAbsoluteSymlinkTarget},
		{"d/sub", `\\server\share\file`, "", ErrAbsoluteSymlinkTarget},
		{"d/sub", "C:relative", "", ErrUnsafePath},
		{"d/sub", "", "", ErrUnsafePath},
		{"d/sub", "a\x00b", "", ErrUnsafePath},
		{"d/sub", "/a\nb", "", ErrUnsafePath},
		{"d/sub", string([]byte{0xff}), "", ErrUnsafePath},
		{"d/sub", strings.Repeat("a", MaxSymlinkTargetBytes+1), "", ErrUnsafePath},
	}
	for _, tt := range tests {
		t.Run(tt.dir+"/"+tt.target[:min(len(tt.target), 80)], func(t *testing.T) {
			got, err := NormalizeSymlinkTarget(tt.dir, tt.target)
			if got != tt.want || (tt.failure == nil && err != nil) || (tt.failure != nil && !errors.Is(err, tt.failure)) {
				t.Fatalf("NormalizeSymlinkTarget = %q, %v; want %q, %v", got, err, tt.want, tt.failure)
			}
			if tt.target == "C:relative" && errors.Is(err, ErrAbsoluteSymlinkTarget) {
				t.Fatal("drive-relative targets must fail, not be skipped")
			}
		})
	}
}

func TestRootSymlinkCreationFailure(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// A missing parent forces a native creation failure on every platform,
	// without depending on target length limits or symlink privileges.
	err = root.Symlink("target", "missing/link")
	var linkErr *os.LinkError
	if !errors.As(err, &linkErr) || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), `create symlink "missing/link"`) {
		t.Fatalf("creation failure lost its entry or underlying error: %v", err)
	}
	if err = root.Symlink("/etc/hosts", "absolute"); !errors.Is(err, ErrAbsoluteSymlinkTarget) {
		t.Fatalf("Root accepted an absolute target: %v", err)
	}
}
