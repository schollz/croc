package utils

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const TCP_BUFFER_SIZE = 1024 * 64

var bigFileSize = 75000000

type blockingInputReader struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockingInputReader) Read([]byte) (int, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	<-r.release
	return 0, io.EOF
}

func TestGetInputContextCancelsBlockedRead(t *testing.T) {
	reader := &blockingInputReader{started: make(chan struct{}), release: make(chan struct{})}
	defer close(reader.release)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := getInputContext(ctx, bufio.NewReader(reader), "")
		result <- err
	}()
	<-reader.started
	started := time.Now()
	cancel()
	select {
	case err := <-result:
		assert.ErrorIs(t, err, context.Canceled)
		assert.Less(t, time.Since(started), 500*time.Millisecond)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("blocked prompt did not return after cancellation")
	}
}

func TestZipDirectoryRejectsInvalidWireNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  error
	}{
		{"reserved", []string{"aux.txt"}, receivefs.ErrUnsafePath},
		{"space collision", []string{"a b", "a\u202fb"}, receivefs.ErrPathCollision},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tc.name == "reserved" {
				t.Skip("reserved device names cannot be created on Windows")
			}
			src := t.TempDir()
			archive := filepath.Join(t.TempDir(), "out.zip")
			for _, name := range tc.files {
				if err := os.WriteFile(filepath.Join(src, name), []byte("data"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			assert.ErrorIs(t, ZipDirectory(archive, src, nil, nil), tc.want)
			assert.NoFileExists(t, archive)
			assert.NoError(t, ZipDirectory(archive, src, nil, tc.files[:1]))
		})
	}
}

func TestZipDirectoryContextRemovesCanceledArchive(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "archive.zip")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ZipDirectoryContext(ctx, destination, source, nil, nil)
	assert.ErrorIs(t, err, context.Canceled)
	_, statErr := os.Stat(destination)
	assert.True(t, os.IsNotExist(statErr), "canceled zip left %s behind", destination)
}

func TestZipDirectoryFailsOnUnreadableEntry(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforced file permissions")
	}
	for _, unreadable := range []string{"secret.txt", "private"} {
		t.Run(unreadable, func(t *testing.T) {
			source := t.TempDir()
			assert.NoError(t, os.WriteFile(filepath.Join(source, "secret.txt"), []byte("data"), 0o600))
			assert.NoError(t, os.Mkdir(filepath.Join(source, "private"), 0o700))
			blocked := filepath.Join(source, unreadable)
			assert.NoError(t, os.Chmod(blocked, 0))
			t.Cleanup(func() { os.Chmod(blocked, 0o700) })

			destination := filepath.Join(t.TempDir(), "archive.zip")
			assert.ErrorIs(t, ZipDirectory(destination, source, nil, nil), os.ErrPermission)
			assert.NoFileExists(t, destination)

			// An excluded entry is never read, so it does not fail the archive.
			assert.NoError(t, ZipDirectory(destination, source, nil, []string{unreadable}))
		})
	}
}

func TestZipDirectoryExcludesEntryWhenLstatFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforced file permissions")
	}
	source := t.TempDir()
	writeFile(t, source, "restricted/omit.txt")
	writeFile(t, source, "keep.txt")

	// Walk can list the directory but cannot stat its children without search permission.
	dir := filepath.Join(source, "restricted")
	if err := os.Chmod(dir, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	destination := filepath.Join(source, "archive.zip")
	assert.ErrorIs(t, ZipDirectory(destination, source, nil, nil), os.ErrPermission)
	assert.NoFileExists(t, destination)

	for _, tc := range []struct {
		name              string
		exclusions, exact []string
	}{
		{"exclude", []string{"omit"}, nil},
		{"exclude-file", nil, []string{"restricted/omit.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "archive.zip")
			if err := ZipDirectoryWithExactExclusions(dest, source, nil, tc.exclusions, tc.exact); err != nil {
				t.Fatal(err)
			}
			assert.ElementsMatch(t, []string{"archive/", "archive/keep.txt", "archive/restricted/"}, zipMembers(t, dest))
		})
	}
}

func bigFile() {
	os.WriteFile("bigfile.test", bytes.Repeat([]byte("z"), bigFileSize), 0o666)
}

func benchmarkHashFile() string {
	if filename := os.Getenv("CROC_BENCH_FILE"); filename != "" {
		return filename
	}
	bigFile()
	return "bigfile.test"
}

func TestShouldShowHashProgress(t *testing.T) {
	tests := []struct {
		name      string
		requested bool
		size      int64
		want      bool
	}{
		{name: "not requested", requested: false, size: minHashProgressSize, want: false},
		{name: "below threshold", requested: true, size: minHashProgressSize - 1, want: false},
		{name: "at threshold", requested: true, size: minHashProgressSize, want: true},
		{name: "above threshold", requested: true, size: minHashProgressSize + 1, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, shouldShowHashProgress(tt.requested, tt.size))
		})
	}
}

func BenchmarkMD5(b *testing.B) {
	bigFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		MD5HashFile("bigfile.test", false)
	}
}

func BenchmarkXXHash(b *testing.B) {
	filename := benchmarkHashFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := XXHashFile(filename, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkImoHashV2(b *testing.B) {
	filename := benchmarkHashFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := HashFile(filename, "imohash-v2"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkImoHash(b *testing.B) {
	bigFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		IMOHashFile("bigfile.test")
	}
}

func BenchmarkHighwayHash(b *testing.B) {
	bigFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		HighwayHashFile("bigfile.test", false)
	}
}

func BenchmarkImoHashFull(b *testing.B) {
	bigFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		IMOHashFileFull("bigfile.test")
	}
}

func BenchmarkSha256(b *testing.B) {
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		SHA256("hello,world")
	}
}

func BenchmarkMissingChunks(b *testing.B) {
	bigFile()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		MissingChunks("bigfile.test", int64(bigFileSize), TCP_BUFFER_SIZE/2)
	}
}

func TestExists(t *testing.T) {
	bigFile()
	defer os.Remove("bigfile.test")
	fmt.Println(GetLocalIPs())
	assert.True(t, Exists("bigfile.test"))
	assert.False(t, Exists("doesnotexist"))
}

func TestUnusedFilename(t *testing.T) {
	folder := t.TempDir()
	assert.Equal(t, "video.mkv", UnusedFilename(folder, "video.mkv"))
	os.WriteFile(filepath.Join(folder, "video.mkv"), []byte("a"), 0o644)
	assert.Equal(t, "video (1).mkv", UnusedFilename(folder, "video.mkv"))
	os.WriteFile(filepath.Join(folder, "video (1).mkv"), []byte("b"), 0o644)
	assert.Equal(t, "video (2).mkv", UnusedFilename(folder, "video.mkv"))
	os.WriteFile(filepath.Join(folder, "noext"), []byte("c"), 0o644)
	assert.Equal(t, "noext (1)", UnusedFilename(folder, "noext"))
	os.WriteFile(filepath.Join(folder, ".bashrc"), []byte("d"), 0o644)
	assert.Equal(t, ".bashrc (1)", UnusedFilename(folder, ".bashrc"))
}

func TestReservedNames(t *testing.T) {
	root, err := receivefs.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.WriteFileAtomic("a (1).txt", []byte("keep"), 0600))
	names := make(ReservedNames)
	names.Reserve("A (2).txt")
	names.Reserve("a (3).txt/sub/b")
	for _, want := range []string{"a (4).txt", "a (5).txt"} {
		name, err := names.Next(root, "a.txt")
		require.NoError(t, err)
		require.Equal(t, want, name)
	}
}

func TestNumberedFilename(t *testing.T) {
	assert.Equal(t, "dir/.env (2)", NumberedFilename("dir/.env", 2))
	assert.Equal(t, "..config (3).json", NumberedFilename("..config.json", 3))
	assert.Equal(t, "archive.tar (4).gz", NumberedFilename("archive.tar.gz", 4))
}

func TestGenerateRandomPinUsesAllDigits(t *testing.T) {
	seen := make(map[rune]bool)
	for range 2000 {
		pin := GenerateRandomPin()
		assert.Len(t, pin, NbPinNumbers)
		for _, digit := range pin {
			assert.True(t, digit >= '0' && digit <= '9', "unexpected character %q in pin %q", digit, pin)
			seen[digit] = true
		}
	}
	for digit := '0'; digit <= '9'; digit++ {
		assert.True(t, seen[digit], "digit %c never appeared in 2000 pins", digit)
	}
}

func TestRandomFileNameReturnsBareName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	name, err := RandomFileName()
	assert.NoError(t, err)
	assert.Equal(t, filepath.Base(name), name)
	assert.True(t, strings.HasPrefix(name, "croc-stdin-"), name)
	assert.FileExists(t, filepath.Join(dir, name))
}

