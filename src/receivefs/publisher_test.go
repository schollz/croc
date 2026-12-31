package receivefs

import (
	"errors"
	"os"
	"path"
	"testing"
)

func TestPublisherMovesWithoutReplacing(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.MkdirAll("a/b", 0o700); err != nil {
		t.Fatal(err)
	}
	stage := func(name string) {
		t.Helper()
		if err := root.WriteFileAtomic(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	publisher := root.NewPublisher()
	defer publisher.Close()
	for i, destination := range []string{"top", "a/one", "a/b/two", "a/filé", "a/b/three"} {
		staged := path.Join("stage", string(rune('0'+i)))
		stage(staged)
		if i == 2 {
			// Received files may be read-only before publication.
			if err = root.root.Chmod(staged, 0o400); err != nil {
				t.Fatal(err)
			}
		}
		if err = publisher.Publish(staged, destination); err != nil {
			t.Fatal(destination, err)
		}
		if got, err := root.root.ReadFile(destination); err != nil || string(got) != staged {
			t.Fatalf("%s = %q, %v", destination, got, err)
		}
		if _, err = root.Lstat(staged); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("staging name retained: %v", err)
		}
	}

	stage("stage/conflict")
	if err = publisher.Publish("stage/conflict", "a/one"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("late conflict = %v", err)
	}
	if err = publisher.Publish("stage/conflict", "a/b"); err == nil {
		t.Fatal("replaced a directory")
	}
	if got, err := root.root.ReadFile("a/one"); err != nil || string(got) != "stage/1" {
		t.Fatalf("late destination = %q, %v", got, err)
	}
	if err = publisher.Publish("stage/missing", "a/new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing staged file = %v", err)
	}
	if err = publisher.Publish("stage/conflict", "../escape"); err == nil {
		t.Fatal("published outside the root")
	}
	if err = publisher.Close(); err != nil {
		t.Fatal(err)
	}
	if err = root.RemoveAll("stage"); err != nil {
		t.Fatal("staging still held open", err)
	}
}

func TestPublisherRefusesSymlinks(t *testing.T) {
	directory, outside := t.TempDir(), t.TempDir()
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for name, target := range map[string]string{"parent": outside, "entry": outside, "staged-link": "real"} {
		if err = os.Symlink(target, path.Join(directory, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	if err = root.WriteFileAtomic("real", []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	publisher := root.NewPublisher()
	defer publisher.Close()
	for _, move := range [][2]string{{"real", "parent/file"}, {"real", "entry"}, {"staged-link", "published"}} {
		if err = publisher.Publish(move[0], move[1]); err == nil {
			t.Fatalf("published %s to %s", move[0], move[1])
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("published through symlink: %v", entries)
	}
	if got, err := root.root.ReadFile("real"); err != nil || string(got) != "data" {
		t.Fatalf("staged file changed: %q, %v", got, err)
	}
}
