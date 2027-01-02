package receivefs

import (
	"testing"
)

func TestPublisherFallsBackWhenRenameIsUnsupported(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"stage/file", "folder/regular"} {
		if err = root.WriteFileAtomic(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A handle that is not a directory makes the relative rename fail.
	file, err := root.Open("folder/regular")
	if err != nil {
		t.Fatal(err)
	}
	publisher := root.NewPublisher()
	defer publisher.Close()
	publisher.to = pinnedDir{name: "folder", file: file}
	if err = publisher.Publish("stage/file", "folder/new"); err != nil {
		t.Fatal(err)
	}
	if got, err := root.root.ReadFile("folder/new"); err != nil || string(got) != "stage/file" {
		t.Fatalf("published contents = %q, %v", got, err)
	}
}