func TestRemoveMarkedFilesIgnoresTransferredCleanupFile(t *testing.T) {
	// Ensure this test starts with an empty process-local cleanup list.
	assert.NoError(t, RemoveMarkedFiles())

	root := t.TempDir()
	receiverDir := filepath.Join(root, "receiver")
	assert.NoError(t, os.Mkdir(receiverDir, 0o755))
	t.Chdir(receiverDir)

	relativeTarget := filepath.Join(receiverDir, "secret.txt")
	parentTarget := filepath.Join(root, "victim-sibling.txt")
	absoluteTarget := filepath.Join(root, "absolute-target.txt")
	for _, target := range []string{relativeTarget, parentTarget, absoluteTarget} {
		assert.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
	}

	transferredCleanupFile := filepath.Join(receiverDir, "croc-marked-files.txt")
	contents := fmt.Sprintf("secret.txt\n../victim-sibling.txt\n%s\n", absoluteTarget)
	assert.NoError(t, os.WriteFile(transferredCleanupFile, []byte(contents), 0o600))

	assert.NoError(t, RemoveMarkedFiles())
	for _, target := range []string{
		relativeTarget,
		parentTarget,
		absoluteTarget,
		transferredCleanupFile,
	} {
		_, err := os.Stat(target)
		assert.NoError(t, err, "%s should not be removed", target)
	}
}

func TestRemoveMarkedFilesRemovesOnlyLocalMarkedFiles(t *testing.T) {
	assert.NoError(t, RemoveMarkedFiles())

	root := t.TempDir()
	workingDir := filepath.Join(root, "working")
	assert.NoError(t, os.Mkdir(workingDir, 0o755))
	t.Chdir(workingDir)

	localTarget := filepath.Join(workingDir, "croc-temp-file")
	parentTarget := filepath.Join(root, "parent-file")
	assert.NoError(t, os.WriteFile(localTarget, []byte("remove"), 0o600))
	assert.NoError(t, os.WriteFile(parentTarget, []byte("keep"), 0o600))

	MarkFileForRemoval(filepath.Base(localTarget))
	MarkFileForRemoval(filepath.Join("..", filepath.Base(parentTarget)))
	MarkFileForRemoval(parentTarget)
	assert.NoError(t, RemoveMarkedFiles())

	_, err := os.Stat(localTarget)
	assert.True(t, os.IsNotExist(err), "explicitly marked local file should be removed")
	_, err = os.Stat(parentTarget)
	assert.NoError(t, err, "non-local file should not be removed")
}

func TestMD5HashFile(t *testing.T) {
	bigFile()
	defer os.Remove("bigfile.test")
	b, err := MD5HashFile("bigfile.test", false)
	assert.Nil(t, err)
	assert.Equal(t, "8304ff018e02baad0e3555bade29a405", fmt.Sprintf("%x", b))
	_, err = MD5HashFile("bigfile.test.nofile", false)
	assert.NotNil(t, err)
}

func TestHighwayHashFile(t *testing.T) {
	bigFile()
	defer os.Remove("bigfile.test")
	b, err := HighwayHashFile("bigfile.test", false)
	assert.Nil(t, err)
	assert.Equal(t, "3c32999529323ed66a67aeac5720c7bf1301dcc5dca87d8d46595e85ff990329", fmt.Sprintf("%x", b))
	_, err = HighwayHashFile("bigfile.test.nofile", false)
	assert.NotNil(t, err)
}

func TestIMOHashFile(t *testing.T) {
	bigFile()
	defer os.Remove("bigfile.test")
	b, err := IMOHashFile("bigfile.test")
	assert.Nil(t, err)
	assert.Equal(t, "c0d1e12301e6c635f6d4a8ea5c897437", fmt.Sprintf("%x", b))
}

func TestXXHashFile(t *testing.T) {
	bigFile()
	defer os.Remove("bigfile.test")
	b, err := XXHashFile("bigfile.test", false)
	assert.Nil(t, err)
	assert.Equal(t, "4918740eb5ccb6f7", fmt.Sprintf("%x", b))
	_, err = XXHashFile("nofile", false)
	assert.NotNil(t, err)
}

func TestSHA256(t *testing.T) {
	assert.Equal(t, "09ca7e4eaa6e8ae9c7d261167129184883644d07dfba7cbfbc4c8a2e08360d5b", SHA256("hello, world"))
}

func TestByteCountDecimal(t *testing.T) {
	assert.Equal(t, "10.0 kB", ByteCountDecimal(10240))
	assert.Equal(t, "50 B", ByteCountDecimal(50))
	assert.Equal(t, "12.4 MB", ByteCountDecimal(13002343))
	assert.Equal(t, "1023.0 kB", ByteCountDecimal(1023*1024))
	assert.Equal(t, "1.0 MB", ByteCountDecimal(1024*1024-1))
	assert.Equal(t, "1.0 GB", ByteCountDecimal(1024*1024*1024-1))
}

func TestMissingChunks(t *testing.T) {
	fileSize := 100
	chunkSize := 10
	rand.Seed(1)
	bigBuff := make([]byte, fileSize)
	rand.Read(bigBuff)
	os.WriteFile("missing.test", bigBuff, 0o644)
	empty := make([]byte, chunkSize)
	f, err := os.OpenFile("missing.test", os.O_RDWR, 0o644)
	assert.Nil(t, err)
	for block := 0; block < fileSize/chunkSize; block++ {
		if block == 0 || block == 4 || block == 5 || block >= 7 {
			f.WriteAt(empty, int64(block*chunkSize))
		}
	}
	f.Close()

	chunkRanges := MissingChunks("missing.test", int64(fileSize), chunkSize)
	assert.Equal(t, []int64{10, 0, 1, 40, 2, 70, 3}, chunkRanges)

	chunks := ChunkRangesToChunks(chunkRanges)
	assert.Equal(t, []int64{0, 40, 50, 70, 80, 90}, chunks)
	assert.Equal(t, 6, ChunkRangesCount(chunkRanges, int64(fileSize), int64(chunkSize)))
	assert.Equal(t, int64(60), ChunkRangesBytes(chunkRanges, int64(fileSize), int64(chunkSize)))
	assert.True(t, ChunkRangesContain(chunkRanges, 50))
	assert.False(t, ChunkRangesContain(chunkRanges, 60))
	assert.Equal(t, 10, ChunkRangesCount(nil, int64(fileSize), int64(chunkSize)))
	assert.Equal(t, int64(fileSize), ChunkRangesBytes(nil, int64(fileSize), int64(chunkSize)))
	assert.True(t, ChunkRangesContain(nil, 60))

	os.Remove("missing.test")

	content := []byte("temporary file's content")
	tmpfile, err := os.CreateTemp("", "example")
	if err != nil {
		log.Fatal(err)
	}

	defer os.Remove(tmpfile.Name()) // clean up

	if _, err := tmpfile.Write(content); err != nil {
		panic(err)
	}
	if err := tmpfile.Close(); err != nil {
		panic(err)
	}
	chunkRanges = MissingChunks(tmpfile.Name(), int64(len(content)), chunkSize)
	assert.Empty(t, chunkRanges)
	chunkRanges = MissingChunks(tmpfile.Name(), int64(len(content)+10), chunkSize)
	assert.Empty(t, chunkRanges)
	chunkRanges = MissingChunks(tmpfile.Name()+"ok", int64(len(content)), chunkSize)
	assert.Empty(t, chunkRanges)
	chunks = ChunkRangesToChunks(chunkRanges)
	assert.Empty(t, chunks)
}

// func Test1(t *testing.T) {
// 	chunkRanges := MissingChunks("../../m/bigfile.test", int64(75000000), 1024*64/2)
// 	fmt.Println(chunkRanges)
// 	fmt.Println(ChunkRangesToChunks((chunkRanges)))
// 	assert.Nil(t, nil)
// }

func TestHashFile(t *testing.T) {
	content := []byte("temporary file's content")
	tmpfile, err := os.CreateTemp("", "example")
	if err != nil {
		log.Fatal(err)
	}

	defer os.Remove(tmpfile.Name()) // clean up

	if _, err = tmpfile.Write(content); err != nil {
		panic(err)
	}
	if err = tmpfile.Close(); err != nil {
		panic(err)
	}
	hashed, err := HashFile(tmpfile.Name(), "xxhash")
	assert.Nil(t, err)
	assert.Equal(t, "e66c561610ad51e2", fmt.Sprintf("%x", hashed))
}

func TestPublicIP(t *testing.T) {
	ip, err := PublicIP()
	fmt.Println(ip)
	assert.True(t, strings.Contains(ip, ".") || strings.Contains(ip, ":"))
	assert.Nil(t, err)
}

