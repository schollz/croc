package utils

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cespare/xxhash/v2"
	"github.com/kalafut/imohash"
	"github.com/minio/highwayhash"
	"github.com/schollz/croc/v11/src/codephrase"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/schollz/progressbar/v3"
)

const NbPinNumbers = 4

const minHashProgressSize int64 = 200 * 1024 * 1024

func shouldShowHashProgress(requested bool, size int64) bool {
	return requested && size >= minHashProgressSize
}

func newFileProgress(action, fname string, size int64) *progressbar.ProgressBar {
	output, colorEnabled := termui.Output(os.Stderr)
	return termui.NewProgress(termui.ProgressConfig{
		Max:           size,
		Description:   termui.ProgressDescription(action+" ", path.Base(fname), colorEnabled),
		Writer:        output,
		ColorEnabled:  colorEnabled,
		ClearOnFinish: true,
		Throttle:      100 * time.Millisecond,
	})
}

func clearUnfinishedProgress(bar *progressbar.ProgressBar) {
	if bar != nil && !bar.IsFinished() {
		_ = bar.Clear()
	}
}

// Get or create home directory
func GetConfigDir(requireValidPath bool) (homedir string, err error) {
	if envHomedir, isSet := os.LookupEnv("CROC_CONFIG_DIR"); isSet {
		homedir = envHomedir
	} else if xdgConfigHome, isSet := os.LookupEnv("XDG_CONFIG_HOME"); isSet {
		homedir = path.Join(xdgConfigHome, "croc")
	} else {
		homedir, err = os.UserHomeDir()
		if err != nil {
			if !requireValidPath {
				err = nil
				homedir = ""
			}
			return
		}
		homedir = path.Join(homedir, ".config", "croc")
	}

	if requireValidPath {
		if _, err = os.Stat(homedir); os.IsNotExist(err) {
			err = os.MkdirAll(homedir, 0o700)
		}
	}
	return
}

// Exists reports whether the named file or directory exists.
func Exists(name string) bool {
	if _, err := os.Stat(name); err != nil {
		if os.IsNotExist(err) || isInvalidPathError(err) {
			return false
		}
	}
	return true
}

// NumberedFilename inserts a copy number before the last extension. Leading
// dots belong to the basename, so ".env" stays hidden as ".env (1)".
func NumberedFilename(name string, n int) string {
	ext := path.Ext(strings.TrimLeft(path.Base(name), "."))
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext)
}

// ReservedNames tracks planned receive paths, including implicit parent
// directories. Paths use the same portable collision keys as the manifest.
type ReservedNames map[string]bool

// Reserve marks a path and all its parent directories as taken.
func (names ReservedNames) Reserve(name string) {
	for name = path.Clean(name); name != "." && name != "/"; name = path.Dir(name) {
		key := receivefs.CollisionKey(name)
		if names[key] {
			break // Its parents were reserved with it.
		}
		names[key] = true
	}
}

