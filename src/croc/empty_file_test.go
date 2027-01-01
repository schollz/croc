package croc

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

func receiveEmptyFile(t *testing.T, file FileInfo) os.FileInfo {
	t.Helper()
	c := &Client{FilesToTransfer: []FileInfo{file}}
	defer c.closeReceiveFilesystem()
	if err := c.createEmptyFileAndFinish(file, 0); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(file.Name)
	if err != nil {
		t.Fatal(err)
	}
	return stat
}

func TestCreateEmptyFilePreservesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are not supported on Windows")
	}
	for _, mode := range []os.FileMode{0o600, 0o750, 0o640} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			t.Chdir(t.TempDir())
			fileInfo := FileInfo{Name: "empty", FolderRemote: ".", Size: 0, Mode: mode}
			stat := receiveEmptyFile(t, fileInfo)
			if got := stat.Mode().Perm(); got != mode {
				t.Fatalf("received empty file permissions = %#o, want %#o", got, mode)
			}
		})
	}
}

func TestCreateEmptyFilePreservesModTime(t *testing.T) {
	want := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprintf("exists=%t", exists), func(t *testing.T) {
			t.Chdir(t.TempDir())
			fileInfo := FileInfo{Name: "empty", FolderRemote: ".", Mode: 0o644, ModTime: want}
			if exists {
				if err := os.WriteFile(fileInfo.Name, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			stat := receiveEmptyFile(t, fileInfo)
			if got := stat.ModTime(); stat.Size() != 0 || !got.Equal(want) {
				t.Fatalf("received empty file has %d bytes and modification time %v, want 0 bytes and %v", stat.Size(), got.UTC(), want)
			}
		})
	}
}

func TestCreateEmptyFileLeavesSymlinkTargetTimeAlone(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("target", []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", "probe"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before, err := os.Stat("target")
	if err != nil {
		t.Fatal(err)
	}
	// Stat follows the received link, so this checks the target's timestamp.
	after := receiveEmptyFile(t, FileInfo{Name: "link", FolderRemote: ".", Symlink: "target", ModTime: before.ModTime().Add(-time.Hour)})
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("symlink target changed: before %v, after %v", before, after)
	}
}