func TestLocalIP(t *testing.T) {
	ip := LocalIP()
	fmt.Println(ip)
	assert.True(t, strings.Contains(ip, ".") || strings.Contains(ip, ":"))
}

func TestLocalIPsFromAddrsIncludesRoutableIPv4AndIPv6(t *testing.T) {
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
		&net.IPNet{IP: net.ParseIP("192.168.1.20"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("::1"), Mask: net.CIDRMask(128, 128)},
		&net.IPNet{IP: net.ParseIP("fe80::20"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("fd00::20"), Mask: net.CIDRMask(64, 128)},
		&net.IPNet{IP: net.ParseIP("2001:db8::20"), Mask: net.CIDRMask(64, 128)},
	}

	assert.Equal(t, []string{"192.168.1.20", "fd00::20", "2001:db8::20"}, localIPsFromAddrs(addrs))
}

func TestGetRandomName(t *testing.T) {
	name := GetRandomName()
	components, err := codephrase.Parse(name)
	assert.NoError(t, err)
	assert.Equal(t, codephrase.FormatThreeWord, components.Format)
}

func intSliceSame(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i, v := range a {
		if v != b[i] {
			return false
		}
	}
	return true
}

func TestFindOpenPorts(t *testing.T) {
	openPorts := FindOpenPorts("127.0.0.1", 9009, 4)
	if !intSliceSame(openPorts, []int{9009, 9010, 9011, 9012}) && !intSliceSame(openPorts, []int{9014, 9015, 9016, 9017}) {
		t.Errorf("openPorts: %v", openPorts)

	}
}

func TestIsLocalUnicastIP(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:9009", "10.0.0.1", "[::1]:9009", "[fe80::1%eth0]:9009", "[fd00::1]:9009", "[::ffff:192.168.1.1]:9009"} {
		assert.True(t, IsLocalUnicastIP(addr), addr)
	}
	for _, addr := range []string{"224.0.0.1", "[ff02::1]:9009"} {
		assert.True(t, IsLocalIP(addr), addr)
		assert.False(t, IsLocalUnicastIP(addr), addr)
	}
	for _, addr := range []string{"8.8.8.8", "relay.example", "[2001:db8::1]:9009"} {
		assert.False(t, IsLocalUnicastIP(addr), addr)
	}
}

func TestIsLocalIP(t *testing.T) {
	assert.True(t, IsLocalIP("192.168.0.14:9009"))
	assert.True(t, IsLocalIP("127.0.0.1:9009"))
	assert.True(t, IsLocalIP("[::1]:9009"))
	// Addresses without a port are checked too.
	assert.True(t, IsLocalIP("127.0.0.1"))
	assert.True(t, IsLocalIP("10.0.0.5"))
	assert.True(t, IsLocalIP("fe80::1"))
	// Link-local addresses from local discovery carry a zone.
	assert.True(t, IsLocalIP("[fe80::1%eth0]:9009"))
	assert.True(t, IsLocalIP("fe80::1%eth0"))
	assert.True(t, IsLocalIP("[fe80::1%en%0]:9009"))
	assert.False(t, IsLocalIP("[2001:db8::1%eth0]:9009"))
	assert.False(t, IsLocalIP("[fe80::1%]:9009"))
	assert.False(t, IsLocalIP("127.0.0.1%eth0:9009"))
	// A hostname that merely contains "127.0.0.1" is not a local address,
	// so the connection must still go through the configured proxy.
	assert.False(t, IsLocalIP("127.0.0.1.nip.io:9009"))
	assert.False(t, IsLocalIP("relay-127.0.0.1.example.com:9009"))
	assert.False(t, IsLocalIP("croc.schollz.com:9009"))
	assert.False(t, IsLocalIP("8.8.8.8:9009"))
}

func TestValidFileName(t *testing.T) {
	// contains regular characters
	assert.Nil(t, ValidFileName("中文.csl"))
	// contains regular characters
	assert.Nil(t, ValidFileName("[something].csl"))
	// contains regular characters
	assert.Nil(t, ValidFileName("[(something)].csl"))
	// contains invisible character
	err := ValidFileName("D中文.cslouglas​")
	assert.NotNil(t, err)
	assert.Equal(t, "non-graphical unicode: e2808b U+8203 in '44e4b8ade696872e63736c6f75676c6173e2808b'", err.Error())
	// contains "..", but not next to a path separator
	assert.Nil(t, ValidFileName("hi..txt"))
	// contains "..", but only next to a path separator on one side
	assert.Nil(t, ValidFileName("rel"+string(os.PathSeparator)+"..txt"))
	assert.Nil(t, ValidFileName("rel.."+string(os.PathSeparator)+"txt"))
	// contains ".." between two path separators, but does not break out of the base directory
	assert.Nil(t, ValidFileName("hi"+string(os.PathSeparator)+".."+string(os.PathSeparator)+"txt"))
	// contains ".." between two path separators, and breaks out of the base directory
	assert.NotNil(t, ValidFileName("hi"+string(os.PathSeparator)+".."+string(os.PathSeparator)+".."+string(os.PathSeparator)+"txt"))
	// contains ".." between a path separator and the beginning or end of the path
	assert.NotNil(t, ValidFileName(".."+string(os.PathSeparator)+"hi.txt"))
	assert.NotNil(t, ValidFileName("hi"+string(os.PathSeparator)+".."+string(os.PathSeparator)+".."+string(os.PathSeparator)+"hi.txt"))
	assert.NotNil(t, ValidFileName(".."))
	// is an absolute path
	assert.NotNil(t, ValidFileName(path.Join(string(os.PathSeparator), "abs", string(os.PathSeparator), "hi.txt")))
}

// zip

// TestUnzipDirectory tests the unzip directory functionality
func TestUnzipDirectory(t *testing.T) {
	// Create temporary directory for tests
	tmpDir, err := os.MkdirTemp("", "unzip_test")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create test zip and extraction directory
	zipPath := filepath.Join(tmpDir, "test.zip")
	extractDir := filepath.Join(tmpDir, "extracted")

	// Create test zip file with proper structure and known mod times
	expectedModTime := time.Date(2023, 2, 1, 10, 30, 0, 0, time.UTC)
	if err := createTestZipWithModTime(zipPath, expectedModTime); err != nil {
		t.Fatalf("Failed to create test zip: %v", err)
	}

	// Test extraction
	err = UnzipDirectory(extractDir, zipPath)
	if err != nil {
		t.Fatalf("UnzipDirectory failed: %v", err)
	}

	// Update expected files to match the actual structure from createTestZipWithModTime
	baseName := "test"
	expectedFiles := []string{
		baseName + "/file1.txt",
		baseName + "/subdir/file2.txt",
		baseName + "/subdir2/file3.txt",
		baseName + "/file4.txt",
	}

	// Also check directories
	expectedDirs := []string{
		baseName + "/",
		baseName + "/subdir/",
		baseName + "/subdir2/",
	}

	// Verify files
	for _, expectedFile := range expectedFiles {
		fullPath := filepath.Join(extractDir, expectedFile)
		if _, err := os.Stat(fullPath); os.IsNotExist(err) {
			t.Errorf("File was not extracted: %s", expectedFile)
		} else {
			// Verify modification time is preserved after extraction
			verifyFileModTime(t, fullPath, expectedModTime)
		}
	}

	// Verify directories
	for _, expectedDir := range expectedDirs {
		fullPath := filepath.Join(extractDir, expectedDir)
		if _, err := os.Stat(fullPath); os.IsNotExist(err) {
			t.Errorf("Directory was not extracted: %s", expectedDir)
		} else {
			// Verify modification time is preserved after extraction
			verifyFileModTime(t, fullPath, expectedModTime)
		}
	}

	// Verify file contents after extraction
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/file1.txt"), "Test content 1")
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/subdir/file2.txt"), "Test content 2")
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/subdir2/file3.txt"), "Test content 3")
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/file4.txt"), "Test content 4")
}

func TestUnzipDirectoryRejectsExpansionBeyondArchiveSize(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "compression-bomb.zip")
	extractDir := filepath.Join(tmpDir, "extracted")
	payload := strings.Repeat("A", 2<<20)

	if err := createZipWithEntries(zipPath, []zipTestEntry{
		{name: "large.txt", content: payload},
	}); err != nil {
		t.Fatalf("Failed to create compression bomb: %v", err)
	}
	archiveInfo, err := os.Stat(zipPath)
	if err != nil {
		t.Fatalf("Failed to stat compression bomb: %v", err)
	}
	assert.Less(t, archiveInfo.Size(), int64(16<<10), "test archive should remain highly compressed")

	err = UnzipDirectory(extractDir, zipPath)
	assert.ErrorIs(t, err, ErrUnzipSizeLimit)
	assert.ErrorContains(t, err, "large.txt")

	_, statErr := os.Stat(filepath.Join(extractDir, "large.txt"))
	assert.True(t, os.IsNotExist(statErr), "pre-validation should reject the archive before writing output")
}