// Next reserves a numbered sibling absent from the plan and the receive root.
// The caller still needs to handle a concurrent file creation at publication.
func (names ReservedNames) Next(root *receivefs.Root, name string) (string, error) {
	for n := 1; ; n++ {
		candidate := NumberedFilename(name, n)
		if names[receivefs.CollisionKey(candidate)] {
			continue
		}
		if _, err := root.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			names.Reserve(candidate)
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
}

// UnusedFilename returns a filename in folder that does not exist yet,
// appending " (1)", " (2)", etc. before the extension of name until an
// unused one is found.
func UnusedFilename(folder, name string) string {
	if !Exists(path.Join(folder, name)) {
		return name
	}
	for i := 1; ; i++ {
		candidate := NumberedFilename(name, i)
		if !Exists(path.Join(folder, candidate)) {
			return candidate
		}
	}
}

// IsAffirmative recognizes an explicit yes. Callers decide whether an empty
// line is acceptable and must check input errors before granting consent.
func IsAffirmative(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// stdinReader is shared by all prompts so that piped or typed-ahead
// answers buffered past one line survive to the next prompt.
var stdinReader = bufio.NewReader(os.Stdin)

// GetInput returns one line of input from stdin with a given prompt,
// with surrounding whitespace trimmed. On read error (e.g. closed or
// exhausted stdin) the returned string is empty, so callers that treat
// an empty answer as consent must check the error.
func GetInput(prompt string) (string, error) {
	return GetInputContext(context.Background(), prompt)
}

// GetInputContext returns one line of input from stdin, or the context error
// when the caller is canceled while waiting for input. The read runs in a
// goroutine because terminals and arbitrary pipes do not provide a portable
// context-aware read operation. A canceled CLI process exits without waiting
// for that goroutine.
func GetInputContext(ctx context.Context, prompt string) (string, error) {
	return getInputContext(ctx, stdinReader, prompt)
}

func getInputContext(ctx context.Context, reader *bufio.Reader, prompt string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	output, colorEnabled := termui.Output(os.Stderr)
	fmt.Fprint(output, termui.PromptChoices(prompt, colorEnabled))
	type inputResult struct {
		text string
		err  error
	}
	result := make(chan inputResult, 1)
	go func() {
		text, err := reader.ReadString('\n')
		text = strings.TrimSpace(text)
		if errors.Is(err, io.EOF) && text != "" {
			// A final line without a trailing newline is still a valid answer.
			err = nil
		}
		result <- inputResult{text: text, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case input := <-result:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return input.text, input.err
	}
}

type overwritePromptKey struct{}

// WithOverwritePrompt makes an extraction under the returned context call ask,
// not read stdin, to decide whether to overwrite an existing zip member.
func WithOverwritePrompt(ctx context.Context, ask func(ctx context.Context, name string) (bool, error)) context.Context {
	return context.WithValue(ctx, overwritePromptKey{}, ask)
}

type renameExistingKey struct{}

// WithRenameExisting makes an extraction under the returned context call keep
// an existing file and write the zip member under an unused name instead.
func WithRenameExisting(ctx context.Context) context.Context {
	return context.WithValue(ctx, renameExistingKey{}, true)
}

// publishZipMember commits a staged member without replacing anything, even a
// file created after extraction began. A taken path gets a numbered name.
func publishZipMember(root *receivefs.Root, staged string, entry zipReceiveEntry, reserved ReservedNames) error {
	destination := entry.Path
	_, err := root.Lstat(destination)
	taken := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for {
		if taken {
			if destination, err = reserved.Next(root, entry.Path); err != nil {
				return err
			}
		}
		if entry.Kind == receivefs.KindSymlink {
			err = root.Symlink(entry.target, destination) // never replaces a file
		} else {
			err = publishStagedFile(root, staged, destination)
		}
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		taken = true
	}
	if destination != entry.Path {
		fmt.Fprintf(os.Stderr, "\nReceiving '%s' as '%s'\n", entry.Path, path.Base(destination))
	}
	return nil
}

// publishStagedFile is PublishNew for a file staged in another folder. Without
// hard links, PublishNew needs the staged file beside its destination.
func publishStagedFile(root *receivefs.Root, staged, destination string) error {
	err := root.PublishNew(staged, destination)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	folder := path.Dir(destination)
	if supported, probeErr := root.CanPublishNew(folder); supported || probeErr != nil {
		return errors.Join(err, probeErr)
	}
	file, beside, err := root.CreateTemp(folder, ".croc-extract-", 0o600)
	if err != nil {
		return err
	}
	if err = file.Close(); err == nil {
		err = root.Rename(staged, beside)
	}
	if err != nil {
		return errors.Join(err, root.Remove(beside))
	}
	if err = root.PublishNew(beside, destination); err != nil {
		// Move it back for another name, or for the staging cleanup.
		return errors.Join(err, root.Rename(beside, staged))
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(buffer)
	if err == nil {
		if ctxErr := r.ctx.Err(); ctxErr != nil {
			return n, ctxErr
		}
	}
	return n, err
}

// HashFile returns the hash of a file or, in case of a symlink, the
// SHA256 hash of its target. Takes an argument to specify the algorithm to use.
func HashFile(fname string, algorithm string, showProgress ...bool) (hash256 []byte, err error) {
	doShowProgress := false
	if len(showProgress) > 0 {
		doShowProgress = showProgress[0]
	}
	var fstats os.FileInfo
	fstats, err = os.Lstat(fname)
	if err != nil {
		return nil, err
	}
	if fstats.Mode()&os.ModeSymlink != 0 {
		var target string
		target, err = os.Readlink(fname)
		if err != nil {
			return nil, err
		}
		return []byte(SHA256(target)), nil
	}
	doShowProgress = shouldShowHashProgress(doShowProgress, fstats.Size())
	switch algorithm {
	case "imohash":
		return IMOHashFile(fname)
	case "imohash-v2":
		return imoHashV2File(fname)
	case "md5":
		return MD5HashFile(fname, doShowProgress)
	case "xxhash":
		return XXHashFile(fname, doShowProgress)
	case "highway":
		return HighwayHashFile(fname, doShowProgress)
	}
	err = fmt.Errorf("unspecified algorithm")
	return
}

// HighwayHashFile returns highwayhash of a file
func HighwayHashFile(fname string, doShowProgress bool) (hashHighway []byte, err error) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()
	key, err := hex.DecodeString("1553c5383fb0b86578c3310da665b4f6e0521acf22eb58a99532ffed02a6b115")
	if err != nil {
		return
	}
	h, err := highwayhash.New(key)
	if err != nil {
		err = fmt.Errorf("could not create highwayhash: %s", err.Error())
		return
	}
	if doShowProgress {
		stat, _ := f.Stat()
		bar := newFileProgress("Hashing", fname, stat.Size())
		defer clearUnfinishedProgress(bar)
		if _, err = io.Copy(io.MultiWriter(h, bar), f); err != nil {
			return
		}
	} else {
		if _, err = io.Copy(h, f); err != nil {
			return
		}
	}

	hashHighway = h.Sum(nil)
	return
}

// MD5HashFile returns MD5 hash
func MD5HashFile(fname string, doShowProgress bool) (hash256 []byte, err error) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()

	h := md5.New()
	if doShowProgress {
		stat, _ := f.Stat()
		bar := newFileProgress("Hashing", fname, stat.Size())
		defer clearUnfinishedProgress(bar)
		if _, err = io.Copy(io.MultiWriter(h, bar), f); err != nil {
			return
		}
	} else {
		if _, err = io.Copy(h, f); err != nil {
			return
		}
	}

	hash256 = h.Sum(nil)
	return
}

var imofull = imohash.NewCustom(0, 0)
var imopartial = imohash.NewCustom(16*16*8*1024, 128*1024)

// IMOHashFile returns imohash
func IMOHashFile(fname string) (hash []byte, err error) {
	b, err := imopartial.SumFile(fname)
	hash = b[:]
	return
}

// imoHashV2File returns croc's versioned multi-point progressive digest.
func imoHashV2File(fname string) ([]byte, error) {
	f, err := os.Open(fname)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return imoHashV2Reader(io.NewSectionReader(f, 0, info.Size()), nil)
}

// IMOHashFileFull returns imohash of full file
func IMOHashFileFull(fname string) (hash []byte, err error) {
	b, err := imofull.SumFile(fname)
	hash = b[:]
	return
}

// XXHashFile returns the xxhash of a file
func XXHashFile(fname string, doShowProgress bool) (hash256 []byte, err error) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()

	h := xxhash.New()
	if doShowProgress {
		stat, _ := f.Stat()
		bar := newFileProgress("Hashing", fname, stat.Size())
		defer clearUnfinishedProgress(bar)
		if _, err = io.Copy(io.MultiWriter(h, bar), f); err != nil {
			return
		}
	} else {
		if _, err = io.Copy(h, f); err != nil {
			return
		}
	}

	hash256 = h.Sum(nil)
	return
}

// SHA256 returns sha256 sum
func SHA256(s string) string {
	sha := sha256.New()
	sha.Write([]byte(s))
	return hex.EncodeToString(sha.Sum(nil))
}

// PublicIP returns public ip address
func PublicIP() (ip string, err error) {
	return PublicIPContext(context.Background())
}

// PublicIPContext returns the public IPv4 address while allowing the caller to
// cancel the lookup.
func PublicIPContext(ctx context.Context) (ip string, err error) {
	// ask ipv4.icanhazip.com for the public ip
	// by making http request
	// if the request fails, return nothing
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://ipv4.icanhazip.com", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	// read the body of the response
	// and return the ip address
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	ip = strings.TrimSpace(buf.String())

	return
}

// LocalIP returns local ip address
func LocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		log.Error(err)
		return ""
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)

	return localAddr.IP.String()
}

