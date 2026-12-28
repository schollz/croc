package croc

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/schollz/croc/v11/src/bundle"
	"github.com/schollz/croc/v11/src/receivefs"
)

func captureStderr(t *testing.T, run func() error) (string, error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = original; file.Close() }()
	runErr := run()
	if _, err = file.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), runErr
}

func TestSymlinkSendFiltering(t *testing.T) {
	directory := t.TempDir()
	var files []FileInfo
	for _, entry := range []struct{ name, target string }{{"absolute", "/etc/hosts"}, {"relative", "missing"}} {
		filename := filepath.Join(directory, entry.name)
		if err := os.Symlink(entry.target, filename); err != nil {
			t.Skipf("symlink privileges unavailable: %v", err)
		}
		info, err := os.Lstat(filename)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, FileInfo{Name: entry.name, FolderSource: directory, FolderRemote: "top/" + entry.name + "/", Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime()})
	}
	files = append(files, progressiveTestFile(t, directory, "regular", []byte("data")))
	var selected []FileInfo
	output, err := captureStderr(t, func() error {
		var skipped int
		var err error
		selected, skipped, err = prepareSendSymlinks(context.Background(), files)
		if skipped != 1 {
			t.Fatalf("skipped = %d", skipped)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || selected[0].Name != "relative" || selected[0].Symlink != "missing" || selected[1].Name != "regular" {
		t.Fatalf("selected: %+v", selected)
	}
	if got, err := countSendFolders(t.Context(), selected, nil); err != nil || got != 2 {
		t.Fatalf("got %d folders, %v; want only top and top/relative", got, err)
	}
	if strings.Count(output, "Warning: skipping symlink") != 1 || !strings.Contains(output, strconv.Quote(filepath.FromSlash("/etc/hosts"))) {
		t.Fatalf("warnings: %q", output)
	}
	client := progressiveTestClient(defaultHashAlgorithm)
	defer client.stop.Cancel()
	if err = client.sendCollectFiles(selected); err != nil {
		t.Fatal(err)
	}
	if len(client.sourceSnapshots) != 2 || !client.FilesToTransfer[1].Prepared {
		t.Fatal("preparation indexes did not match filtered manifest")
	}
	if err = os.Remove(filepath.Join(directory, "relative")); err != nil {
		t.Fatal(err)
	}
	if _, _, err = prepareSendSymlinks(context.Background(), files); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read failure swallowed: %v", err)
	}
}

func TestSymlinkSendAllSkipped(t *testing.T) {
	directory := t.TempDir()
	filename := filepath.Join(directory, "link")
	if err := os.Symlink("/etc/hosts", filename); err != nil {
		t.Skipf("symlink privileges unavailable: %v", err)
	}
	info, err := os.Lstat(filename)
	if err != nil {
		t.Fatal(err)
	}
	client := progressiveTestClient(defaultHashAlgorithm)
	client.Options.Quiet = true
	output, err := captureStderr(t, func() error {
		return client.Send([]FileInfo{{Name: "link", FolderRemote: ".", FolderSource: directory, Mode: info.Mode()}}, nil, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{"Warning: skipping symlink", "Skipped 1 symlink(s)", "No supported files to transfer."} {
		if !strings.Contains(output, message) {
			t.Fatalf("missing %q: %q", message, output)
		}
	}
}

func TestSymlinkReceiveSkipScheduling(t *testing.T) {
	for _, bundled := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			t.Run(strings.Join([]string{map[bool]string{false: "legacy", true: "bundled"}[bundled], map[bool]string{false: "all skipped", true: "mixed"}[mixed]}, "/"), func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.WriteFile("absolute", []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
				offered := []FileInfo{{Name: "absolute", FolderRemote: ".", Symlink: "/etc/hosts"}}
				if mixed {
					offered = append(offered, FileInfo{Name: "empty", FolderRemote: "."}, FileInfo{Name: "last", FolderRemote: ".", Symlink: "C:/Windows/file"})
				}
				files, _, err := validateReceiveMetadata(offered, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(files) != len(offered) || !errors.Is(files[0].skipReason, receivefs.ErrAbsoluteSymlinkTarget) {
					t.Fatal("manifest indexes or skip reason lost")
				}
				client := overwriteTestClient(t, files[0], Options{Quiet: true, NoPrompt: true, HashAlgorithm: defaultHashAlgorithm, Prompt: func(context.Context, Question) (bool, error) {
					t.Fatal("skipped link requested a prompt")
					return false, nil
				}})
				client.FilesToTransfer = files
				client.TotalNumberOfContents = 1
				if bundled {
					client.bundles.peerHandshake = true
					client.bundles.manifest = true
					client.bundles.peerLimits = bundle.NativeLimits()
				}
				output, err := captureStderr(t, func() error {
					client.warnSkippedSymlinks()
					// A repeated/reconnected manifest must not warn again.
					client.FilesToTransfer, _, err = validateReceiveMetadata(offered, nil)
					if err != nil {
						return err
					}
					client.warnSkippedSymlinks()
					if err = client.beginReceiveManifest(); err != nil {
						return err
					}
					return client.updateIfRecipientHasFileInfo()
				})
				if err != nil {
					t.Fatal(err)
				}
				expected := 1
				if mixed {
					expected = 2
				}
				if strings.Count(output, "Warning: skipping symlink") != expected {
					t.Fatalf("duplicate/missing warnings: %q", output)
				}
				if !client.lifecycleSnapshot().Successful {
					t.Fatal("skipped transfer did not finish")
				}
				wantTransferred := 0
				if mixed {
					wantTransferred = 1
				}
				if client.numberOfTransferredFiles != wantTransferred {
					t.Fatalf("transferred = %d", client.numberOfTransferredFiles)
				}
				if data, err := os.ReadFile("absolute"); err != nil || string(data) != "keep" {
					t.Fatalf("skipped destination changed: %q, %v", data, err)
				}
				if mixed {
					if _, err = os.Stat("empty"); err != nil {
						t.Fatal("following file did not arrive", err)
					}
					if _, err = os.Lstat("last"); !os.IsNotExist(err) {
						t.Fatal("absolute link created", err)
					}
				} else if summary := formatNoTransferSummary(files, 0, false); !strings.Contains(summary, "No supported files") {
					t.Fatal(summary)
				}
			})
		}
	}
}

func TestSymlinkReceiveSkippedManifestStillValidated(t *testing.T) {
	for _, files := range [][]FileInfo{
		{{Name: "link", FolderRemote: ".", Symlink: "/etc/hosts"}, {Name: "LINK", FolderRemote: "."}},
		{{Name: "link", FolderRemote: ".", Symlink: "/etc/hosts"}, {Name: "child", FolderRemote: "link"}},
		{{Name: "link", FolderRemote: ".", Mode: os.ModeSymlink}},
	} {
		if _, _, err := validateReceiveMetadata(files, nil); err == nil {
			t.Fatalf("unsafe manifest accepted: %+v", files)
		}
	}
}

func TestSymlinkBundleRetainsRegularFileIndexes(t *testing.T) {
	client := bundleTestClient(t)
	client.Options.IsSender = false
	original := client.FilesToTransfer
	first := original[0]
	first.Name = "first.bin"
	offered := []FileInfo{{Name: "skip", FolderRemote: ".", Symlink: "/absolute"}}
	offered = append(offered, first, FileInfo{Name: "skip2", FolderRemote: ".", Symlink: "/absolute2"})
	offered = append(offered, original...)
	var err error
	client.FilesToTransfer, _, err = validateReceiveMetadata(offered, nil)
	if err != nil {
		t.Fatal(err)
	}
	client.Options.OutDir = t.TempDir()
	var indexes []int
	bundled := false
	for start := 0; start < len(client.FilesToTransfer); {
		unit, err := bundle.Next(len(client.FilesToTransfer), start, bundle.NativeLimits(), func(index int) (bundle.Member, error) {
			decision, err := client.preflightBundleFile(index)
			return bundle.Member{Size: client.FilesToTransfer[index].Size, Requested: decision.requested, Eligible: decision.eligible}, err
		})
		if err != nil || len(unit.Indices) == 0 {
			t.Fatalf("bundle planning: %+v, %v", unit, err)
		}
		bundled = bundled || len(unit.Indices) >= bundle.MinFiles
		indexes = append(indexes, unit.Indices...)
		start = unit.Indices[len(unit.Indices)-1] + 1
	}
	if got := indexes; !bundled || len(got) != 5 || got[0] != 1 || got[1] != 3 || got[2] != 4 || got[3] != 5 || got[4] != 6 {
		t.Fatalf("bundle requested wrong indexes: %v (bundled=%v)", got, bundled)
	}
}

func TestMarkedArchiveSymlinkCreationFailureRetainsArchive(t *testing.T) {
	t.Chdir(t.TempDir())
	archive, err := os.Create("links.zip")
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(archive)
	header := &zip.FileHeader{Name: "link", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	dst, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the UTF-16 byte length below uint16 overflow while exceeding
	// Windows' 16 KiB reparse buffer and Unix symlink target limits.
	if _, err = io.WriteString(dst, strings.Repeat("a", 10000)); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	client := &Client{FilesToTransfer: []FileInfo{{Name: "links.zip", FolderRemote: ".", TempFile: true}}}
	defer client.closeReceiveFilesystem()
	err = client.extractReceivedArchives()
	if err == nil || !strings.Contains(err.Error(), `zip entry "link"`) || !strings.Contains(err.Error(), "archive retained") {
		t.Fatalf("unhelpful failure: %v", err)
	}
	if _, err = os.Stat("links.zip"); err != nil {
		t.Fatal("archive not retained", err)
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging leaked or published output: %v, %v", entries, err)
	}
}

func TestSymlinkQuietClientKeepsWarnings(t *testing.T) {
	output, err := captureStderr(t, func() error {
		before := os.Stderr
		client, err := New(Options{IsSender: true, Quiet: true, SharedSecret: "1234-quiet-link-test"})
		defer func() {
			if os.Stderr != before {
				os.Stderr.Close()
			}
			os.Stderr = before
		}()
		if err != nil {
			return err
		}
		defer client.stop.Cancel()
		client.FilesToTransfer, _, err = validateReceiveMetadata([]FileInfo{{Name: "link", FolderRemote: ".", Symlink: "/etc/hosts"}}, nil)
		if err != nil {
			return err
		}
		client.warnSkippedSymlinks()
		return nil
	})
	if err != nil || !strings.Contains(output, "Warning: skipping symlink") || !strings.Contains(output, "Skipped 1 symlink(s)") {
		t.Fatalf("quiet mode hid warnings: %q, %v", output, err)
	}
}
