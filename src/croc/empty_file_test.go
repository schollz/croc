package croc

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestCreateEmptyFilePreservesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are not supported on Windows")
	}
	for _, mode := range []os.FileMode{0o600, 0o750, 0o640} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			c := bundleTestClient(t)
			t.Chdir(t.TempDir())
			c.Options.IsSender = false
			fileInfo := FileInfo{Name: "empty", FolderRemote: ".", Size: 0, Mode: mode}
			c.FilesToTransfer = []FileInfo{fileInfo}
			if err := c.createEmptyFileAndFinish(fileInfo, 0); err != nil {
				t.Fatal(err)
			}
			stat, err := os.Stat(fileInfo.Name)
			if err != nil {
				t.Fatal(err)
			}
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
			c := bundleTestClient(t)
			t.Chdir(t.TempDir())
			c.Options.IsSender = false
			fileInfo := FileInfo{Name: "empty", FolderRemote: ".", Mode: 0o644, ModTime: want}
			c.FilesToTransfer = []FileInfo{fileInfo}
			if exists {
				if err := os.WriteFile(fileInfo.Name, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.createEmptyFileAndFinish(fileInfo, 0); err != nil {
				t.Fatal(err)
			}
			stat, err := os.Stat(fileInfo.Name)
			if err != nil {
				t.Fatal(err)
			}
			if got := stat.ModTime(); stat.Size() != 0 || !got.Equal(want) {
				t.Fatalf("received empty file has %d bytes and modification time %v, want 0 bytes and %v", stat.Size(), got.UTC(), want)
			}
		})
	}
}