// GenerateRandomPin returns a randomly generated pin with set length
func GenerateRandomPin() string {
	var s strings.Builder
	// rand.Int returns a value in [0, max), so max is 10 to cover 0-9.
	max := big.NewInt(10)
	for range NbPinNumbers {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		s.WriteString(fmt.Sprintf("%d", v))
	}
	return s.String()
}

// GetRandomName returns a random three-word croc code.
//
// It retains its historical signature for callers outside croc. New code that
// needs to handle a random-source failure should call codephrase.Generate.
func GetRandomName() string {
	name, err := codephrase.Generate()
	if err != nil {
		panic(err)
	}
	return name
}

// ByteCountDecimal converts bytes to human readable byte string
func ByteCountDecimal(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	value := float64(b) / float64(div)
	// %.1f rounds a value just below the next unit up to 1024.0
	if fmt.Sprintf("%.1f", value) == "1024.0" && exp < len("kMGTPE")-1 {
		value /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", value, "kMGTPE"[exp])
}

// MissingChunks returns the positions of missing chunks.
// If file doesn't exist, it returns an empty chunk list (all chunks).
// If the file size is not the same as requested, it returns an empty chunk list (all chunks).
func MissingChunks(fname string, fsize int64, chunkSize int) (chunkRanges []int64) {
	f, err := os.Open(fname)
	if err != nil {
		return
	}
	defer f.Close()
	return MissingChunksFile(f, fsize, chunkSize)
}

// MissingChunksFile is MissingChunks for a file the caller already opened. It
// reads from offset 0 without moving f's offset and leaves f open.
func MissingChunksFile(f *os.File, fsize int64, chunkSize int) (chunkRanges []int64) {
	chunkRanges, _ = InspectMissingChunksFile(f, fsize, chunkSize, nil)
	return chunkRanges
}

// InspectMissingChunksFile also reports each block to inspect, when provided.
// The block's buffer is reused after inspect returns.
func InspectMissingChunksFile(f *os.File, fsize int64, chunkSize int, inspect func(offset int64, block []byte) error) (chunkRanges []int64, err error) {
	fname := f.Name()
	fstat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fstat.Size() != fsize {
		return nil, fmt.Errorf("%s changed size while checking missing chunks", fname)
	}
	r := io.NewSectionReader(f, 0, fsize)

	// Show progress bar for large files (> 10MB)
	var bar *progressbar.ProgressBar
	showProgress := fsize > 10*1024*1024
	if showProgress {
		bar = newFileProgress("Checking", fname, fsize)
		defer clearUnfinishedProgress(bar)
	}

	buffer := make([]byte, chunkSize)
	var currentLocation int64
	var runStart, runCount int64
	flushRun := func() {
		if runCount == 0 {
			return
		}
		if len(chunkRanges) == 0 {
			chunkRanges = append(chunkRanges, int64(chunkSize))
		}
		chunkRanges = append(chunkRanges, runStart, runCount)
		runCount = 0
	}
	for currentLocation < fsize {
		bytesread, readErr := io.ReadFull(r, buffer)
		if readErr != nil && readErr != io.ErrUnexpectedEOF && readErr != io.EOF {
			return nil, readErr
		}
		if bytesread == 0 {
			break
		}
		if inspect != nil {
			if err := inspect(currentLocation, buffer[:bytesread]); err != nil {
				return nil, err
			}
		}
		if allZero(buffer[:bytesread]) {
			if runCount == 0 {
				runStart = currentLocation
			}
			runCount++
		} else {
			flushRun()
		}
		currentLocation += int64(bytesread)
		if showProgress && bar != nil {
			bar.Add(bytesread)
		}
		if readErr != nil {
			break
		}
	}
	if inspect != nil && currentLocation != fsize {
		return nil, io.ErrUnexpectedEOF
	}
	flushRun()
	if showProgress && bar != nil {
		bar.Finish()
	}
	return chunkRanges, nil
}

func allZero(data []byte) bool {
	for _, b := range data {
		if b != 0 {
			return false
		}
	}
	return true
}

// ChunkRangesCount returns the number of chunks represented by ranges. An
// empty range list means the whole file, matching the transfer protocol.
func ChunkRangesCount(chunkRanges []int64, fileSize, defaultChunkSize int64) int {
	if fileSize <= 0 || defaultChunkSize <= 0 {
		return 0
	}
	if len(chunkRanges) == 0 {
		return int((fileSize + defaultChunkSize - 1) / defaultChunkSize)
	}
	var count int64
	for i := 2; i < len(chunkRanges); i += 2 {
		if chunkRanges[i] > 0 {
			count += chunkRanges[i]
		}
	}
	return int(count)
}

// ChunkRangesBytes returns the exact number of file bytes represented by
// ranges, including a possibly-short final chunk.
func ChunkRangesBytes(chunkRanges []int64, fileSize, defaultChunkSize int64) int64 {
	if fileSize <= 0 {
		return 0
	}
	if len(chunkRanges) == 0 {
		return fileSize
	}
	chunkSize := chunkRanges[0]
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}
	var total int64
	for i := 1; i+1 < len(chunkRanges); i += 2 {
		start, count := chunkRanges[i], chunkRanges[i+1]
		if start < 0 || start >= fileSize || count <= 0 {
			continue
		}
		end := min(start+count*chunkSize, fileSize)
		if end > start {
			total += end - start
		}
	}
	return total
}