func TestUnzipDirectoryWithLimitAllowsCompressedArchiveAtExactLimit(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "compressed.zip")
	extractDir := filepath.Join(tmpDir, "extracted")
	payload := strings.Repeat("B", 2<<20)

	if err := createZipWithEntries(zipPath, []zipTestEntry{
		{name: "large.txt", content: payload},
	}); err != nil {
		t.Fatalf("Failed to create compressed archive: %v", err)
	}

	err := UnzipDirectoryWithLimit(extractDir, zipPath, int64(len(payload)))
	assert.NoError(t, err)
	verifyFileContent(t, filepath.Join(extractDir, "large.txt"), payload)
}

func TestUnzipDirectoryWithLimitRejectsCombinedEntrySize(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "combined.zip")
	extractDir := filepath.Join(tmpDir, "extracted")
	payload := strings.Repeat("C", 768<<10)

	if err := createZipWithEntries(zipPath, []zipTestEntry{
		{name: "first.txt", content: payload},
		{name: "second.txt", content: payload},
	}); err != nil {
		t.Fatalf("Failed to create combined archive: %v", err)
	}

	err := UnzipDirectoryWithLimit(extractDir, zipPath, 1<<20)
	assert.ErrorIs(t, err, ErrUnzipSizeLimit)
	assert.ErrorContains(t, err, "second.txt")

	_, firstStatErr := os.Stat(filepath.Join(extractDir, "first.txt"))
	assert.True(t, os.IsNotExist(firstStatErr), "declared-size validation should prevent partial extraction")
}

func TestUnzipDirectoryWithLimitRejectsForgedUncompressedSize(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "forged-size.zip")
	extractDir := filepath.Join(tmpDir, "extracted")
	payload := strings.Repeat("D", 2<<20)

	if err := createZipWithEntries(zipPath, []zipTestEntry{
		{name: "forged.txt", content: payload},
	}); err != nil {
		t.Fatalf("Failed to create archive: %v", err)
	}
	forgeCentralDirectoryUncompressedSize(t, zipPath, 1)

	err := UnzipDirectoryWithLimit(extractDir, zipPath, 4<<10)
	assert.ErrorIs(t, err, zip.ErrFormat)
	assert.ErrorContains(t, err, "forged.txt")

	_, statErr := os.Stat(filepath.Join(extractDir, "forged.txt"))
	assert.True(t, os.IsNotExist(statErr), "streaming limit breach should remove partial output")
}

func TestUnzipDirectoryWithLimitRejectsNonPositiveLimit(t *testing.T) {
	for _, limit := range []int64{0, -1} {
		t.Run(fmt.Sprintf("limit_%d", limit), func(t *testing.T) {
			err := UnzipDirectoryWithLimit(t.TempDir(), filepath.Join(t.TempDir(), "unused.zip"), limit)
			assert.ErrorContains(t, err, "must be positive")
			assert.False(t, errors.Is(err, ErrUnzipSizeLimit))
		})
	}
}

func TestCopyWithExtractedSizeLimitDoesNotWritePastLimit(t *testing.T) {
	var destination bytes.Buffer
	remainingBytes := int64(4)

	written, err := copyWithExtractedSizeLimit(&destination, strings.NewReader("12345"), &remainingBytes)
	assert.ErrorIs(t, err, ErrUnzipSizeLimit)
	assert.Equal(t, int64(4), written)
	assert.Equal(t, int64(0), remainingBytes)
	assert.Equal(t, "1234", destination.String())
}

// TestUnzipToNonExistentDirectory tests unzip to non-existent destination
func TestUnzipToNonExistentDirectory(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "unzip_nonexistent_dest_test")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create test zip
	zipPath := filepath.Join(tmpDir, "test.zip")
	expectedModTime := time.Date(2023, 4, 1, 9, 0, 0, 0, time.UTC)
	if err := createTestZipWithModTime(zipPath, expectedModTime); err != nil {
		t.Fatalf("Failed to create test zip: %v", err)
	}

	// Extract to non-existent directory
	extractDir := filepath.Join(tmpDir, "nonexistent", "deep", "path")

	err = UnzipDirectory(extractDir, zipPath)
	if err != nil {
		t.Fatalf("UnzipDirectory failed to create destination directory: %v", err)
	}

	// Update expected files to match the actual structure
	baseName := "test"
	expectedFiles := []string{
		baseName + "/file1.txt",
		baseName + "/subdir/file2.txt",
		baseName + "/subdir2/file3.txt",
		baseName + "/file4.txt",
	}

	// Also check directories
	expectedDirs := []string{
		baseName + "/",
		baseName + "/subdir/",
		baseName + "/subdir2/",
	}

	// Verify files
	for _, expectedFile := range expectedFiles {
		fullPath := filepath.Join(extractDir, expectedFile)
		if _, err := os.Stat(fullPath); os.IsNotExist(err) {
			t.Errorf("File was not extracted to non-existent destination: %s", expectedFile)
		} else {
			// Verify modification time is preserved
			verifyFileModTime(t, fullPath, expectedModTime)
		}
	}

	// Verify directories
	for _, expectedDir := range expectedDirs {
		fullPath := filepath.Join(extractDir, expectedDir)
		if _, err := os.Stat(fullPath); os.IsNotExist(err) {
			t.Errorf("Directory was not extracted to non-existent destination: %s", expectedDir)
		} else {
			// Verify modification time is preserved
			verifyFileModTime(t, fullPath, expectedModTime)
		}
	}
}

func TestUnzipDirectoryRejectsPathTraversal(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "malicious-relative.zip")
	extractDir := filepath.Join(tmpDir, "extract")
	escapedPath := filepath.Join(tmpDir, "escaped.txt")

	err := createZipWithEntries(zipPath, []zipTestEntry{
		{name: "safe/file.txt", content: "safe"},
		{name: "../../escaped.txt", content: "escape"},
	})
	if err != nil {
		t.Fatalf("Failed to create malicious zip: %v", err)
	}

	err = UnzipDirectory(extractDir, zipPath)
	assert.NotNil(t, err)
	assert.Contains(t, err.Error(), "invalid file path")

	_, statErr := os.Stat(escapedPath)
	assert.True(t, os.IsNotExist(statErr), "path traversal should not create files outside destination")

	_, statErr = os.Stat(filepath.Join(extractDir, "safe", "file.txt"))
	assert.True(t, os.IsNotExist(statErr), "pre-validation should prevent partial extraction")
}

func TestUnzipDirectoryRejectsPortablePathHazards(t *testing.T) {
	tests := []struct {
		name    string
		entries []zipTestEntry
	}{
		{name: "absolute", entries: []zipTestEntry{{name: "/absolute.txt", content: "x"}}},
		{name: "drive absolute", entries: []zipTestEntry{{name: `C:\absolute.txt`, content: "x"}}},
		{name: "control", entries: []zipTestEntry{{name: "escape\x1b.txt", content: "x"}}},
		{name: "device", entries: []zipTestEntry{{name: "NUL.txt", content: "x"}}},
		{name: "alternate data stream", entries: []zipTestEntry{{name: "file.txt:stream", content: "x"}}},
		{name: "ssh directory", entries: []zipTestEntry{{name: ".ssh/authorized_keys", content: "x"}}},
		{name: "case folded ssh directory", entries: []zipTestEntry{{name: ".SSH/authorized_keys", content: "x"}}},
		{name: "gnupg directory", entries: []zipTestEntry{{name: ".GnUpG/private-keys-v1.d/key", content: "x"}}},
		{name: "sensitive path inside git", entries: []zipTestEntry{{name: "11/.git/.SSH/authorized_keys", content: "x"}}},
		{name: "case fold collision", entries: []zipTestEntry{
			{name: "README", content: "a"}, {name: "readme", content: "b"},
		}},
		{name: "normalization collision", entries: []zipTestEntry{
			{name: "é.txt", content: "a"}, {name: "e\u0301.txt", content: "b"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "input.zip")
			destination := filepath.Join(root, "output")
			if err := createZipWithEntries(archive, tt.entries); err != nil {
				t.Fatal(err)
			}
			if err := UnzipDirectory(destination, archive); err == nil {
				t.Fatal("unsafe archive was accepted")
			}
			if entries, err := os.ReadDir(destination); err == nil && len(entries) != 0 {
				t.Fatalf("unsafe archive changed destination: %v", entries)
			}
		})
	}
}

