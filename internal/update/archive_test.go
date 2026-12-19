package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"math"
	"strings"
	"testing"
)

func TestExtractBinaryRejectsTrailingSlashDuplicateEntries(t *testing.T) {
	t.Run("tar.gz", func(t *testing.T) {
		var archive bytes.Buffer
		gz := gzip.NewWriter(&archive)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: "croc", Typeflag: tar.TypeReg, Mode: 0o755, Size: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("croc")); err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: "croc/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := extractBinary("croc_v11.7.4_Linux-64bit.tar.gz", archive.Bytes(), "croc", &out)
		if err == nil || !strings.Contains(err.Error(), "duplicate entry") {
			t.Fatalf("extractBinary error = %v, want duplicate entry error", err)
		}
	})

	t.Run("zip", func(t *testing.T) {
		var archive bytes.Buffer
		zw := zip.NewWriter(&archive)
		w, err := zw.Create("croc.exe")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("croc")); err != nil {
			t.Fatal(err)
		}
		if _, err := zw.Create("croc.exe/"); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err = extractBinary("croc_v11.7.4_Windows-64bit.zip", archive.Bytes(), "croc.exe", &out)
		if err == nil || !strings.Contains(err.Error(), "duplicate entry") {
			t.Fatalf("extractBinary error = %v, want duplicate entry error", err)
		}
	})
}

func TestExtractBinaryTarRejectsTotalSizeOverflow(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "croc", Typeflag: tar.TypeReg, Mode: 0o755, Size: 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("croc")); err != nil {
		t.Fatal(err)
	}
	// A second header declaring MaxInt64 bytes overflows total += header.Size to a
	// negative int64 when total > 0, bypassing total > 2*maxUpdateArchiveSize.
	if err := tw.WriteHeader(&tar.Header{
		Name:     "overflow.bin",
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     math.MaxInt64,
		Format:   tar.FormatPAX,
	}); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := extractBinary("croc_v11.7.4_Linux-64bit.tar.gz", archive.Bytes(), "croc", &out)
	if err == nil || !strings.Contains(err.Error(), "unpacked update archive is too large") {
		t.Fatalf("extractBinary error = %v, want unpacked size limit error", err)
	}
}