// ChunkRangesContain reports whether the chunk at position is requested.
// An empty range list requests every chunk.
func ChunkRangesContain(chunkRanges []int64, position int64) bool {
	if len(chunkRanges) == 0 {
		return true
	}
	chunkSize := chunkRanges[0]
	if chunkSize <= 0 {
		return false
	}
	pairs := (len(chunkRanges) - 1) / 2
	low, high := 0, pairs
	for low < high {
		mid := low + (high-low)/2
		if chunkRanges[1+mid*2] <= position {
			low = mid + 1
		} else {
			high = mid
		}
	}
	if low == 0 {
		return false
	}
	index := 1 + (low-1)*2
	start, count := chunkRanges[index], chunkRanges[index+1]
	return count > 0 && position < start+count*chunkSize
}

// ChunkRangesToChunks converts chunk ranges to list
func ChunkRangesToChunks(chunkRanges []int64) (chunks []int64) {
	if len(chunkRanges) == 0 {
		return
	}
	chunkSize := chunkRanges[0]
	count := 0
	for i := 2; i < len(chunkRanges); i += 2 {
		if chunkRanges[i] > 0 {
			count += int(chunkRanges[i])
		}
	}
	chunks = make([]int64, 0, count)
	for i := 1; i+1 < len(chunkRanges); i += 2 {
		for j := int64(0); j < (chunkRanges[i+1]); j++ {
			chunks = append(chunks, chunkRanges[i]+j*chunkSize)
		}
	}
	return
}

// GetLocalIPs returns all local ips
func GetLocalIPs() (ips []string, err error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		if ip := LocalIP(); ip != "" {
			return []string{ip}, nil
		}
		return
	}
	return localIPsFromAddrs(addrs), nil
}

func localIPsFromAddrs(addrs []net.Addr) (ips []string) {
	for _, address := range addrs {
		// Return every routable interface address. IPv6 link-local addresses are
		// discovered through multicast instead because dialing them also requires
		// the receiver's local interface zone.
		if ipnet, ok := address.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			if ipnet.IP.To4() != nil || (ipnet.IP.To16() != nil && !ipnet.IP.IsLinkLocalUnicast()) {
				ips = append(ips, ipnet.IP.String())
			}
		}
	}
	return
}

func RandomFileName() (fname string, err error) {
	f, err := os.CreateTemp(".", "croc-stdin-")
	if err != nil {
		return
	}
	fname = filepath.Base(f.Name())
	_ = f.Close()
	return
}

func FindOpenPorts(host string, portNumStart, numPorts int) (openPorts []int) {
	openPorts = []int{}
	for port := portNumStart; port-portNumStart < 200; port++ {
		timeout := 100 * time.Millisecond
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), timeout)
		if conn != nil {
			conn.Close()
		} else if err != nil {
			openPorts = append(openPorts, port)
		}
		if len(openPorts) >= numPorts {
			return
		}
	}
	return
}

// IsLocalIP reports whether the host is a loopback, private, or link-local IP literal.
func IsLocalIP(address string) bool {
	ip := literalIP(address)
	return isLocalUnicast(ip) || ip.IsLinkLocalMulticast()
}

// IsLocalUnicastIP excludes multicast destinations from relay connection probes.
func IsLocalUnicastIP(address string) bool { return isLocalUnicast(literalIP(address)) }

func isLocalUnicast(ip netip.Addr) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func literalIP(address string) netip.Addr {
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	ip, _ := netip.ParseAddr(address)
	return ip
}

// ZipDirectory writes the contents of source into a zip at destination.
// It skips ignored absolute paths and case-insensitive substring matches.
func ZipDirectory(destination string, source string, ignoredPaths map[string]bool, exclusions []string) (err error) {
	return ZipDirectoryContext(context.Background(), destination, source, ignoredPaths, exclusions)
}

// ZipDirectoryContext is ZipDirectory with cancellation support.
func ZipDirectoryContext(ctx context.Context, destination string, source string, ignoredPaths map[string]bool, exclusions []string) (err error) {
	return ZipDirectoryWithExactExclusionsContext(ctx, destination, source, ignoredPaths, exclusions, nil)
}

// ZipDirectoryWithExactExclusions is ZipDirectory with support for exact
// paths relative to source. Legacy exclusions remain case-insensitive
// substring matches.
func ZipDirectoryWithExactExclusions(destination string, source string, ignoredPaths map[string]bool, exclusions, exactExclusions []string) (err error) {
	return ZipDirectoryWithExactExclusionsContext(context.Background(), destination, source, ignoredPaths, exclusions, exactExclusions)
}

// ZipDirectoryWithExactExclusionsContext is
// ZipDirectoryWithExactExclusions with cancellation support. A canceled or
// otherwise failed operation removes the incomplete destination archive.
func ZipDirectoryWithExactExclusionsContext(ctx context.Context, destination string, source string, ignoredPaths map[string]bool, exclusions, exactExclusions []string) (err error) {
	filter := NewFileFilter(exclusions, exactExclusions)
	if len(ignoredPaths) > 0 {
		filter.Ignore = func(abs string, _ bool) (bool, error) { return ignoredPaths[abs], nil }
	}
	return ZipDirectoryFiltered(ctx, destination, source, filter)
}