func TestUnzipDirectoryAllowsGitRepository(t *testing.T) {
	directory := t.TempDir()
	archive := filepath.Join(directory, "repository.zip")
	destination := filepath.Join(directory, "received")
	entries := []zipTestEntry{
		{name: "11/README.md", content: "working tree\n"},
		{name: "11/.git/config", content: "[core]\n\tbare = false\n"},
		{name: "11/.git/hooks/post-checkout", content: "#!/bin/sh\nexit 0\n"},
		{name: "11/.git/refs/tags/"},
		{name: "other/.GIT/HEAD", content: "ref: refs/heads/main\n"},
		{name: "linked/.git", content: "gitdir: ../11/.git/worktrees/linked\n"},
	}
	if err := createZipWithEntries(archive, entries); err != nil {
		t.Fatal(err)
	}
	if err := UnzipDirectory(destination, archive); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := filepath.Join(destination, filepath.FromSlash(entry.name))
		if strings.HasSuffix(entry.name, "/") {
			info, err := os.Stat(name)
			if err != nil || !info.IsDir() {
				t.Fatalf("extracted directory %q: %v, %v", entry.name, info, err)
			}
			continue
		}
		got, err := os.ReadFile(name)
		if err != nil || string(got) != entry.content {
			t.Fatalf("extracted %q = %q, %v; want %q", entry.name, got, err, entry.content)
		}
	}
}

func FuzzZipPreflight(f *testing.F) {
	var seed bytes.Buffer
	writer := zip.NewWriter(&seed)
	entry, err := writer.CreateHeader(&zip.FileHeader{Name: "safe.txt", Method: zip.Store})
	if err != nil {
		f.Fatal(err)
	}
	if _, err = entry.Write([]byte("safe")); err != nil {
		f.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		f.Fatal(err)
	}
	f.Add(seed.Bytes())
	f.Add([]byte("not a zip"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		archive, openErr := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if openErr != nil {
			return
		}
		_, _ = validateZipEntries(archive.File, 4<<20)
	})
}

func TestUnzipDirectoryRejectsSymlinkParentEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on some Windows setups")
	}

	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "symlink-parent.zip")
	extractDir := filepath.Join(tmpDir, "extract")
	outsideDir := filepath.Join(tmpDir, "outside")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		t.Fatalf("Failed to create extraction directory: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("Failed to create outside directory: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(extractDir, "linked")); err != nil {
		t.Fatalf("Failed to create symlink parent: %v", err)
	}
	if err := createZipWithEntries(zipPath, []zipTestEntry{
		{name: "linked/escaped.txt", content: "escape"},
	}); err != nil {
		t.Fatalf("Failed to create malicious zip: %v", err)
	}

	err := UnzipDirectory(extractDir, zipPath)
	assert.ErrorContains(t, err, "symlink destination path component")

	_, statErr := os.Stat(filepath.Join(outsideDir, "escaped.txt"))
	assert.True(t, os.IsNotExist(statErr), "zip extraction must not write through a symlink parent")
}

func TestUnzipThroughOpenedRootResistsDestinationReplacement(t *testing.T) {
	parent := t.TempDir()
	receiveDirectory := filepath.Join(parent, "receive")
	movedDirectory := filepath.Join(parent, "moved-receive")
	outsideDirectory := filepath.Join(parent, "outside")
	if err := os.Mkdir(receiveDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outsideDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(receiveDirectory, "candidate.zip")
	if err := createZipWithEntries(archivePath, []zipTestEntry{{name: "payload.txt", content: "payload"}}); err != nil {
		t.Fatal(err)
	}
	root, err := receivefs.OpenRoot(receiveDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	archive, err := root.Open("candidate.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	info, err := archive.Stat()
	if err != nil {
		t.Fatal(err)
	}

	if err = os.Rename(receiveDirectory, movedDirectory); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outsideDirectory, receiveDirectory); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err = UnzipDirectoryFromFileAtRootWithLimit(root, archive, info.Size()); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(filepath.Join(movedDirectory, "payload.txt"))
	if err != nil || string(contents) != "payload" {
		t.Fatalf("root-anchored extraction = %q, %v", contents, err)
	}
	if _, err = os.Stat(filepath.Join(outsideDirectory, "payload.txt")); !os.IsNotExist(err) {
		t.Fatalf("replacement destination received archive output: %v", err)
	}
}

func TestResolveUnzipPathRejectsNonLocalEntries(t *testing.T) {
	destination := t.TempDir()
	tests := []struct {
		name  string
		entry string
	}{
		{
			name:  "absolute path",
			entry: filepath.Join(string(os.PathSeparator), "tmp", "croc-absolute-escape.txt"),
		},
		{
			name:  "parent directory",
			entry: "..",
		},
		{
			name:  "parent traversal",
			entry: filepath.Join("..", "croc-relative-escape.txt"),
		},
		{
			name:  "nested parent traversal",
			entry: filepath.Join("safe", "..", "..", "croc-relative-escape.txt"),
		},
		{
			name:  "empty path",
			entry: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := resolveUnzipPath(destination, tt.entry)
			assert.ErrorContains(t, err, "path escapes destination")
		})
	}
}

func TestResolveUnzipPathAllowsLocalEntries(t *testing.T) {
	destination := t.TempDir()

	for _, entry := range []string{
		"file.txt",
		filepath.Join("directory", "file.txt"),
		"directory..name",
	} {
		t.Run(entry, func(t *testing.T) {
			resolved, err := resolveUnzipPath(destination, entry)
			assert.NoError(t, err)
			assert.Equal(t, filepath.Join(destination, entry), resolved)
		})
	}
}

// TestZipAndUnzipRoundTrip tests complete zip/unzip cycle with proper paths
func TestZipAndUnzipRoundTrip(t *testing.T) {
	// Create temporary directory for tests
	tmpDir, err := os.MkdirTemp("", "roundtrip_test")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create source directory with test files
	sourceDir := filepath.Join(tmpDir, "source")
	if err := os.MkdirAll(sourceDir, 0755); err != nil {
		t.Fatalf("Failed to create source directory: %v", err)
	}

	// Use specific mod times for different items
	rootModTime := time.Date(2023, 3, 1, 14, 30, 0, 0, time.UTC)
	subdirModTime := time.Date(2023, 3, 1, 14, 29, 0, 0, time.UTC)
	subdir2ModTime := time.Date(2023, 3, 1, 14, 28, 0, 0, time.UTC)
	fileModTime := time.Date(2023, 3, 1, 14, 31, 0, 0, time.UTC)

	// Create directories structure first
	dirs := []string{
		"subdir",
		"subdir2",
	}

	for _, dir := range dirs {
		fullPath := filepath.Join(sourceDir, dir)
		if err := os.MkdirAll(fullPath, 0755); err != nil {
			t.Fatalf("Failed to create directory: %v", err)
		}
	}

	// Create files with specific modification times
	testFiles := map[string]string{
		"file1.txt":         "Content of file 1",
		"subdir/file2.txt":  "Content of file 2 in subdir",
		"subdir2/file3.txt": "Content of file 3 in another subdir",
		"file4.txt":         "Content of file 4",
	}

	for filePath, content := range testFiles {
		fullPath := filepath.Join(sourceDir, filePath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatalf("Failed to create directory: %v", err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatalf("Failed to create test file: %v", err)
		}
		if err := os.Chtimes(fullPath, fileModTime, fileModTime); err != nil {
			t.Fatalf("Failed to set file time: %v", err)
		}
	}

	// NOW set directory times AFTER creating all files

	// Set time for root source directory
	if err := os.Chtimes(sourceDir, rootModTime, rootModTime); err != nil {
		t.Fatalf("Failed to set source directory time: %v", err)
	}

	// Set times for subdirectories
	dirTimes := map[string]time.Time{
		"subdir":  subdirModTime,
		"subdir2": subdir2ModTime,
	}

	for dir, modTime := range dirTimes {
		fullPath := filepath.Join(sourceDir, dir)
		if err := os.Chtimes(fullPath, modTime, modTime); err != nil {
			t.Fatalf("Failed to set directory %s time: %v", dir, err)
		}
	}

	// Wait a moment to ensure time changes are applied
	time.Sleep(100 * time.Millisecond)

	// Create zip
	zipPath := filepath.Join(tmpDir, "test.zip")
	err = ZipDirectory(zipPath, sourceDir, nil, nil)
	if err != nil {
		t.Fatalf("ZipDirectory failed: %v", err)
	}

	// Print zip contents using Go's zip reader
	fmt.Printf("=== ZIP Archive Contents ===\n")
	archive, err := zip.OpenReader(zipPath)
	if err == nil {
		defer archive.Close()
		for _, f := range archive.File {
			modifiedTime := f.Modified
			if modifiedTime.IsZero() {
				modifiedTime = f.FileHeader.Modified
			}
			fmt.Printf("  %s (dir: %v) modTime: %v\n", f.Name, f.FileInfo().IsDir(), modifiedTime.UTC())
		}
	}

	// Extract to different directory
	extractDir := filepath.Join(tmpDir, "extracted")
	err = UnzipDirectory(extractDir, zipPath)
	if err != nil {
		t.Fatalf("UnzipDirectory failed: %v", err)
	}

	// Expected items (both files and directories)
	baseName := "test"
	expectedItems := []string{
		baseName + "/",
		baseName + "/file1.txt",
		baseName + "/subdir/",
		baseName + "/subdir/file2.txt",
		baseName + "/subdir2/",
		baseName + "/subdir2/file3.txt",
		baseName + "/file4.txt",
	}

	expectedExtractedTimes := map[string]time.Time{
		baseName + "/":                  rootModTime,
		baseName + "/subdir/":           subdirModTime,
		baseName + "/subdir2/":          subdir2ModTime,
		baseName + "/file1.txt":         fileModTime,
		baseName + "/subdir/file2.txt":  fileModTime,
		baseName + "/subdir2/file3.txt": fileModTime,
		baseName + "/file4.txt":         fileModTime,
	}

	// Verify all items exist with correct modification times
	fmt.Printf("=== Extracted Files Verification ===\n")
	for _, itemPath := range expectedItems {
		fullPath := filepath.Join(extractDir, itemPath)
		if _, err := os.Stat(fullPath); os.IsNotExist(err) {
			t.Errorf("Item was not extracted: %s", itemPath)
			continue
		}

		// Verify with test assertion
		expectedTime := expectedExtractedTimes[itemPath]
		verifyFileModTime(t, fullPath, expectedTime)
	}

	// Verify file contents
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/file1.txt"), "Content of file 1")
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/subdir/file2.txt"), "Content of file 2 in subdir")
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/subdir2/file3.txt"), "Content of file 3 in another subdir")
	verifyFileContent(t, filepath.Join(extractDir, baseName+"/file4.txt"), "Content of file 4")
}

// Helper function to create test zip file with specific modification time
func createTestZipWithModTime(zipPath string, modTime time.Time) error {
	file, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := zip.NewWriter(file)
	defer writer.Close()

	// Get base name for consistent structure
	baseName := strings.TrimSuffix(filepath.Base(zipPath), ".zip")

	// First create entries for directories with modification time
	dirs := []string{
		baseName + "/",
		baseName + "/subdir/",
		baseName + "/subdir2/",
	}

	for _, dir := range dirs {
		header := &zip.FileHeader{
			Name:     filepath.ToSlash(dir),
			Modified: modTime,
		}
		_, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
	}

	// Then create files
	files := []struct {
		name    string
		content string
	}{
		{filepath.Join(baseName, "file1.txt"), "Test content 1"},
		{filepath.Join(baseName, "subdir", "file2.txt"), "Test content 2"},
		{filepath.Join(baseName, "subdir2", "file3.txt"), "Test content 3"},
		{filepath.Join(baseName, "file4.txt"), "Test content 4"},
	}

	for _, f := range files {
		header := &zip.FileHeader{
			Name:     filepath.ToSlash(f.name),
			Modified: modTime,
			Method:   zip.Deflate,
		}

		w, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(f.content)); err != nil {
			return err
		}
	}

	return nil
}

type zipTestEntry struct {
	name    string
	content string
}

func createZipWithEntries(zipPath string, entries []zipTestEntry) error {
	file, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := zip.NewWriter(file)
	for _, entry := range entries {
		header := &zip.FileHeader{
			Name:   filepath.ToSlash(entry.name),
			Method: zip.Deflate,
		}
		w, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(entry.content)); err != nil {
			return err
		}
	}

	return writer.Close()
}

