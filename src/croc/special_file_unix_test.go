//go:build linux || darwin || freebsd || openbsd

package croc

import (
	"archive/zip"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// specialFileFolder creates "project" in a new working directory, holding a
// regular file next to a named pipe and a socket.
func specialFileFolder(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.Mkdir("project", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("project/regular", []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo("project/pipe", 0o600); err != nil {
		t.Fatal(err)
	}
	// The relative address stays within the length limit for socket paths.
	listener, err := net.Listen("unix", "project/socket")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
}

func requireSpecialFileWarnings(t *testing.T, output string) {
	t.Helper()
	for _, name := range []string{"pipe", "socket"} {
		if strings.Count(output, filepath.Join("project", name)+`": pipes, sockets, and devices are unsupported`) != 1 {
			t.Fatalf("want one warning about %s: %q", name, output)
		}
	}
	if strings.Count(output, "Warning: skipping") != 2 {
		t.Fatalf("unexpected warnings: %q", output)
	}
}

func TestSendFolderSkipsSpecialFiles(t *testing.T) {
	relay := startTestRelay(t, 4)
	specialFileFolder(t)
	files, folders, totalFolders, err := GetFilesInfo([]string{"project"}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	options := Options{
		IsSender:         true,
		SharedSecret:     "special-file-folder-transfer",
		RelayAddress:     relay.address,
		RelayPorts:       append([]string(nil), relay.allPorts...),
		RelayPassword:    "pass123",
		NoPrompt:         true,
		DisableLocal:     true,
		DisableClipboard: true,
		Curve:            "siec",
		Transport:        TransportRelay,
	}
	sender, err := newTestClient(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancelClients(sender) })
	options.IsSender = false
	options.Transport = TransportAuto
	options.OutDir = t.TempDir()
	receiver, err := newTestClient(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancelClients(receiver) })
	var warnings strings.Builder
	sender.warningOutput = &warnings

	results := make(chan error, 2)
	go func() { results <- sender.Send(files, folders, totalFolders) }()
	go func() { results <- receiver.Receive() }()
	waitForTransferResults(t, results, 2, 20*time.Second, sender, receiver)

	requireSpecialFileWarnings(t, warnings.String())
	entries, err := os.ReadDir(filepath.Join(options.OutDir, "project"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("received %v, %v; want only the regular file", entries, err)
	}
	got, err := os.ReadFile(filepath.Join(options.OutDir, "project", "regular"))
	if err != nil || string(got) != "data" {
		t.Fatalf("received %q, %v", got, err)
	}
}

func TestSendOnlySpecialFiles(t *testing.T) {
	specialFileFolder(t)
	files, folders, totalFolders, err := GetFilesInfo([]string{"project/pipe", "project/socket"}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := progressiveTestClient(defaultHashAlgorithm)
	client.Options.Quiet = true
	output, err := captureStderr(t, func() error { return client.Send(files, folders, totalFolders) })
	if err == nil || !strings.Contains(err.Error(), "no supported files to transfer") {
		t.Fatalf("sending nothing reported %v", err)
	}
	requireSpecialFileWarnings(t, output)
}

func TestZipFolderWarnsAboutSpecialFiles(t *testing.T) {
	specialFileFolder(t)
	output, err := captureStderr(t, func() error {
		_, _, _, err := GetFilesInfo([]string{"project"}, true, false, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	requireSpecialFileWarnings(t, output)
	archive, err := zip.OpenReader("project.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if len(archive.File) != 2 || archive.File[0].Name != "project/" || archive.File[1].Name != "project/regular" {
		t.Fatalf("archived entries: %v", archive.File)
	}
}