// ZipDirectoryFiltered writes a selected directory using the same walk as a
// regular transfer. On error, the incomplete archive is removed.
func ZipDirectoryFiltered(ctx context.Context, destination, source string, filter FileFilter) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if _, err = os.Stat(destination); err == nil {
		log.Errorf("%s file already exists!\n", destination)
		return fmt.Errorf("file already exists: %s", destination)
	}

	// Check if source directory exists
	if _, err := os.Stat(source); os.IsNotExist(err) {
		log.Errorf("Source directory does not exist: %s", source)
		return fmt.Errorf("source directory does not exist: %s", source)
	}

	sourceAbs, err := filepath.Abs(source)
	if err != nil {
		return fmt.Errorf("failed to resolve source path: %w", err)
	}
	if resolvedSourceAbs, resolveErr := filepath.EvalSymlinks(sourceAbs); resolveErr == nil {
		sourceAbs = resolvedSourceAbs
	}
	destinationAbs, err := filepath.Abs(destination)
	if err != nil {
		return fmt.Errorf("failed to resolve zip destination path: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Zipping %s to %s\n", source, destination)
	file, err := os.Create(destination)
	if err != nil {
		log.Error(err)
		return fmt.Errorf("failed to create zip file: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(destination)
		}
	}()
	if resolvedDestinationAbs, resolveErr := filepath.EvalSymlinks(destinationAbs); resolveErr == nil {
		destinationAbs = resolvedDestinationAbs
	}
	skipDestination := pathWithin(sourceAbs, destinationAbs)
	writer := zip.NewWriter(file)
	defer func() { err = errors.Join(err, writer.Close(), file.Close()) }()
	// no compression because croc does its compression on the fly
	writer.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.NoCompression)
	})
	skippedSymlinks := 0

	// Get base name for zip structure
	baseName := strings.TrimSuffix(filepath.Base(destination), ".zip")

	// Record only the headers actually written, after exclusions, link
	// filtering and space conversion. Check the same manifest as extraction.
	var entries []receivefs.Entry
	createHeader := func(header *zip.FileHeader, kind receivefs.Kind) (io.Writer, error) {
		out, err := writer.CreateHeader(header)
		if err == nil {
			entries = append(entries, receivefs.Entry{Path: header.Name, Kind: kind})
		}
		return out, err
	}
	addDirectory := func(name string, info os.FileInfo) error {
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = name + "/"
		header.Method = zip.Store
		header.Modified = info.ModTime()
		if _, err = createHeader(header, receivefs.KindDirectory); err != nil {
			return fmt.Errorf("write directory header %q: %w", name, err)
		}
		fmt.Fprintf(os.Stderr, "\r\033[2K\rAdding %s", header.Name)
		return nil
	}

	rootInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	if rootInfo.IsDir() {
		if err = addDirectory(receivefs.PlainSpaces(baseName), rootInfo); err != nil {
			return err
		}
	}

	err = filter.Walk(ctx, source, baseName, func(path, zipPath string, info os.FileInfo) error {
		if zipPath == baseName { // already wrote the root header
			return nil
		}
		if skipDestination && info.Mode()&os.ModeSymlink == 0 {
			resolved := path
			if realPath, resolveErr := filepath.EvalSymlinks(path); resolveErr == nil {
				resolved = realPath
			}
			if resolved == destinationAbs {
				return nil
			}
		}
		zipPath = receivefs.PlainSpaces(zipPath) // --exclude matches the name on disk

		if info.IsDir() {
			return addDirectory(zipPath, info)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return fmt.Errorf("read symlink %q: %w", path, err)
			}
			if _, err = receivefs.NormalizeSymlinkTarget(filepath.ToSlash(filepath.Dir(zipPath)), target); err != nil {
				if !errors.Is(err, receivefs.ErrAbsoluteSymlinkTarget) {
					return fmt.Errorf("symlink %q: %w", path, err)
				}
				WarnSkippedSymlink(ctx, path, target)
				skippedSymlinks++
				return nil
			}
			header, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			header.Name, header.Method = zipPath, zip.Store
			entry, err := createHeader(header, receivefs.KindSymlink)
			if err != nil {
				return fmt.Errorf("write symlink header %q: %w", zipPath, err)
			}
			if _, err = io.WriteString(entry, target); err != nil {
				return fmt.Errorf("write symlink target %q: %w", zipPath, err)
			}
			return nil
		}

		if IsSpecialFile(info.Mode()) {
			WarnSkippedSpecialFile(ctx, path)
			return nil
		}

		if info.Mode().IsRegular() {
			f1, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f1.Close()

			// Create file header with modified time
			header, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			header.Name = zipPath
			header.Method = zip.Deflate

			w1, err := createHeader(header, receivefs.KindFile)
			if err != nil {
				return fmt.Errorf("write file header %q: %w", zipPath, err)
			}

			if _, copyErr := io.Copy(w1, &contextReader{ctx: ctx, reader: f1}); copyErr != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				return fmt.Errorf("add file %q: %w", zipPath, copyErr)
			}

			fmt.Fprintf(os.Stderr, "\r\033[2K")
			fmt.Fprintf(os.Stderr, "\rAdding %s", zipPath)
		}
		return nil
	})

	if err != nil {
		log.Error(err)
		return fmt.Errorf("error during directory walk: %w", err)
	}
	fmt.Fprintf(os.Stderr, "\n")
	if err = receivefs.ValidateEntriesInPlace(ctx, entries); err != nil {
		return fmt.Errorf("invalid file path in zip entry: %w", err)
	}
	ReportSkippedSymlinks(ctx, skippedSymlinks)
	return nil
}

// NormalizeRelativePath converts a path to a portable, clean relative-path
// representation suitable for exact comparisons.
func NormalizeRelativePath(p string) string {
	p = filepath.ToSlash(filepath.Clean(p))
	p = strings.TrimPrefix(p, "./")
	return p
}