func forgeCentralDirectoryUncompressedSize(t *testing.T, zipPath string, size uint32) {
	t.Helper()
	archiveBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatalf("Failed to read archive for mutation: %v", err)
	}
	centralDirectorySignature := []byte{'P', 'K', 1, 2}
	centralDirectoryOffset := bytes.Index(archiveBytes, centralDirectorySignature)
	if centralDirectoryOffset < 0 {
		t.Fatal("Archive has no central directory entry")
	}
	uncompressedSizeOffset := centralDirectoryOffset + 24
	if uncompressedSizeOffset+4 > len(archiveBytes) {
		t.Fatal("Central directory entry is truncated")
	}
	binary.LittleEndian.PutUint32(archiveBytes[uncompressedSizeOffset:uncompressedSizeOffset+4], size)
	if err := os.WriteFile(zipPath, archiveBytes, 0o600); err != nil {
		t.Fatalf("Failed to write mutated archive: %v", err)
	}
}

// Helper function to verify file content
func verifyFileContent(t *testing.T, filePath, expectedContent string) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Errorf("Failed to read file %s: %v", filePath, err)
		return
	}

	if string(content) != expectedContent {
		t.Errorf("Content mismatch for %s, expected '%s', got '%s'",
			filePath, expectedContent, string(content))
	}
}

// Helper function to verify file modification time
func verifyFileModTime(t *testing.T, filePath string, expectedTime time.Time) {
	info, err := os.Stat(filePath)
	if err != nil {
		t.Errorf("Failed to stat file %s: %v", filePath, err)
		return
	}

	// Compare times truncated to seconds (file system precision may vary)
	expected := expectedTime.UTC().Truncate(time.Second)
	actual := info.ModTime().UTC().Truncate(time.Second)

	if !actual.Equal(expected) {
		t.Errorf("Modification time mismatch for %s, expected %v, got %v",
			filePath, expected, actual)
	}
}

// TestHashFileCtxNoCancellation tests HashFileCtx without cancellation
func TestHashFileCtxNoCancellation(t *testing.T) {
	// Use the same bigFile() function as other tests
	bigFile()
	defer os.Remove("bigfile.test")

	ctx := context.Background()

	// Test each algorithm - using the same expected values from existing tests
	tests := []struct {
		name      string
		algorithm string
		wantHash  string
	}{
		{
			name:      "MD5 hash",
			algorithm: "md5",
			wantHash:  "8304ff018e02baad0e3555bade29a405", // From TestMD5HashFile
		},
		{
			name:      "XXHash",
			algorithm: "xxhash",
			wantHash:  "4918740eb5ccb6f7", // From TestXXHashFile
		},
		{
			name:      "imohash",
			algorithm: "imohash",
			wantHash:  "c0d1e12301e6c635f6d4a8ea5c897437", // From TestIMOHashFile
		},
		{
			name:      "highway",
			algorithm: "highway",
			wantHash:  "3c32999529323ed66a67aeac5720c7bf1301dcc5dca87d8d46595e85ff990329", // From TestHighwayHashFile
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test without progress bar
			hash, err := HashFileCtx(ctx, "bigfile.test", tt.algorithm)
			assert.NoError(t, err, "HashFileCtx should not return error")
			assert.Equal(t, tt.wantHash, fmt.Sprintf("%x", hash),
				"Hash should match for algorithm %s", tt.algorithm)

			// Test with progress bar (false)
			hash, err = HashFileCtx(ctx, "bigfile.test", tt.algorithm, false)
			assert.NoError(t, err, "HashFileCtx with showProgress=false should not return error")
			assert.Equal(t, tt.wantHash, fmt.Sprintf("%x", hash),
				"Hash should match for algorithm %s with showProgress=false", tt.algorithm)

			// Test with progress bar (true) - only for non-imohash to avoid spinner issues in tests
			if tt.algorithm != "imohash" {
				hash, err = HashFileCtx(ctx, "bigfile.test", tt.algorithm, true)
				assert.NoError(t, err, "HashFileCtx with showProgress=true should not return error")
				assert.Equal(t, tt.wantHash, fmt.Sprintf("%x", hash),
					"Hash should match for algorithm %s with showProgress=true", tt.algorithm)
			}
		})
	}

	// Test symlink handling - match original behavior
	t.Run("Symlink handling", func(t *testing.T) {
		// Create symlink to bigfile.test
		symlinkPath := "bigfile.test.symlink"
		defer os.Remove(symlinkPath)

		err := os.Symlink("bigfile.test", symlinkPath)
		if err != nil && strings.Contains(err.Error(), "privilege") {
			t.Skip("Skipping symlink test - requires privilege")
		}
		assert.NoError(t, err, "Should create symlink")

		// Hash the symlink
		hash, err := HashFileCtx(ctx, symlinkPath, "md5")
		assert.NoError(t, err, "Should hash symlink target path")
		assert.NotNil(t, hash, "Should return hash for symlink")

		// The original HashFile returns []byte(SHA256(target))
		// SHA256("bigfile.test") = "3ae29e98bba80ccefc79289c59cc34cb7223954310bb61c6a26147bb9b08c4e4"
		// []byte("3ae29e98...") = ASCII bytes of hex string

		// When converted back with fmt.Sprintf("%x", hash):
		// ASCII '3' = 0x33, 'a' = 0x61, 'e' = 0x65, '2' = 0x32, etc.
		// So fmt.Sprintf("%x", []byte("3ae2...")) = "33616532..."

		actualHex := fmt.Sprintf("%x", hash)

		// Let's compute what we SHOULD get:
		targetPath := "bigfile.test"
		expectedSHA256Hex := SHA256(targetPath) // "3ae29e98..."
		expectedBytes := []byte(expectedSHA256Hex)
		expectedResultHex := fmt.Sprintf("%x", expectedBytes) // hex of ASCII bytes

		// Debug
		t.Logf("Target path: '%s'", targetPath)
		t.Logf("SHA256(target) hex: %s", expectedSHA256Hex)
		t.Logf("Expected result (hex of ASCII bytes): %s", expectedResultHex)
		t.Logf("Actual result: %s", actualHex)

		// They should match!
		assert.Equal(t, expectedResultHex, actualHex,
			"HashFileCtx should behave exactly like HashFile for symlinks")

		// Also test with original HashFile to ensure consistency
		originalHash, err := HashFile(symlinkPath, "md5")
		assert.NoError(t, err)
		originalHex := fmt.Sprintf("%x", originalHash)

		assert.Equal(t, originalHex, actualHex,
			"HashFileCtx should return same result as HashFile for symlinks")
	})
	// Test error cases
	t.Run("Error cases", func(t *testing.T) {
		// Non-existent file
		hash, err := HashFileCtx(ctx, "non_existent_file_12345.test", "md5")
		assert.Error(t, err, "Should return error for non-existent file")
		assert.Nil(t, hash, "Hash should be nil on error")

		// Unsupported algorithm
		hash, err = HashFileCtx(ctx, "bigfile.test", "unsupported_algo")
		assert.Error(t, err, "Should return error for unsupported algorithm")
		assert.Contains(t, err.Error(), "unsupported algorithm")
		assert.Nil(t, hash, "Hash should be nil on error")
	})
}

