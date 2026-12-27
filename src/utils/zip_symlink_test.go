package utils

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/schollz/croc/v11/src/receivefs"
)

type symlinkZipFixture struct {
	name, content string
	mode          os.FileMode
}

func symlinkZipBytes(t *testing.T, entries ...symlinkZipFixture) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Store}
		header.SetMode(entry.mode | 0o600)
		dst, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(dst, entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func extractSymlinkZip(t *testing.T, data []byte, destination string, ctx context.Context, limit int64) error {
	t.Helper()
	return unzipDirectoryFromReaderWithLimit(ctx, destination, nil, bytes.NewReader(data), int64(len(data)), limit)
}

func captureSymlinkWarnings(t *testing.T, run func() error) (string, error) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = output
	defer func() { os.Stderr = original; output.Close() }()
	runErr := run()
	if _, err = output.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), runErr
}

func TestZipDirectorySymlinkRoundTrip(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source")
	if err := os.MkdirAll(filepath.Join(source, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "real.txt"), []byte("real"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"link": "real.txt", "dangling": "missing", "dir": "sub",
		"sub/parent": "..", "sub/dot": ".", "sub/relative": "./../real.txt",
		"absolute": "/etc/hosts", "excluded": "real.txt",
	}
	for name, target := range links {
		filename := filepath.Join(source, filepath.FromSlash(name))
		if err := os.Symlink(target, filename); err != nil {
			t.Skipf("symlink privileges unavailable: %v", err)
		}
		// Windows converts target separators when creating a symlink. The ZIP
		// must preserve the target actually stored by the native filesystem.
		stored, err := os.Readlink(filename)
		if err != nil {
			t.Fatal(err)
		}
		links[name] = stored
	}
	archivePath := filepath.Join(t.TempDir(), "transfer.zip")
	warnings, err := captureSymlinkWarnings(t, func() error {
		return ZipDirectoryWithExactExclusions(archivePath, source, nil, nil, []string{"excluded"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(warnings, "Warning: skipping symlink") != 1 || !strings.Contains(warnings, strconv.Quote(links["absolute"])) {
		t.Fatalf("warnings: %s", warnings)
	}
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		name := strings.TrimPrefix(file.Name, "transfer/")
		if name == "absolute" || name == "excluded" {
			t.Fatalf("omitted link in archive: %q", name)
		}
		if target, exists := links[name]; exists {
			if file.Mode().Type() != os.ModeSymlink || file.Method != zip.Store {
				t.Fatalf("link header: %+v", file.FileHeader)
			}
			got, err := readZipSymlink(context.Background(), file)
			if err != nil || got != target {
				t.Fatalf("stored link %q = %q, %v", name, got, err)
			}
		}
	}
	destination := t.TempDir()
	if err = UnzipDirectoryWithLimit(destination, archivePath, 1<<20); err != nil {
		t.Fatal(err)
	}
	for name, target := range links {
		received := filepath.Join(destination, "transfer", filepath.FromSlash(name))
		if name == "absolute" || name == "excluded" {
			if _, err = os.Lstat(received); !os.IsNotExist(err) {
				t.Fatalf("omitted link exists: %q, %v", name, err)
			}
			continue
		}
		info, err := os.Lstat(received)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("link %q: %v, %v", name, info, err)
		}
		got, err := os.Readlink(received)
		clean, _ := receivefs.NormalizeSymlinkTarget("transfer/"+filepath.ToSlash(filepath.Dir(name)), target)
		if err != nil || filepath.ToSlash(got) != clean {
			t.Fatalf("link %q = %q, %v; want %q", name, got, err, clean)
		}
		if name == "dir" {
			resolved, statErr := os.Stat(received)
			if statErr != nil || !resolved.IsDir() {
				t.Fatalf("directory link cannot be traversed: %v, %v", resolved, statErr)
			}
		}
	}
}

func TestUnzipDirectoryAbsoluteSymlinkSkipped(t *testing.T) {
	for _, onlyLinks := range []bool{false, true} {
		t.Run(map[bool]string{false: "mixed", true: "all skipped"}[onlyLinks], func(t *testing.T) {
			entries := []symlinkZipFixture{{"existing", "/etc/hosts", os.ModeSymlink}}
			if !onlyLinks {
				entries = append(entries, symlinkZipFixture{"safe", "safe", 0})
			}
			data := symlinkZipBytes(t, entries...)
			destination := t.TempDir()
			if err := os.WriteFile(filepath.Join(destination, "existing"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx := WithOverwritePrompt(context.Background(), func(context.Context, string) (bool, error) {
				t.Fatal("skipped link prompted for overwrite")
				return false, nil
			})
			output, err := captureSymlinkWarnings(t, func() error { return extractSymlinkZip(t, data, destination, ctx, 1000) })
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(output, "Warning: skipping symlink") != 1 || !strings.Contains(output, "Skipped 1 symlink(s)") {
				t.Fatalf("warnings: %q", output)
			}
			got, err := os.ReadFile(filepath.Join(destination, "existing"))
			if err != nil || string(got) != "keep" {
				t.Fatalf("existing destination changed: %q, %v", got, err)
			}
			if !onlyLinks {
				if got, err = os.ReadFile(filepath.Join(destination, "safe")); err != nil || string(got) != "safe" {
					t.Fatalf("ordinary file: %q, %v", got, err)
				}
			}
		})
	}
}

func TestUnzipDirectorySymlinkOverwrite(t *testing.T) {
	// Probe privileges separately so a denied overwrite remains testable on Windows.
	probe := filepath.Join(t.TempDir(), "probe")
	canCreate := os.Symlink("missing", probe) == nil
	for _, accept := range []bool{false, true} {
		t.Run(map[bool]string{false: "decline", true: "accept"}[accept], func(t *testing.T) {
			if accept && !canCreate {
				t.Skip("symlink privileges unavailable")
			}
			destination := t.TempDir()
			if err := os.WriteFile(filepath.Join(destination, "link"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			prompts := 0
			ctx := WithOverwritePrompt(context.Background(), func(context.Context, string) (bool, error) { prompts++; return accept, nil })
			data := symlinkZipBytes(t, symlinkZipFixture{"link", "missing", os.ModeSymlink})
			if err := extractSymlinkZip(t, data, destination, ctx, 1000); err != nil {
				t.Fatal(err)
			}
			if prompts != 1 {
				t.Fatalf("prompts = %d", prompts)
			}
			if accept {
				if target, err := os.Readlink(filepath.Join(destination, "link")); err != nil || target != "missing" {
					t.Fatalf("received link = %q, %v", target, err)
				}
			} else {
				if got, err := os.ReadFile(filepath.Join(destination, "link")); err != nil || string(got) != "keep" {
					t.Fatalf("declined overwrite changed file: %q, %v", got, err)
				}
			}
		})
	}
}

func TestUnzipDirectorySymlinkReplacesExistingSymlink(t *testing.T) {
	for _, tt := range []struct {
		name, existing string
		accept         bool
		want           string
	}{
		{"accept", "file", true, "new"},
		{"accept dangling", "missing", true, "new"},
		{"decline", "file", false, "file"},
		{"decline dangling", "missing", false, "missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			destination := t.TempDir()
			if err := os.WriteFile(filepath.Join(destination, "file"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(destination, "link")
			if err := os.Symlink(tt.existing, link); err != nil {
				t.Skipf("symlink privileges unavailable: %v", err)
			}
			prompts := 0
			ctx := WithOverwritePrompt(context.Background(), func(context.Context, string) (bool, error) { prompts++; return tt.accept, nil })
			data := symlinkZipBytes(t, symlinkZipFixture{"link", "new", os.ModeSymlink})
			if err := extractSymlinkZip(t, data, destination, ctx, 1000); err != nil {
				t.Fatal(err)
			}
			if prompts != 1 {
				t.Fatalf("prompts = %d", prompts)
			}
			if target, err := os.Readlink(link); err != nil || target != tt.want {
				t.Fatalf("link = %q, %v; want %q", target, err, tt.want)
			}
			if got, err := os.ReadFile(filepath.Join(destination, "file")); err != nil || string(got) != "keep" {
				t.Fatalf("extraction wrote through the old link: %q, %v", got, err)
			}
		})
	}
}

func TestUnzipDirectorySymlinkPreflight(t *testing.T) {
	tests := []struct {
		name    string
		entries []symlinkZipFixture
		limit   int64
		want    error
	}{
		{"escape", []symlinkZipFixture{{"link", "../outside", os.ModeSymlink}}, 1000, receivefs.ErrUnsafePath},
		{"internal traversal", []symlinkZipFixture{{"link", "a/../outside", os.ModeSymlink}}, 1000, receivefs.ErrUnsafePath},
		{"sensitive", []symlinkZipFixture{{"link", ".ssh/key", os.ModeSymlink}}, 1000, receivefs.ErrSensitivePath},
		{"empty", []symlinkZipFixture{{"link", "", os.ModeSymlink}}, 1000, receivefs.ErrUnsafePath},
		{"invalid encoding", []symlinkZipFixture{{"link", string([]byte{0xff}), os.ModeSymlink}}, 1000, receivefs.ErrUnsafePath},
		{"oversized", []symlinkZipFixture{{"link", strings.Repeat("a", receivefs.MaxSymlinkTargetBytes+1), os.ModeSymlink}}, 1 << 20, receivefs.ErrUnsafePath},
		{"ancestor first", []symlinkZipFixture{{"link", "safe", os.ModeSymlink}, {"link/child", "x", 0}}, 1000, receivefs.ErrPathCollision},
		{"ancestor last", []symlinkZipFixture{{"link/child", "x", 0}, {"link", "safe", os.ModeSymlink}}, 1000, receivefs.ErrPathCollision},
		{"skipped ancestor", []symlinkZipFixture{{"link", "/absolute", os.ModeSymlink}, {"link/child", "x", 0}}, 1000, receivefs.ErrPathCollision},
		{"skipped collision", []symlinkZipFixture{{"link", "/absolute", os.ModeSymlink}, {"LINK", "x", 0}}, 1000, receivefs.ErrPathCollision},
		{"skipped budget", []symlinkZipFixture{{"link", "/absolute", os.ModeSymlink}}, 5, ErrUnzipSizeLimit},
		{"combined budget", []symlinkZipFixture{{"link", "missing", os.ModeSymlink}, {"file", "abcd", 0}}, 10, ErrUnzipSizeLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := append([]symlinkZipFixture{{"safe", "safe", 0}}, tt.entries...)
			destination := t.TempDir()
			// The ordinary file is first; a bad later link must prevent its publication.
			err := extractSymlinkZip(t, symlinkZipBytes(t, entries...), destination, context.Background(), tt.limit)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v; want %v", err, tt.want)
			}
			if files, _ := os.ReadDir(destination); len(files) != 0 {
				t.Fatalf("preflight published output: %v", files)
			}
		})
	}
}

func TestUnzipDirectorySymlinkCorruptionAndCancellation(t *testing.T) {
	data := symlinkZipBytes(t, symlinkZipFixture{"safe", "safe", 0}, symlinkZipFixture{"link", "/absolute-target", os.ModeSymlink})
	offset := bytes.Index(data, []byte("/absolute-target"))
	if offset < 0 {
		t.Fatal("fixture payload missing")
	}
	data[offset+1] ^= 1 // Leave the CRC unchanged, including for a link we would skip.
	destination := t.TempDir()
	if err := extractSymlinkZip(t, data, destination, context.Background(), 1000); !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("corrupt target: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := extractSymlinkZip(t, data, destination, ctx, 1000); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if files, _ := os.ReadDir(destination); len(files) != 0 {
		t.Fatalf("published output: %v", files)
	}
}

func TestUnzipDirectorySymlinkCreationFailure(t *testing.T) {
	destination := t.TempDir()
	// 10,000 ASCII characters exceed Unix target limits and Windows' 16 KiB
	// reparse buffer, while fitting in Go's uint16 UTF-16 byte-length fields.
	data := symlinkZipBytes(t, symlinkZipFixture{"safe", "safe", 0}, symlinkZipFixture{"link", strings.Repeat("a", 10000), os.ModeSymlink})
	err := extractSymlinkZip(t, data, destination, context.Background(), 1<<20)
	if err == nil || !strings.Contains(err.Error(), `create symlink for zip entry "link"`) {
		t.Fatalf("creation error: %v", err)
	}
	if files, _ := os.ReadDir(destination); len(files) != 0 {
		t.Fatalf("failed staging published output: %v", files)
	}
}

func TestUnzipDirectorySymlinkRejectsOtherTypes(t *testing.T) {
	for _, mode := range []os.FileMode{os.ModeNamedPipe, os.ModeSocket, os.ModeDevice} {
		data := symlinkZipBytes(t, symlinkZipFixture{"special", "target", mode})
		err := extractSymlinkZip(t, data, t.TempDir(), context.Background(), 1000)
		if err == nil || !strings.Contains(err.Error(), "unsupported zip entry type") {
			t.Fatalf("special type %v accepted: %v", mode, err)
		}
	}
}

func TestSkippedSymlinkWarningQuotesNames(t *testing.T) {
	output, err := captureSymlinkWarnings(t, func() error {
		WarnSkippedSymlink(context.Background(), "link\n\x1b[31m", "/target\r")
		return nil
	})
	if err != nil || strings.Count(output, "\n") != 1 || strings.ContainsAny(output, "\r\x1b") {
		t.Fatalf("unsafe warning output: %q, %v", output, err)
	}
}

func TestUnzipDirectorySymlinkWarningOutput(t *testing.T) {
	var warnings bytes.Buffer
	ctx := WithSymlinkWarningOutput(context.Background(), &warnings)
	data := symlinkZipBytes(t, symlinkZipFixture{"link", "/etc/hosts", os.ModeSymlink})
	if err := extractSymlinkZip(t, data, t.TempDir(), ctx, 1000); err != nil {
		t.Fatal(err)
	}
	if output := warnings.String(); !strings.Contains(output, "Warning: skipping symlink") || !strings.Contains(output, "Skipped 1 symlink(s)") {
		t.Fatalf("custom warning output unused: %q", output)
	}
}