func pathWithin(parent string, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// RejectSymlinkPath rejects existing symlinks in target and its path
// components below root. This prevents writes through a pre-existing symlink
// from escaping the intended destination directory.
func RejectSymlinkPath(root, target string) error {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("failed to resolve destination root: %w", err)
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("failed to resolve destination path: %w", err)
	}

	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return fmt.Errorf("failed to resolve destination path: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("destination path escapes root: '%s'", target)
	}
	if rel == "." {
		return nil
	}

	current := rootAbs
	for component := range strings.SplitSeq(rel, string(os.PathSeparator)) {
		current = filepath.Join(current, component)
		info, statErr := os.Lstat(current)
		if os.IsNotExist(statErr) {
			return nil
		}
		if statErr != nil {
			return fmt.Errorf("failed to inspect destination path '%s': %w", current, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to open symlink destination path component: '%s'", current)
		}
	}
	return nil
}

// ErrUnzipSizeLimit indicates that a zip archive would extract beyond the
// configured output-size limit.
var ErrUnzipSizeLimit = errors.New("zip extraction size limit exceeded")

// UnzipDirectory extracts source into destination. By default, extraction is
// limited to the archive's on-disk size. Croc-created zip archives use deflate
// without compression, so their extracted contents fit within this limit.
func UnzipDirectory(destination string, source string) error {
	return UnzipDirectoryContext(context.Background(), destination, source)
}

// UnzipDirectoryContext is UnzipDirectory with cancellation support.
func UnzipDirectoryContext(ctx context.Context, destination string, source string) error {
	archiveFile, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("failed to open zip file: %w", err)
	}
	defer archiveFile.Close()
	archiveInfo, err := archiveFile.Stat()
	if err != nil {
		return fmt.Errorf("failed to inspect zip file: %w", err)
	}
	return unzipDirectoryFromReaderWithLimit(ctx, destination, nil, archiveFile, archiveInfo.Size(), archiveInfo.Size())
}

// UnzipDirectoryWithLimit extracts source into destination while allowing at
// most maxExtractedBytes bytes of regular-file output and symlink payloads.
func UnzipDirectoryWithLimit(destination string, source string, maxExtractedBytes int64) error {
	return UnzipDirectoryWithLimitContext(context.Background(), destination, source, maxExtractedBytes)
}

// UnzipDirectoryWithLimitContext is UnzipDirectoryWithLimit with cancellation
// support.
func UnzipDirectoryWithLimitContext(ctx context.Context, destination string, source string, maxExtractedBytes int64) error {
	if maxExtractedBytes <= 0 {
		return fmt.Errorf("maximum extracted size must be positive: %d", maxExtractedBytes)
	}
	archiveFile, err := os.Open(source)
	if err != nil {
		log.Error(err)
		return fmt.Errorf("failed to open zip file: %w", err)
	}
	defer archiveFile.Close()
	archiveInfo, err := archiveFile.Stat()
	if err != nil {
		return fmt.Errorf("failed to inspect zip file: %w", err)
	}
	return unzipDirectoryFromReaderWithLimit(ctx, destination, nil, archiveFile, archiveInfo.Size(), maxExtractedBytes)
}

// UnzipDirectoryFromFileAtRootWithLimit extracts through the caller's already
// opened receive root, so a renamed or replaced working-directory path cannot
// switch the extraction destination after the transfer began.
func UnzipDirectoryFromFileAtRootWithLimit(root *receivefs.Root, source *os.File, maxExtractedBytes int64) error {
	return UnzipDirectoryFromFileAtRootWithLimitContext(context.Background(), root, source, maxExtractedBytes)
}

// UnzipDirectoryFromFileAtRootWithLimitContext is
// UnzipDirectoryFromFileAtRootWithLimit with cancellation support.
func UnzipDirectoryFromFileAtRootWithLimitContext(ctx context.Context, root *receivefs.Root, source *os.File, maxExtractedBytes int64) error {
	if root == nil {
		return errors.New("zip receive root is required")
	}
	if maxExtractedBytes <= 0 {
		return fmt.Errorf("maximum extracted size must be positive: %d", maxExtractedBytes)
	}
	archiveInfo, err := source.Stat()
	if err != nil {
		return fmt.Errorf("failed to inspect zip file: %w", err)
	}
	return unzipDirectoryFromReaderWithLimit(ctx, "", root, source, archiveInfo.Size(), maxExtractedBytes)
}