// TestHashFileCtxWithCancellation tests HashFileCtx with context cancellation
func TestHashFileCtxWithCancellation(t *testing.T) {
	// Use the same bigFile() function
	bigFile()
	defer os.Remove("bigfile.test")

	// Test 1: Cancel before starting
	t.Run("Cancel before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel immediately

		hash, err := HashFileCtx(ctx, "bigfile.test", "md5")
		assert.Error(t, err, "Should return error when context cancelled before start")
		assert.Equal(t, context.Canceled, err, "Error should be context.Canceled")
		assert.Nil(t, hash, "Hash should be nil when cancelled")
	})

	// Test 2: Cancel during operation
	t.Run("Cancel during operation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())

		// Start hash operation in goroutine
		errCh := make(chan error, 1)
		hashCh := make(chan []byte, 1)

		go func() {
			hash, err := HashFileCtx(ctx, "bigfile.test", "md5", false)
			if err != nil {
				errCh <- err
				hashCh <- nil
			} else {
				errCh <- nil
				hashCh <- hash
			}
		}()

		// Cancel after a short delay
		time.Sleep(10 * time.Millisecond)
		cancel()

		// Wait for result
		select {
		case err := <-errCh:
			hash := <-hashCh
			// Either we got an error (cancelled) or a hash (completed before cancellation)
			if err != nil {
				// Check if it's a context error
				if err == context.Canceled || err == context.DeadlineExceeded {
					assert.Error(t, err, "Should return context error when cancelled")
				}
				assert.Nil(t, hash, "Hash should be nil when cancelled")
			} else {
				// Completed successfully before cancellation
				assert.NotNil(t, hash, "If not cancelled, should return hash")
				assert.Equal(t, 16, len(hash), "MD5 hash should be 16 bytes")
				// Verify it's the correct hash
				assert.Equal(t, "8304ff018e02baad0e3555bade29a405", fmt.Sprintf("%x", hash))
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Test timed out")
		}
	})

	// Test 3: Cancel with deadline
	t.Run("Cancel with deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
		defer cancel()

		// For a 75MB file, MD5 should take more than 1ms
		hash, err := HashFileCtx(ctx, "bigfile.test", "md5", false)
		assert.Error(t, err, "Should timeout for 75MB file with 1ms deadline")
		assert.Equal(t, context.DeadlineExceeded, err, "Error should be context.DeadlineExceeded")
		assert.Nil(t, hash, "Hash should be nil when deadline exceeded")
	})

	// Test 4: Imohash should be fast enough to complete before cancellation
	t.Run("Imohash fast completion", func(t *testing.T) {
		ctx := t.Context()

		// Imohash samples the file, so it should complete quickly
		hash, err := HashFileCtx(ctx, "bigfile.test", "imohash", false)
		assert.NoError(t, err, "Imohash should complete before any cancellation")
		assert.NotNil(t, hash, "Should return hash for imohash")
		assert.Equal(t, 16, len(hash), "Imohash should be 16 bytes")
		// Verify it's the correct hash
		assert.Equal(t, "c0d1e12301e6c635f6d4a8ea5c897437", fmt.Sprintf("%x", hash))
	})
}

// TestHashFileCtxEquivalence tests that HashFileCtx produces same results as original HashFile
func TestHashFileCtxEquivalence(t *testing.T) {
	// Use bigFile() for consistency
	bigFile()
	defer os.Remove("bigfile.test")

	algorithms := []string{"md5", "xxhash", "imohash", "highway"}

	for _, algorithm := range algorithms {
		t.Run(algorithm, func(t *testing.T) {
			// Get hash using original HashFile
			originalHash, err1 := HashFile("bigfile.test", algorithm)

			// Get hash using HashFileCtx with background context
			ctxHash, err2 := HashFileCtx(context.Background(), "bigfile.test", algorithm)

			// Both should succeed or fail together
			if err1 != nil {
				assert.Error(t, err2, "HashFileCtx should also fail if HashFile fails")
				t.Logf("Both failed as expected: %v", err1)
			} else {
				assert.NoError(t, err2, "HashFileCtx should not fail if HashFile succeeds")
				assert.NotNil(t, originalHash, "Original hash should not be nil")
				assert.NotNil(t, ctxHash, "Context hash should not be nil")

				// Compare hex representations
				originalHex := fmt.Sprintf("%x", originalHash)
				ctxHex := fmt.Sprintf("%x", ctxHash)
				assert.Equal(t, originalHex, ctxHex,
					"HashFile and HashFileCtx should produce same hash for algorithm %s. Got %s vs %s",
					algorithm, originalHex, ctxHex)

				// Also verify against known values from existing tests
				switch algorithm {
				case "md5":
					assert.Equal(t, "8304ff018e02baad0e3555bade29a405", originalHex)
				case "xxhash":
					assert.Equal(t, "4918740eb5ccb6f7", originalHex)
				case "imohash":
					assert.Equal(t, "c0d1e12301e6c635f6d4a8ea5c897437", originalHex)
				case "highway":
					assert.Equal(t, "3c32999529323ed66a67aeac5720c7bf1301dcc5dca87d8d46595e85ff990329", originalHex)
				}
			}
		})
	}
}

// TestHashFileCtxLargeFile tests with larger files (already using bigfile.test)
func TestHashFileCtxLargeFile(t *testing.T) {
	// Skip in short mode
	if testing.Short() {
		t.Skip("Skipping large file test in short mode")
	}

	// Use bigFile()
	bigFile()
	defer os.Remove("bigfile.test")

	ctx := context.Background()

	// Test each algorithm with large file
	algorithms := []string{"md5", "xxhash", "imohash", "highway"}

	for _, algorithm := range algorithms {
		t.Run(algorithm, func(t *testing.T) {
			hash, err := HashFileCtx(ctx, "bigfile.test", algorithm, false)
			assert.NoError(t, err, "Should hash large file with algorithm %s", algorithm)
			assert.NotNil(t, hash, "Should return hash for large file")

			// Verify hash size
			switch algorithm {
			case "md5":
				assert.Equal(t, 16, len(hash), "MD5 should be 16 bytes")
			case "xxhash":
				assert.Equal(t, 8, len(hash), "XXHash should be 8 bytes")
			case "imohash":
				assert.Equal(t, 16, len(hash), "Imohash should be 16 bytes")
			case "highway":
				assert.Equal(t, 32, len(hash), "HighwayHash should be 32 bytes")
			}

			// Verify against known values
			switch algorithm {
			case "md5":
				assert.Equal(t, "8304ff018e02baad0e3555bade29a405", fmt.Sprintf("%x", hash))
			case "xxhash":
				assert.Equal(t, "4918740eb5ccb6f7", fmt.Sprintf("%x", hash))
			case "imohash":
				assert.Equal(t, "c0d1e12301e6c635f6d4a8ea5c897437", fmt.Sprintf("%x", hash))
			case "highway":
				assert.Equal(t, "3c32999529323ed66a67aeac5720c7bf1301dcc5dca87d8d46595e85ff990329", fmt.Sprintf("%x", hash))
			}
		})
	}
}

