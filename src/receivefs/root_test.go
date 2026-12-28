package receivefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestPublishNewRefusesLateConflict(t *testing.T) {
	directory := t.TempDir()
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	staged, name, err := root.CreateTemp(".", ".stage-", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = staged.Write([]byte("verified")); err != nil {
		t.Fatal(err)
	}
	if err = staged.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(directory, "target"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = root.PublishNew(name, "target"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("late conflict = %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(directory, "target"))
	if string(got) != "existing" {
		t.Fatal("replaced late destination")
	}
	if err = root.PublishNew(name, "fresh"); err != nil {
		t.Fatal(err)
	}
	if _, err = root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging name retained", err)
	}
	got, _ = os.ReadFile(filepath.Join(directory, "fresh"))
	if string(got) != "verified" {
		t.Fatal("published contents differ")
	}
}

func TestRootAtomicWriteAndRename(t *testing.T) {
	directory := t.TempDir()
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.WriteFileAtomic("nested/value.txt", []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(directory, "nested", "value.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("contents = %q", got)
	}
}

func TestRootOpenDestinationReadOnlyFile(t *testing.T) {
	directory := t.TempDir()
	name := writeReadOnlyFile(t, directory)
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.OpenDestination("target", os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if info, statErr := os.Stat(name); statErr != nil || info.Mode().Perm() != 0o444 {
		t.Fatalf("mode changed: %+v, %v", info, statErr)
	}
	if _, err = file.WriteAt([]byte("new"), 0); err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(name); readErr != nil || string(got) != "new" {
		t.Fatalf("contents = %q, %v", got, readErr)
	}
	if _, err = root.OpenDestination("missing", os.O_RDWR, 0o600); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file = %v", err)
	}
}

func TestRootOpenDestinationTruncatesReadOnlyFile(t *testing.T) {
	dir := t.TempDir()
	name := writeReadOnlyFile(t, dir)
	root, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.OpenDestination("target", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if info, err := os.Stat(name); err != nil || info.Size() != 0 || info.Mode().Perm() != 0o444 {
		t.Fatalf("expected an empty read-only file: %v, %v", info, err)
	}
}

func TestRootOpenDestinationRefusesUnreadableFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforced Unix permissions")
	}
	dir := t.TempDir()
	name := writeReadOnlyFile(t, dir)
	if err := os.Chmod(name, 0); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.OpenDestination("target", os.O_RDWR, 0o600)
	if file != nil {
		file.Close()
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("opening a file without read access: got %v, want permission denied", err)
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0 {
		t.Fatalf("changed permissions: %v, %v", info, err)
	}
}

func TestRootOpenDestinationRefusesSymlink(t *testing.T) {
	directory := t.TempDir()
	name := writeReadOnlyFile(t, directory)
	if err := os.Symlink("target", filepath.Join(directory, "link")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if file, openErr := root.OpenDestination("link", os.O_RDWR, 0o600); openErr == nil {
		file.Close()
		t.Fatal("opened a symlink destination")
	}
	if info, statErr := os.Stat(name); statErr != nil || info.Mode().Perm() != 0o444 {
		t.Fatalf("mode of the link target changed: %+v, %v", info, statErr)
	}
}

func writeReadOnlyFile(t *testing.T, directory string) string {
	t.Helper()
	name := filepath.Join(directory, "target")
	if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0o444); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestRootWriteResistsParentReplacement(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("os.Root cannot guarantee race containment on js")
	}
	receiveDirectory := t.TempDir()
	outside := t.TempDir()
	parent := filepath.Join(receiveDirectory, "parent")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(receiveDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Simulate replacement after metadata validation but before the write.
	if err = os.Rename(parent, filepath.Join(receiveDirectory, "checked-parent")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, parent); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if file, openErr := root.OpenFile("parent/escaped.txt", os.O_CREATE|os.O_WRONLY, 0o600); openErr == nil {
		file.Close()
		t.Fatal("write through replaced parent unexpectedly succeeded")
	}
	if _, err = os.Stat(filepath.Join(outside, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside file was created: %v", err)
	}
}

func TestRootSymlinkParentTarget(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("symlink creation requires privileges or differs")
	}
	directory := t.TempDir()
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.MkdirAll("d/sub", 0o700); err != nil {
		t.Fatal(err)
	}
	if err = root.Symlink("../real.txt", "d/sub/link"); err != nil {
		t.Fatal(err)
	}
	target, err := root.Readlink("d/sub/link")
	if err != nil || target != "../real.txt" {
		t.Fatalf("Readlink = %q, %v", target, err)
	}
	if err = root.Symlink("../../../x", "d/sub/escape"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("escaping target error = %v", err)
	}
}

func TestRootRenameReplacesFinalSymlinkNotTarget(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("symlink behavior differs on js")
	}
	directory := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	temp, tempName, err := root.CreateTemp(".", ".part-", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = temp.WriteString("replacement"); err != nil {
		t.Fatal(err)
	}
	if err = temp.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(directory, "final.txt")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err = root.Rename(tempName, "final.txt"); err != nil {
		t.Fatal(err)
	}
	outsideBytes, err := os.ReadFile(outside)
	if err != nil || string(outsideBytes) != "keep" {
		t.Fatalf("outside target changed: %q, %v", outsideBytes, err)
	}
}

func TestRootConcurrentFilesystemMutationCannotEscape(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("os.Root cannot guarantee race containment on js")
	}
	receiveDirectory := t.TempDir()
	outside := t.TempDir()
	parent := filepath.Join(receiveDirectory, "parent")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(receiveDirectory, "symlink-probe")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(receiveDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	stop := make(chan struct{})
	var mutator sync.WaitGroup
	mutator.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.RemoveAll(parent)
			_ = os.Symlink(outside, parent)
			_ = os.Remove(parent)
			_ = os.Mkdir(parent, 0o700)
		}
	})
	for range 500 {
		_ = root.MkdirAll("parent/nested", 0o700)
		file, openErr := root.OpenFile("parent/payload.txt", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if openErr == nil {
			_, _ = file.WriteString("contained")
			_ = file.Close()
		}
	}
	close(stop)
	mutator.Wait()

	for _, escaped := range []string{
		filepath.Join(outside, "payload.txt"),
		filepath.Join(outside, "nested"),
	} {
		if _, err = os.Stat(escaped); !os.IsNotExist(err) {
			t.Fatalf("filesystem race created %s outside root: %v", escaped, err)
		}
	}
}