func unzipDirectoryFromReaderWithLimit(
	ctx context.Context,
	destination string,
	receiveRoot *receivefs.Root,
	source io.ReaderAt,
	sourceSize int64,
	maxExtractedBytes int64,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	archive, err := zip.NewReader(source, sourceSize)
	if err != nil {
		return fmt.Errorf("failed to open zip file: %w", err)
	}

	normalized, err := validateZipEntriesContext(ctx, archive.File, maxExtractedBytes)
	if err != nil {
		return err
	}

	root := receiveRoot
	if root == nil {
		if err = os.MkdirAll(destination, 0o755); err != nil {
			return fmt.Errorf("create zip destination: %w", err)
		}
		root, err = receivefs.OpenRoot(destination)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	renameExisting, _ := ctx.Value(renameExistingKey{}).(bool)
	for _, entry := range normalized {
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.skipReason != nil {
			continue
		}
		checked := entry.Path
		if entry.Kind == receivefs.KindSymlink || renameExisting && entry.Kind == receivefs.KindFile {
			// A link replaces what is at its own path and doesn't write through it.
			// A renamed file leaves what is there alone.
			checked = path.Dir(checked)
		}
		if err = root.RejectSymlinkPath(checked); err != nil {
			return fmt.Errorf("symlink destination path component in zip entry %q: %w", entry.Path, err)
		}
	}
	staging, err := root.CreateTempDir(".", ".croc-extract-")
	if err != nil {
		return fmt.Errorf("create zip staging directory: %w", err)
	}
	defer root.RemoveAll(staging)
	// Mirror all explicit and implicit directories before creating links. On
	// Windows os.Root.Symlink infers directory links from the target's type, so
	// an empty directory target must exist even if it occurs later in the ZIP.
	for _, entry := range normalized {
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.skipReason != nil {
			continue
		}
		dir := path.Dir(entry.Path)
		if entry.Kind == receivefs.KindDirectory {
			dir = entry.Path
		}
		if err = root.MkdirAll(path.Join(staging, dir), 0o700); err != nil {
			return fmt.Errorf("create staging directory for zip entry %q: %w", entry.Path, err)
		}
	}

	modTimes := make(map[string]time.Time)
	remainingExtractedBytes := maxExtractedBytes
	skippedSymlinks := 0
	for _, entry := range normalized {
		remainingExtractedBytes -= entry.targetBytes
		if entry.skipReason != nil {
			WarnSkippedSymlink(ctx, entry.Path, entry.target)
			skippedSymlinks++
		}
	}
	ReportSkippedSymlinks(ctx, skippedSymlinks)
	selected := make([]bool, len(archive.File))

	for i, f := range archive.File {
		if err = ctx.Err(); err != nil {
			return err
		}
		filePath := normalized[i].Path
		if normalized[i].skipReason != nil {
			continue
		}
		fmt.Fprintf(os.Stderr, "\r\033[2K")
		fmt.Fprintf(os.Stderr, "\rUnzipping file %s", filePath)

		// Store modification time for this entry (BOTH files and directories)
		modifiedTime := f.Modified
		if modifiedTime.IsZero() {
			modifiedTime = f.FileHeader.Modified
		}
		if !modifiedTime.IsZero() {
			modTimes[filePath] = modifiedTime
		}

		if normalized[i].Kind == receivefs.KindDirectory {
			selected[i] = true
			continue
		}

		if _, statErr := root.Lstat(filePath); statErr == nil && !renameExisting {
			var overwrite bool
			var inputErr error
			if ask, ok := ctx.Value(overwritePromptKey{}).(func(context.Context, string) (bool, error)); ok {
				overwrite, inputErr = ask(ctx, filePath)
			} else {
				var choice string
				choice, inputErr = GetInputContext(ctx, fmt.Sprintf("\nOverwrite '%s'? (y/N) ", filePath))
				overwrite = IsAffirmative(choice)
			}
			if inputErr != nil {
				return inputErr
			}
			if !overwrite {
				fmt.Fprintf(os.Stderr, "Skipping '%s'\n", filePath)
				continue
			}
		} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("inspect zip destination %q: %w", filePath, statErr)
		}
		selected[i] = true

		stagedPath := path.Join(staging, filePath)
		if err = root.MkdirAll(path.Dir(stagedPath), 0o700); err != nil {
			return fmt.Errorf("create staging directory for zip entry %q: %w", f.Name, err)
		}
		if normalized[i].Kind == receivefs.KindSymlink {
			if err = root.Symlink(normalized[i].target, stagedPath); err != nil {
				return fmt.Errorf("create symlink for zip entry %q: %w", f.Name, err)
			}
			continue
		}
		fileInArchive, err := f.Open()
		if err != nil {
			return fmt.Errorf("open zip entry %q: %w", f.Name, err)
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o600
		}
		dstFile, err := root.OpenFile(stagedPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			fileInArchive.Close()
			return fmt.Errorf("create staging file for zip entry %q: %w", f.Name, err)
		}

		_, copyErr := copyWithExtractedSizeLimit(dstFile, &contextReader{ctx: ctx, reader: fileInArchive}, &remainingExtractedBytes)
		archiveCloseErr := fileInArchive.Close()
		if copyErr == nil {
			copyErr = dstFile.Sync()
		}
		destinationCloseErr := dstFile.Close()
		if copyErr != nil {
			return fmt.Errorf("failed to extract zip entry %q: %w", f.Name, copyErr)
		}
		if archiveCloseErr != nil {
			return fmt.Errorf("failed to close zip entry %q: %w", f.Name, archiveCloseErr)
		}
		if destinationCloseErr != nil {
			return fmt.Errorf("failed to close extracted file for zip entry %q: %w", f.Name, destinationCloseErr)
		}
		if modTime, ok := modTimes[filePath]; ok {
			if err = root.Chtimes(stagedPath, modTime, modTime); err != nil {
				return fmt.Errorf("set staged modification time for zip entry %q: %w", f.Name, err)
			}
		}
	}

	// Commit directories before files, always through the opened root.
	for i, entry := range normalized {
		if err = ctx.Err(); err != nil {
			return err
		}
		if selected[i] && entry.Kind == receivefs.KindDirectory {
			if err = root.MkdirAll(entry.Path, 0o755); err != nil {
				return fmt.Errorf("commit zip directory %q: %w", entry.Path, err)
			}
		}
	}
	reserved := make(ReservedNames)
	if renameExisting {
		for i, entry := range normalized {
			if !selected[i] {
				continue
			}
			reserved.Reserve(entry.Path)
			// Windows picks a link's type from its target, so an implicit
			// directory must exist before a link to it is published.
			if err = root.MkdirAll(path.Dir(entry.Path), 0o755); err != nil {
				return fmt.Errorf("commit parent for zip entry %q: %w", entry.Path, err)
			}
		}
	}
	for i, entry := range normalized {
		if err = ctx.Err(); err != nil {
			return err
		}
		if !selected[i] || entry.Kind == receivefs.KindDirectory {
			continue
		}
		if err = root.MkdirAll(path.Dir(entry.Path), 0o755); err != nil {
			return fmt.Errorf("commit parent for zip entry %q: %w", entry.Path, err)
		}
		staged := path.Join(staging, entry.Path)
		if renameExisting {
			err = publishZipMember(root, staged, entry, reserved)
		} else {
			err = root.Rename(staged, entry.Path)
		}
		if err != nil {
			return fmt.Errorf("commit zip entry %q: %w", entry.Path, err)
		}
	}
	for i, entry := range normalized {
		if err = ctx.Err(); err != nil {
			return err
		}
		if !selected[i] || entry.Kind != receivefs.KindDirectory {
			continue
		}
		if modTime, ok := modTimes[entry.Path]; ok {
			if err = root.Chtimes(entry.Path, modTime, modTime); err != nil {
				return fmt.Errorf("set modification time for zip directory %q: %w", entry.Path, err)
			}
		}
	}

	fmt.Fprintf(os.Stderr, "\n")
	return nil
}