// zipMembers returns the slash-separated names of every entry in the archive.
func zipMembers(t *testing.T, zipPath string) []string {
	t.Helper()
	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer archive.Close()
	names := make([]string, 0, len(archive.File))
	for _, f := range archive.File {
		names = append(names, f.Name)
	}
	return names
}

func writeFile(t *testing.T, dir, rel string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// TestZipDirectoryHonoursExclusions covers the --exclude flag in zip mode.
// Regression test for https://github.com/schollz/croc/issues/1087.
func TestZipDirectoryHonoursExclusions(t *testing.T) {
	tmpDir := t.TempDir()
	src := filepath.Join(tmpDir, "src")
	for _, rel := range []string{
		"main.go",
		"node_modules/pkg.json",
		".venv/file.py",
		"my\u00a0notes.txt",
	} {
		writeFile(t, src, rel)
	}

	zipPath := filepath.Join(tmpDir, "src.zip")
	if err := ZipDirectory(zipPath, src, nil, []string{"node_modules", ".venv", "my\u00a0notes"}); err != nil {
		t.Fatalf("ZipDirectory: %v", err)
	}

	members := zipMembers(t, zipPath)
	for _, name := range members {
		if strings.Contains(name, "node_modules") || strings.Contains(name, ".venv") || strings.Contains(name, "notes") {
			t.Errorf("excluded path leaked into zip: %s\n  members: %v", name, members)
		}
	}
	wantKept := "src/main.go"
	found := slices.Contains(members, wantKept)
	if !found {
		t.Errorf("expected %q in zip; got %v", wantKept, members)
	}
}

// TestZipDirectoryHonoursIgnoredPaths covers the --git flag in zip mode.
// Regression test for https://github.com/schollz/croc/issues/1087.
func TestZipDirectoryHonoursIgnoredPaths(t *testing.T) {
	tmpDir := t.TempDir()
	src := filepath.Join(tmpDir, "src")
	for _, rel := range []string{
		"main.go",
		"build/output.bin",
		"secrets/key.pem",
	} {
		writeFile(t, src, rel)
	}

	absSecrets, err := filepath.Abs(filepath.Join(src, "secrets"))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	absSecretFile, err := filepath.Abs(filepath.Join(src, "secrets/key.pem"))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	ignored := map[string]bool{
		absSecrets:    true, // directory entry
		absSecretFile: true, // file entry
	}

	zipPath := filepath.Join(tmpDir, "src.zip")
	if err := ZipDirectory(zipPath, src, ignored, nil); err != nil {
		t.Fatalf("ZipDirectory: %v", err)
	}

	members := zipMembers(t, zipPath)
	for _, name := range members {
		if strings.Contains(name, "secrets") {
			t.Errorf("ignored path leaked into zip: %s\n  members: %v", name, members)
		}
	}
	wantKept := []string{"src/main.go", "src/build/output.bin"}
	for _, want := range wantKept {
		found := slices.Contains(members, want)
		if !found {
			t.Errorf("expected %q in zip; got %v", want, members)
		}
	}
}

func TestUnzipDirectoryRenamePreservesModTimes(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "test.zip")
	incoming := time.Date(2023, 2, 1, 10, 30, 0, 0, time.UTC)
	if err := createTestZipWithModTime(archive, incoming); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "test", "subdir")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(folder, "file2.txt")
	if err := os.WriteFile(original, []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := incoming.Add(-time.Hour)
	if err := os.Chtimes(original, local, local); err != nil {
		t.Fatal(err)
	}
	if err := UnzipDirectoryContext(WithRenameExisting(t.Context()), dir, archive); err != nil {
		t.Fatal(err)
	}
	verifyFileModTime(t, original, local)
	verifyFileModTime(t, filepath.Join(folder, "file2 (1).txt"), incoming)
	verifyFileModTime(t, folder, incoming)
}

func TestUnzipDirectoryOverwritePromptReplacesStdin(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "test.zip")
	extractDir := filepath.Join(tmpDir, "extracted")
	if err := createTestZipWithModTime(zipPath, time.Date(2023, 2, 1, 10, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("Failed to create test zip: %v", err)
	}
	if err := UnzipDirectory(extractDir, zipPath); err != nil {
		t.Fatalf("UnzipDirectory failed: %v", err)
	}
	changed := []string{"test/file1.txt", "test/file4.txt"}
	for _, name := range changed {
		if err := os.WriteFile(filepath.Join(extractDir, name), []byte("local edit"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var asked []string
	ctx := WithOverwritePrompt(context.Background(), func(_ context.Context, name string) (bool, error) {
		asked = append(asked, name)
		return name == "test/file1.txt", nil
	})
	if err := UnzipDirectoryContext(ctx, extractDir, zipPath); err != nil {
		t.Fatalf("UnzipDirectoryContext failed: %v", err)
	}
	if len(asked) != 4 {
		t.Errorf("asked about %v, want the four existing members", asked)
	}
	verifyFileContent(t, filepath.Join(extractDir, "test/file1.txt"), "Test content 1")
	verifyFileContent(t, filepath.Join(extractDir, "test/file4.txt"), "local edit")

	want := errors.New("prompt failed")
	ctx = WithOverwritePrompt(context.Background(), func(context.Context, string) (bool, error) { return false, want })
	if err := UnzipDirectoryContext(ctx, extractDir, zipPath); !errors.Is(err, want) {
		t.Errorf("UnzipDirectoryContext error = %v, want %v", err, want)
	}
}

func TestZipAndUnzipSymlinkRoundTrip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("aa"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "real.txt"), []byte("rr"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(src, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../real.txt", filepath.Join(src, "sub", "up.txt")); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(dir, "out.zip")
	if err := ZipDirectory(archivePath, src, nil, nil); err != nil {
		t.Fatalf("zip: %v", err)
	}
	out := filepath.Join(dir, "out")
	if err := UnzipDirectoryWithLimit(out, archivePath, 1<<20); err != nil {
		t.Fatalf("unzip: %v", err)
	}

	// ZipDirectory names the archive root after the archive itself.
	root := filepath.Join(out, "out")
	for _, tc := range []struct{ name, want string }{
		{"link.txt", "a.txt"},
		{filepath.Join("sub", "up.txt"), "../real.txt"},
	} {
		got, err := os.Readlink(filepath.Join(root, tc.name))
		if err != nil {
			t.Fatalf("%s: not restored as a symlink: %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: target = %q, want %q", tc.name, got, tc.want)
		}
	}

	// Send the same tree again with a different nested link. The receiver
	// must replace the link itself and leave its previous target alone.
	link := filepath.Join(src, "sub", "up.txt")
	assert.NoError(t, os.Remove(link))
	assert.NoError(t, os.Symlink("real.txt", link))
	assert.NoError(t, os.Remove(archivePath))
	assert.NoError(t, ZipDirectory(archivePath, src, nil, nil))
	oldTarget := filepath.Join(root, "real.txt")
	assert.NoError(t, os.WriteFile(oldTarget, []byte("local"), 0o600))
	ctx := WithOverwritePrompt(t.Context(), func(context.Context, string) (bool, error) { return true, nil })
	assert.NoError(t, UnzipDirectoryContext(ctx, out, archivePath))
	got, err := os.Readlink(filepath.Join(root, "sub", "up.txt"))
	assert.NoError(t, err)
	assert.Equal(t, "real.txt", got)
	verifyFileContent(t, oldTarget, "local")
}

func TestChunkRangesToChunksIgnoresTrailingStart(t *testing.T) {
	assert.Equal(t, []int64{0, 10}, ChunkRangesToChunks([]int64{10, 0, 2, 30}))
	assert.Empty(t, ChunkRangesToChunks([]int64{10, 30}))
}

func TestExistsReturnsFalseForReceiveURL(t *testing.T) {
	assert.False(t, Exists("http://localhost:12345/?code=carroll-fitted-jam"))
}