func validateZipEntries(files []*zip.File, maxExtractedBytes int64) ([]zipReceiveEntry, error) {
	return validateZipEntriesContext(context.Background(), files, maxExtractedBytes)
}

func validateZipEntriesContext(ctx context.Context, files []*zip.File, maxExtractedBytes int64) ([]zipReceiveEntry, error) {
	if maxExtractedBytes <= 0 {
		return nil, fmt.Errorf("maximum extracted size must be positive: %d", maxExtractedBytes)
	}
	entries := make([]receivefs.Entry, len(files))
	remainingDeclaredBytes := uint64(maxExtractedBytes)
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		kind := receivefs.KindFile
		if f.Mode().Type() == os.ModeDir {
			kind = receivefs.KindDirectory
		} else if f.Mode().Type() == os.ModeSymlink {
			kind = receivefs.KindSymlink
		} else if !f.Mode().IsRegular() {
			return nil, fmt.Errorf("unsupported zip entry type for %q", f.Name)
		}
		entries[i] = receivefs.Entry{Path: f.Name, Kind: kind}

		if kind != receivefs.KindDirectory {
			if f.UncompressedSize64 > remainingDeclaredBytes {
				return nil, fmt.Errorf(
					"zip entry %q declares %d extracted bytes with %d bytes remaining: %w",
					f.Name,
					f.UncompressedSize64,
					remainingDeclaredBytes,
					ErrUnzipSizeLimit,
				)
			}
			remainingDeclaredBytes -= f.UncompressedSize64
		}
	}
	if err := receivefs.ValidateEntriesInPlace(ctx, entries); err != nil {
		return nil, fmt.Errorf("invalid file path in zip entry: %w", err)
	}
	return planZipSymlinks(ctx, files, entries, maxExtractedBytes)
}

func copyWithExtractedSizeLimit(destination io.Writer, source io.Reader, remainingBytes *int64) (int64, error) {
	limitedSource := &io.LimitedReader{R: source, N: *remainingBytes}
	written, err := io.Copy(destination, limitedSource)
	*remainingBytes -= written
	if err != nil {
		return written, err
	}
	if limitedSource.N != 0 {
		return written, nil
	}

	var probe [1]byte
	probeBytes, probeErr := io.ReadFull(source, probe[:])
	if probeBytes > 0 {
		return written, ErrUnzipSizeLimit
	}
	if probeErr != nil && !errors.Is(probeErr, io.EOF) && !errors.Is(probeErr, io.ErrUnexpectedEOF) {
		return written, probeErr
	}
	return written, nil
}

func resolveUnzipPath(destination string, entryName string) (string, error) {
	if !filepath.IsLocal(entryName) {
		return "", fmt.Errorf("path escapes destination")
	}

	destinationAbs, err := filepath.Abs(destination)
	if err != nil {
		return "", fmt.Errorf("failed to resolve destination: %w", err)
	}
	destinationAbs = filepath.Clean(destinationAbs)

	filePath := filepath.Clean(filepath.Join(destinationAbs, entryName))
	relativePath, err := filepath.Rel(destinationAbs, filePath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve path %q: %w", entryName, err)
	}
	if relativePath == ".." || strings.HasPrefix(relativePath, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes destination")
	}

	return filePath, nil
}

// ValidFileName checks if a filename is valid
// by making sure it has no invisible characters
func ValidFileName(fname string) (err error) {
	// make sure it doesn't contain unicode or invisible characters
	for _, r := range fname {
		if !unicode.IsGraphic(r) {
			err = fmt.Errorf("non-graphical unicode: %x U+%d in '%x'", string(r), r, fname)
			return
		}
		if !unicode.IsPrint(r) {
			err = fmt.Errorf("non-printable unicode: %x U+%d in '%x'", string(r), r, fname)
			return
		}
	}
	// make sure basename does not include path separators
	_, basename := filepath.Split(fname)
	if strings.Contains(basename, string(os.PathSeparator)) {
		err = fmt.Errorf("basename cannot contain path separators: '%s'", basename)
		return
	}
	// make sure the filename is not an absolute path
	if filepath.IsAbs(fname) {
		err = fmt.Errorf("filename cannot be an absolute path: '%s'", fname)
		return
	}
	if !filepath.IsLocal(fname) {
		err = fmt.Errorf("filename must be a local path: '%s'", fname)
		return
	}
	return
}

var markedFiles = struct {
	sync.Mutex
	paths []string
}{}

func MarkFileForRemoval(fname string) {
	// Cleanup is only for temporary files croc creates in its working directory.
	// Keep the list in memory so a received file cannot replace it and choose
	// arbitrary paths for deletion.
	if !filepath.IsLocal(fname) {
		log.Debugf("refusing to mark non-local path for removal: %q", fname)
		return
	}
	fname, err := filepath.Abs(fname)
	if err != nil {
		log.Debug(err)
		return
	}

	markedFiles.Lock()
	markedFiles.paths = append(markedFiles.paths, fname)
	markedFiles.Unlock()
}

func RemoveMarkedFiles() (err error) {
	markedFiles.Lock()
	paths := markedFiles.paths
	markedFiles.paths = nil
	markedFiles.Unlock()

	for _, fname := range paths {
		removeErr := os.Remove(fname)
		if removeErr == nil {
			log.Tracef("Removed %s", fname)
		} else if !os.IsNotExist(removeErr) {
			err = errors.Join(err, removeErr)
		}
	}
	return
}
