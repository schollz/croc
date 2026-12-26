package croc

import (
	"bytes"
	"cmp"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/denisbrodbeck/machineid"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/pake/v3"
	"github.com/schollz/peerdiscovery"
	"github.com/schollz/progressbar/v3"
	"github.com/skip2/go-qrcode"
	"golang.org/x/time/rate"

	"github.com/schollz/croc/v11/src/bundle"
	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/compress"
	"github.com/schollz/croc/v11/src/crypt"
	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/schollz/croc/v11/src/redact"
	"github.com/schollz/croc/v11/src/tailcattransport"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/schollz/croc/v11/src/utils"
)

var (
	ipRequest            = []byte("ips?")
	handshakeRequest     = []byte("handshake")
	errLocalProbeExpired = errors.New("local probe exceeded discovery budget")
)

const defaultAlternateSenderRouteTimeout = 10 * time.Second

func encryptLocalProbePayload(key, plaintext []byte) ([]byte, error) {
	if len(key) == 0 {
		return nil, errors.New("local probe channel is not authenticated")
	}
	return crypt.Encrypt(plaintext, key)
}

func decryptLocalProbePayload(key, ciphertext []byte) ([]byte, error) {
	if len(key) == 0 {
		return nil, errors.New("local probe channel is not authenticated")
	}
	return crypt.Decrypt(ciphertext, key)
}

const (
	ReconnectVersion                   = 1
	maxReconnectAttempts               = 10
	reconnectCandidateHandshakeTimeout = 2 * time.Second
	maxDecompressedChunkSize           = models.TCP_BUFFER_SIZE/2 + 8
)

func init() {
	log.SetLevel("debug")
	log.SetOutput(termui.LoggerOutput(os.Stdout))
}

// Debug toggles debug mode
func Debug(debug bool) {
	if debug {
		log.SetLevel("debug")
	} else {
		log.SetLevel("warn")
	}
}

// Options specifies user specific options
type Options struct {
	IsSender      bool
	SharedSecret  string
	RoomName      string
	Debug         bool
	RelayAddress  string
	RelayAddress6 string
	PublicRelay   bool
	// RelayCandidates is receiver-only compatibility lookup for unhinted codes.
	RelayCandidates   []string `json:"-"`
	RelayPorts        []string
	RelayPassword     string
	WebOrigin         string `json:"-"`
	Stdout            bool
	NoPrompt          bool
	NoMultiplexing    bool
	DisableLocal      bool
	OnlyLocal         bool
	IgnoreStdin       bool
	Ask               bool
	Confirm           bool
	SendingText       bool
	NoCompress        bool
	IP                string `json:"-"` // Sender address for this receive only.
	Overwrite         bool
	Rename            bool
	Curve             string
	PAKE              pakekey.Mode `json:",omitempty"`
	HashAlgorithm     string
	ThrottleUpload    string
	ZipFolder         bool
	TestFlag          bool
	GitIgnore         bool
	MulticastAddress  string
	ShowQrCode        bool
	Exclude           []string
	ExcludeFile       []string
	Quiet             bool
	DisableClipboard  bool
	ExtendedClipboard bool
	NoUpdateCheck     bool
	Transport         TransportMode `json:",omitempty"`

	// OutDir is the folder a receive writes into; empty means the working
	// directory. Receive opens it once and resolves every receive read and
	// write against that handle, so it never changes the process working
	// directory and a folder later moved into its place is not used.
	OutDir string `json:"-"`

	// VerifySAS asks a human to compare this session's two words. Required
	// whenever either peer enables Confirm. Missing callbacks and errors refuse;
	// callbacks must return when ctx ends. File consent cannot approve SAS.
	VerifySAS func(ctx context.Context, challenge SASChallenge) (bool, error) `json:"-"`

	// Prompt, when set, answers croc's yes/no questions instead of reading
	// stdin. It runs on a croc goroutine and must return when ctx ends. An
	// error other than ctx's counts as no.
	Prompt func(ctx context.Context, q Question) (bool, error) `json:"-"`
}

// TransportMode controls how a sender selects the file-data connection after
// the PAKE-authenticated control channel is established. Receivers must use
// TransportAuto and follow the sender's negotiated selection.
type TransportMode string

const (
	TransportAuto  TransportMode = "auto"
	TransportDERP  TransportMode = "derp"
	TransportRelay TransportMode = "relay"
)

// ParseTransportMode validates and normalizes a transport name. An empty value
// is the API-compatible spelling of the default auto mode.
func ParseTransportMode(value string) (TransportMode, error) {
	mode := TransportMode(strings.ToLower(strings.TrimSpace(value)))
	if mode == "" {
		mode = TransportAuto
	}
	switch mode {
	case TransportAuto, TransportDERP, TransportRelay:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid transport %q (choose auto, derp, or relay)", value)
	}
}

func resolveTransportMode(mode TransportMode, tailcatAvailable bool) (effective TransportMode, downgraded bool) {
	if mode == TransportDERP && !tailcatAvailable {
		return TransportRelay, true
	}
	return mode, false
}

// ResolveTransportMode validates a transport name and resolves it against the
// capabilities compiled into this binary. Relay-only builds downgrade strict
// Tailcat requests to the croc relay and report that choice to the caller.
func ResolveTransportMode(value string) (effective TransportMode, downgraded bool, err error) {
	mode, err := ParseTransportMode(value)
	if err != nil {
		return "", false, err
	}
	effective, downgraded = resolveTransportMode(mode, tailcattransport.Available())
	return effective, downgraded, nil
}

type SimpleMessage struct {
	Bytes   []byte
	Bytes2  []byte
	Kind    string
	Version int
	Curve   string
}

// Client holds the state of the croc transfer
type Client struct {
	receiveChoices                  map[int]bool
	warnedSymlinks                  map[symlinkIdentity]struct{}
	warningOutput                   io.Writer
	receiveDestinations             map[receiveIdentity]receiveDestination
	bundles                         bundleClientState
	Options                         Options
	Pake                            *pake.Pake
	Key                             []byte
	ExternalIP, ExternalIPConnected string
	startup                         startupTiming

	// steps involved in forming relationship
	lifecycleMu               sync.RWMutex
	Step1ChannelSecured       bool
	Step2FileInfoTransferred  bool
	Step3RecipientRequestFile bool
	Step4FileTransferred      bool
	Step5CloseChannels        bool
	SuccessfulTransfer        bool

	// send / receive information of all files
	FilesToTransfer           []FileInfo
	EmptyFoldersToTransfer    []FileInfo
	TotalNumberOfContents     int
	TotalNumberFolders        int
	FilesToTransferCurrentNum int
	FilesHasFinished          map[int]struct{}
	TotalFilesIgnored         int

	// send / receive information of current file
	CurrentFile            *os.File
	CurrentFileChunkRanges []int64
	CurrentFileChunkCount  int
	CurrentFileIsClosed    bool
	LastFolder             string

	TotalSent              int64
	TotalChunksTransferred int
	limiter                *rate.Limiter
	dataAEAD               cipher.AEAD

	// tcp connections
	connectionsMu              sync.RWMutex
	conn                       []*comm.Comm
	baseRoomName               string
	pakePassphrase             string
	pakeInitiator              []byte
	pakeResponder              []byte
	pakeCurve                  string
	pakeKeys                   pakekey.Keys
	pakeConfirmationPending    bool
	activePAKE                 pakekey.Mode
	pakeUpgradeBinding         string
	pakeUpgradeRequested       bool
	pqInitiator                *pakekey.PQInitiator
	pqResponder                *pakekey.PQResponder
	peerSAS                    bool
	sasVerified                bool
	sasPending                 bool
	nextReconnectRoom          string
	relayControlAddress        string
	relayCapability            string
	relayControlPeerToPeer     bool
	reconnectRelayAddresses    []string
	reconnectRelayMu           sync.Mutex
	reconnectVersion           int
	peerReconnectVersion       int
	peerPerFileCompression     bool
	peerInlineMetadata         bool
	peerProgressiveHash        bool
	peerChunkedFileInfo        bool
	peerStagedTransport        bool
	peerImplicitTailcatReady   bool
	incomingFileManifest       *incomingFileManifest
	tailcat                    tailcatClientState
	transportSelectionReceived bool
	selectedDataTransport      atomic.Int32
	senderRouteReady           chan struct{}
	filesReady                 chan struct{}
	filesReadyErr              error
	filesReadyOnce             sync.Once
	senderRouteReadyOnce       sync.Once
	externalIPReady            chan struct{}
	externalIPReadyOnce        sync.Once
	transferStarted            atomic.Bool
	// localRelayPort is the control port of the ephemeral local relay started by
	// setupLocalRelay(). It is captured before any goroutines that might
	// overwrite c.Options.RelayPorts are launched.
	localRelayPort string

	barMu              sync.RWMutex
	bar                *progressbar.ProgressBar
	progressDisplay    *transferProgressDisplay
	longestFilename    int
	firstSend          bool
	receiveStatusWidth int

	mutex                    *sync.Mutex
	receiveMutex             *sync.Mutex
	receiveRootMu            sync.Mutex
	receiveRoot              *receivefs.Root
	fread                    *os.File
	numfinished              int
	quit                     chan bool
	finishedNum              int
	numberOfTransferredFiles int
	numberOfUnchangedFiles   int
	preparedHashAlgorithm    string
	sourceSnapshots          []os.FileInfo
	remainingPreparationOnce sync.Once
	preparationErr           atomic.Value
	exactHashMu              sync.Mutex
	exactHashPending         int
	exactHashLocal           []byte
	exactHashResults         map[int]bool
	senderDataMu             sync.Mutex
	senderChunkQueue         *requestedChunkQueue
	senderDataAttempt        *transferAttemptState
	senderDataFile           *os.File
	senderDataWorkers        map[*comm.Comm]struct{}
	senderWorkerSequence     int
	relayStandbyMu           sync.Mutex
	relayStandbyReady        bool
	stagedRelayDelayOverride time.Duration
	stagedSelectionOverride  time.Duration
	senderRouteWaitOverride  time.Duration
	localIPLookup            func() ([]string, error)
	relayDataOpen            func(*transferAttemptState, []int, bool) error

	// ctx.go for graceful shutdown
	*stop
}

// Chunk contains information about the
// needed bytes
type Chunk struct {
	Bytes    []byte `json:"b,omitempty"`
	Location int64  `json:"l,omitempty"`
}

// FileInfo registers the information about the file
type FileInfo struct {
	Name         string      `json:"n,omitempty"`
	FolderRemote string      `json:"fr,omitempty"`
	FolderSource string      `json:"fs,omitempty"`
	Hash         []byte      `json:"h,omitempty"`
	Size         int64       `json:"s,omitempty"`
	ModTime      time.Time   `json:"m,omitzero"`
	IsCompressed bool        `json:"c"`
	IsEncrypted  bool        `json:"e,omitempty"`
	Symlink      string      `json:"sy,omitempty"`
	Mode         os.FileMode `json:"md,omitempty"`
	TempFile     bool        `json:"tf,omitempty"`
	IsIgnored    bool        `json:"ig,omitempty"`
	Prepared     bool        `json:"p,omitempty"`

	// declined is set on the receiver when the user refuses to overwrite
	// or resume the file, so nothing was written for it.
	declined bool
	// skipReason is receiver-local; manifest indexes remain unchanged.
	skipReason error

	// Receiver-local state for the current manifest. Only a matching offer
	// can inherit a destination from a previous attempt.
	offeredName     string
	written         bool
	completedBefore bool
}

// RemoteFileRequest requests specific bytes
type RemoteFileRequest struct {
	CurrentFileChunkRanges    []int64
	FilesToTransferCurrentNum int
	MachineID                 string
	ExternalIP                string `json:",omitempty"`
	ReconnectVersion          int
	Features                  []string `json:",omitempty"`
}

// SenderInfo lists the files to be transferred
type SenderInfo struct {
	BundleLimits           *bundle.Limits `json:",omitempty"`
	FilesToTransfer        []FileInfo
	EmptyFoldersToTransfer []FileInfo
	TotalNumberFolders     int
	MachineID              string
	ExternalIP             string `json:",omitempty"`
	Ask                    bool
	SendingText            bool
	NoCompress             bool
	HashAlgorithm          string
	ReconnectVersion       int
	NextReconnectRoom      string
	Features               []string `json:",omitempty"`
}

const (
	perFileCompressionFeature   = "per-file-compression-v1"
	inlinePeerMetadataFeature   = "inline-peer-metadata-v1"
	progressiveFileHashFeature  = "progressive-file-hash-v1"
	stagedTransportFeature      = "staged-transport-v1"
	implicitTailcatReadyFeature = "implicit-tailcat-ready-v1"
	selectedTransportUnset      = 0
	selectedTransportRelay      = 2
	localProbeResponseTimeout   = 500 * time.Millisecond
	localProbeReadTimeout       = 5 * time.Second
	// Keep in sync with web/src/protocol/types.ts maxTextTransferBytes.
	maxTextTransferBytes = 1 << 20
)

// ErrRelayConnection marks a failure to establish a relay control or data
// connection. Callers may use it to invalidate cached relay selections without
// treating peer or transfer failures as relay availability failures.
var (
	ErrRelayConnection = errors.New("relay connection failed")
	// ErrDERPConnection is the compatibility sentinel for failures in the
	// Tailcat-backed data path selected by --transport derp.
	ErrDERPConnection = errors.New("DERP connection failed")
)

func supportsFeature(features []string, wanted string) bool {
	return slices.Contains(features, wanted)
}

// New establishes a new connection for transferring files between two instances.
func New(ops Options) (*Client, error) {
	return newClient(ops, defaultTailcatDataTransport())
}

func newClient(ops Options, transport tailcatDataTransport) (c *Client, err error) {
	defer func() { err = redact.Error(err, ops.SharedSecret) }()
	c = new(Client)
	c.warningOutput = os.Stderr
	c.startup.start()
	c.resetExactHashes()
	if transport == nil {
		transport = defaultTailcatDataTransport()
	}
	c.tailcat.transport = transport
	c.FilesHasFinished = make(map[int]struct{})

	// setup basic info
	c.Options = ops
	c.Options.PAKE, err = pakekey.ParseMode(string(ops.PAKE))
	if err != nil {
		return nil, err
	}
	c.Options.Transport, err = ParseTransportMode(string(c.Options.Transport))
	if err != nil {
		return nil, err
	}
	c.Options.Transport, _ = resolveTransportMode(c.Options.Transport, c.dataTransport().Available())
	if !c.Options.IsSender && c.Options.Transport != TransportAuto {
		return nil, errors.New("transport selection is sender-only")
	}
	Debug(c.Options.Debug)
	if c.Options.Transport != TransportAuto && c.Options.OnlyLocal {
		return nil, errors.New("--transport cannot be combined with --local unless it is auto")
	}
	if c.Options.Transport == TransportDERP {
		if c.Options.ShowQrCode {
			return nil, errors.New("--transport derp cannot be combined with --qrcode")
		}
	}

	// redirect stderr to null if quiet mode is enabled
	if c.Options.Quiet {
		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err == nil {
			os.Stderr = devNull
		}
	}

	codeComponents, err := codephrase.Parse(c.Options.SharedSecret)
	if err != nil {
		return
	}
	c.Options.RoomName = codeComponents.RoomName
	c.pakePassphrase = codeComponents.PAKEPassphrase
	c.baseRoomName = c.Options.RoomName
	c.reconnectVersion = ReconnectVersion

	c.conn = make([]*comm.Comm, 16)
	c.filesReady = make(chan struct{})

	// initialize throttler
	if c.Options.ThrottleUpload != "" && c.Options.IsSender {
		var uploadLimit int64
		uploadLimit, err = parseUploadLimit(c.Options.ThrottleUpload)
		if err != nil {
			return nil, err
		}
		minBurstSize := max(int(uploadLimit), models.TCP_BUFFER_SIZE)
		c.limiter = rate.NewLimiter(rate.Limit(uploadLimit), minBurstSize)
		log.Debugf("Throttling Upload to %#v", c.limiter.Limit())
	}

	// initialize SPAKE2 for the recipient; PQ gets a fresh nonce per attempt.
	if !c.Options.IsSender && c.Options.PAKE != pakekey.ModePQ {
		c.Pake, err = pakekey.Init(
			[]byte(c.pakePassphrase),
			0,
			c.Options.Curve,
			pakekey.PurposeTransfer,
			c.Options.RoomName,
		)
	}
	if err != nil {
		return
	}

	c.mutex = &sync.Mutex{}
	c.receiveMutex = &sync.Mutex{}
	c.senderRouteReady = make(chan struct{})
	c.externalIPReady = make(chan struct{})
	c.stop = newStop(context.Background())
	return
}

func (c *Client) redactError(err error) error {
	return redact.Error(
		err,
		c.Options.SharedSecret,
		c.pakePassphrase,
		c.baseRoomName,
		c.Options.RoomName,
		c.nextReconnectRoom,
	)
}

type transferDisconnectError struct {
	err error
}

func (e transferDisconnectError) Error() string {
	return fmt.Sprintf("transfer disconnected: %v", e.err)
}

func (e transferDisconnectError) Unwrap() error {
	return e.err
}

type pakeHandshakeError struct {
	err error
}

type incompatiblePakeVersionError struct {
	got int
}

type tailcatProtocolError struct {
	err error
}

func (e tailcatProtocolError) Error() string { return e.err.Error() }
func (e tailcatProtocolError) Unwrap() error { return e.err }

func (e incompatiblePakeVersionError) Error() string {
	return fmt.Sprintf(
		"peer uses unsupported PAKE protocol version %d; upgrade both croc clients",
		e.got,
	)
}

func (e pakeHandshakeError) Error() string {
	return fmt.Sprintf("pake not successful: %v", e.err)
}

func (e pakeHandshakeError) Unwrap() error {
	return e.err
}

type transferAttemptState struct {
	sas            sasAttemptState
	sasDecisions   chan sasDecision
	bundles        bundleAttemptState
	ctx            context.Context
	cancel         context.CancelCauseFunc
	bundleReceived chan *bundleReceiveUnit
	dataMu         sync.Mutex
	dataClosed     bool
	dataWorkers    sync.WaitGroup
	errc           chan error
	control        *comm.Comm
	once           sync.Once
	tailcat        tailcatAttemptState
}

func (a *transferAttemptState) report(err error) {
	if err == nil {
		return
	}
	a.once.Do(func() {
		if a.cancel != nil {
			a.cancel(err)
		}
		select {
		case a.errc <- err:
		default:
		}
		if a.control != nil {
			a.control.Close()
		}
	})
}

func generateReconnectRoom() (string, error) {
	room := make([]byte, 32)
	if _, err := rand.Read(room); err != nil {
		return "", err
	}
	return hex.EncodeToString(room), nil
}

func reconnectBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		return 0
	}
	delay := 100 * time.Millisecond
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= 5*time.Second {
			return 5 * time.Second
		}
	}
	return delay
}

func isTransferDisconnectError(err error) bool {
	if _, ok := errors.AsType[bundleCleanupError](err); ok {
		return false
	}
	var disconnect transferDisconnectError
	return err != nil && errors.As(err, &disconnect)
}

func normalizeRelayAddress(address string) string {
	if address == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		// No port, e.g. "relay.example", "2001:db8::1" or "[2001:db8::1]".
		// Drop the brackets of a bare IPv6 literal so JoinHostPort does not
		// wrap it in a second pair.
		host = address
		if len(host) > 2 && host[0] == '[' && host[len(host)-1] == ']' {
			host = host[1 : len(host)-1]
		}
	}
	if port == "" {
		port = models.DEFAULT_PORT
	}
	return net.JoinHostPort(host, port)
}

func (c *Client) rememberReconnectRelayAddress(address string) {
	address = normalizeRelayAddress(address)
	if address == "" {
		return
	}
	c.reconnectRelayMu.Lock()
	defer c.reconnectRelayMu.Unlock()
	if slices.Contains(c.reconnectRelayAddresses, address) {
		return
	}
	c.reconnectRelayAddresses = append(c.reconnectRelayAddresses, address)
}

func (c *Client) setRelayControlRoute(address, capability string, peerToPeer bool) {
	address = normalizeRelayAddress(address)
	if address == "" {
		return
	}
	c.reconnectRelayMu.Lock()
	defer c.reconnectRelayMu.Unlock()
	c.relayControlAddress = address
	c.relayCapability = capability
	c.relayControlPeerToPeer = peerToPeer
	c.Options.RelayAddress = address
	reconnectRelayAddresses := []string{address}
	for _, existing := range c.reconnectRelayAddresses {
		if existing != address {
			reconnectRelayAddresses = append(reconnectRelayAddresses, existing)
		}
	}
	c.reconnectRelayAddresses = reconnectRelayAddresses
}

func (c *Client) reconnectRelayCandidates() []string {
	c.reconnectRelayMu.Lock()
	defer c.reconnectRelayMu.Unlock()
	var candidates []string
	if c.relayControlAddress != "" {
		candidates = append(candidates, c.relayControlAddress)
	}
	for _, address := range c.reconnectRelayAddresses {
		seen := slices.Contains(candidates, address)
		if !seen {
			candidates = append(candidates, address)
		}
	}
	return candidates
}

func (c *Client) currentRelayControlRoute() (address, capability string) {
	c.reconnectRelayMu.Lock()
	defer c.reconnectRelayMu.Unlock()
	return c.relayControlAddress, c.relayCapability
}

func (c *Client) relayControlRouteIsPeerToPeer(address string) bool {
	address = normalizeRelayAddress(address)
	c.reconnectRelayMu.Lock()
	defer c.reconnectRelayMu.Unlock()
	return address != "" && address == c.relayControlAddress && c.relayControlPeerToPeer
}

func (c *Client) activeTransferStarted() bool {
	return c.transferStarted.Load()
}

func (c *Client) markTransferStarted() {
	c.transferStarted.Store(true)
}

func (c *Client) markSenderRouteReady() {
	c.senderRouteReadyOnce.Do(func() {
		close(c.senderRouteReady)
	})
}

func (c *Client) markExternalIPReady() {
	if c.externalIPReady == nil {
		return
	}
	c.externalIPReadyOnce.Do(func() {
		close(c.externalIPReady)
	})
}

func (c *Client) waitForExternalIP() {
	if c.externalIPReady != nil {
		<-c.externalIPReady
	}
}

func (c *Client) canRetryTransfer(err error, attempt int) bool {
	if err == nil || c.lifecycleSnapshot().Successful || c.sasPending {
		return false
	}
	if attempt >= maxReconnectAttempts {
		return false
	}
	if c.peerReconnectVersion < ReconnectVersion || c.reconnectVersion < ReconnectVersion {
		return false
	}
	if c.nextReconnectRoom == "" {
		return false
	}
	if ctxErr := c.ctxErr(); ctxErr != nil {
		return false
	}
	return isTransferDisconnectError(err)
}

func (c *Client) closeAttempt() {
	for _, conn := range c.connectionsSnapshot() {
		if conn != nil {
			conn.Close()
		}
	}
	c.closeTailcatBundle()
	c.receiveMutex.Lock()
	if c.CurrentFile != nil && !c.CurrentFileIsClosed {
		if err := c.CurrentFile.Close(); err != nil {
			log.Tracef("closing current receive file: %v", err)
		}
		c.CurrentFileIsClosed = true
	}
	c.receiveMutex.Unlock()
	c.senderDataMu.Lock()
	sendFile := c.senderDataFile
	c.senderDataMu.Unlock()
	if sendFile != nil {
		if err := sendFile.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			log.Tracef("closing current send file: %v", err)
		}
	}
}

func (c *Client) resetForReconnectAttempt(attempt int) error {
	log.Debugf("resetting transfer state for reconnect attempt %d", attempt)
	if c.nextReconnectRoom == "" {
		return transferDisconnectError{err: fmt.Errorf("missing reconnect room")}
	}
	c.Options.RoomName = c.nextReconnectRoom
	c.resetLifecycle()
	c.Key = nil
	c.dataAEAD = nil
	c.clearPQHandshake()
	c.activePAKE = ""
	c.pakeUpgradeBinding = ""
	c.pakeUpgradeRequested = false
	c.pakeInitiator = nil
	c.pakeResponder = nil
	c.pakeCurve = ""
	c.pakeKeys = pakekey.Keys{}
	c.pakeConfirmationPending = false
	c.peerSAS = false
	c.sasVerified = false
	c.sasPending = false
	c.peerPerFileCompression = false
	c.peerInlineMetadata = false
	c.peerProgressiveHash = false
	c.peerChunkedFileInfo = false
	c.peerStagedTransport = false
	c.peerImplicitTailcatReady = false
	c.resetExactHashes()
	c.bundles = bundleClientState{}
	c.receiveChoices = nil
	c.clearIncomingFileManifest()
	c.tailcat.peerCapable = false
	c.tailcat.peerRequired = false
	c.tailcat.offerReceived = false
	c.transportSelectionReceived = false
	c.selectedDataTransport.Store(selectedTransportUnset)
	c.relayStandbyMu.Lock()
	c.relayStandbyReady = false
	c.relayStandbyMu.Unlock()
	c.tailcat.terminal.Store(false)
	c.CurrentFileChunkRanges = nil
	c.CurrentFileChunkCount = 0
	c.TotalSent = 0
	c.TotalChunksTransferred = 0
	c.numfinished = 0
	if !c.Options.IsSender && c.Options.PAKE != pakekey.ModePQ {
		pakeInstance, err := pakekey.Init(
			[]byte(c.pakePassphrase),
			0,
			c.Options.Curve,
			pakekey.PurposeTransfer,
			c.Options.RoomName,
		)
		if err != nil {
			return err
		}
		c.Pake = pakeInstance
	}
	return nil
}

func (c *Client) transferWithReconnect(connectAttempt func(attempt int) error) error {
	defer c.clearIncomingFileManifest()
	var lastErr error
	var lastDisconnectErr error
	for attempt := 0; attempt <= maxReconnectAttempts; attempt++ {
		if attempt > 0 {
			delay := reconnectBackoff(attempt)
			log.Debugf("reconnect attempt %d after %s", attempt, delay)
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-c.stop.ctx.Done():
				timer.Stop()
				return c.stop.ctx.Err()
			}
			if err := c.resetForReconnectAttempt(attempt); err != nil {
				return err
			}
		}
		if err := connectAttempt(attempt); err != nil {
			if attempt > 0 && lastDisconnectErr != nil {
				return fmt.Errorf("%w (reconnect attempt %d failed: %v)", lastDisconnectErr, attempt, err)
			}
			lastErr = err
		} else {
			lastErr = c.transfer()
		}
		if lastErr == nil {
			return nil
		}
		log.Debugf("transfer attempt %d failed: %v", attempt, c.redactError(lastErr))
		if attempt >= maxReconnectAttempts && isTransferDisconnectError(lastErr) {
			return fmt.Errorf("transfer disconnected after %d reconnect attempts: %w", maxReconnectAttempts, lastErr)
		}
		if !c.canRetryTransfer(lastErr, attempt) {
			return lastErr
		}
		role := "Receiver"
		if c.Options.IsSender {
			role = "Sender"
		}
		output, colorEnabled := termui.Output(os.Stderr)
		fmt.Fprintf(output, "\n%s detected a transfer interruption. %s\n", role, termui.Warning("Retrying securely...", colorEnabled))
		lastDisconnectErr = lastErr
		c.closeAttempt()
	}
	return fmt.Errorf("transfer disconnected after %d reconnect attempts: %w", maxReconnectAttempts, lastErr)
}

// TransferOptions for sending
type TransferOptions struct {
	PathToFiles      []string
	KeepPathInRemote bool
}

// helper function checking for an empty folder
func isEmptyFolder(folderPath string) (bool, error) {
	f, err := os.Open(folderPath)
	if err != nil {
		return false, err
	}
	return isEmptyDir(f), nil
}

// isEmptyDir reports whether the open directory f has no entries, and closes it.
func isEmptyDir(f *os.File) bool {
	defer f.Close()
	_, err := f.Readdirnames(1)
	return err == io.EOF
}

func normalizeReceiveFolder(folder string) (string, error) {
	// receivefs.Normalize centrally rejects sensitive path components.
	cleanFolder, err := receivefs.Normalize(folder, true)
	if err != nil {
		return "", fmt.Errorf("filename must be a local path: %w", err)
	}
	return cleanFolder, nil
}

func normalizeReceiveFilePath(folder, name string) (string, string, error) {
	cleanFolder, err := normalizeReceiveFolder(folder)
	if err != nil {
		return "", "", err
	}
	cleanName, err := receivefs.Normalize(name, false)
	if err != nil || cleanName != path.Base(cleanName) {
		if err == nil {
			err = receivefs.ErrUnsafePath
		}
		return "", "", fmt.Errorf("filename must be a local path: %w", err)
	}
	destination := path.Clean(path.Join(cleanFolder, cleanName))
	if _, err = receivefs.Normalize(destination, false); err != nil {
		return "", "", fmt.Errorf("filename must be a local path: %w", err)
	}
	return cleanFolder, destination, nil
}

func validateReceiveSymlinkTarget(folder, target string) error {
	if _, err := receivefs.NormalizeSymlinkTarget(folder, target); err != nil {
		return fmt.Errorf("symlink target must stay inside the receive directory: %w", err)
	}
	return nil
}

func validateReceiveMetadata(files []FileInfo, emptyFolders []FileInfo) ([]FileInfo, []FileInfo, error) {
	normalizedFiles := make([]FileInfo, len(files))
	normalizedEmptyFolders := make([]FileInfo, len(emptyFolders))
	entries := make([]receivefs.Entry, 0, len(files)+len(emptyFolders))

	for i, fi := range files {
		fi.skipReason = nil
		cleanFolder, destination, err := normalizeReceiveFilePath(fi.FolderRemote, fi.Name)
		if err != nil {
			return nil, nil, err
		}
		kind := receivefs.KindFile
		if fi.Symlink != "" || fi.Mode&os.ModeSymlink != 0 {
			if err := validateReceiveSymlinkTarget(cleanFolder, fi.Symlink); err != nil {
				if !errors.Is(err, receivefs.ErrAbsoluteSymlinkTarget) {
					return nil, nil, fmt.Errorf("symlink %q: %w", destination, err)
				}
				fi.skipReason = receivefs.ErrAbsoluteSymlinkTarget
			}
			kind = receivefs.KindSymlink
		}
		entries = append(entries, receivefs.Entry{Path: destination, Kind: kind})
		normalizedFiles[i] = fi
		normalizedFiles[i].FolderRemote = cleanFolder
		normalizedFiles[i].Name = path.Base(strings.ReplaceAll(fi.Name, "\\", "/"))
	}

	for i, fi := range emptyFolders {
		cleanFolder, err := normalizeReceiveFolder(fi.FolderRemote)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, receivefs.Entry{Path: cleanFolder, Kind: receivefs.KindDirectory})
		normalizedEmptyFolders[i] = fi
		normalizedEmptyFolders[i].FolderRemote = cleanFolder
	}
	if _, err := receivefs.ValidateEntries(entries); err != nil {
		return nil, nil, fmt.Errorf("duplicate destination path: %w", err)
	}

	return normalizedFiles, normalizedEmptyFolders, nil
}

func validateSendingTextOffer(sendingText bool, files, emptyFolders []FileInfo, totalNumberFolders int) error {
	if !sendingText {
		return nil
	}
	if len(files) != 1 || len(emptyFolders) != 0 || totalNumberFolders != 0 {
		return errors.New("a text transfer must contain exactly one text payload")
	}
	file := files[0]
	if file.Size <= 0 || file.Size > maxTextTransferBytes {
		return fmt.Errorf("text transfer size must be between 1 byte and 1 MiB: %d", file.Size)
	}
	if file.TempFile {
		return errors.New("a text transfer cannot be an extractable archive")
	}
	if file.Symlink != "" {
		return errors.New("a text transfer cannot be a symlink")
	}
	if file.FolderRemote != "." || !strings.HasPrefix(file.Name, "croc-stdin-") {
		return errors.New("a text transfer must use a croc-stdin- filename in the receive root")
	}
	return nil
}

func (c *Client) receiveFilesystem() (*receivefs.Root, error) {
	c.receiveRootMu.Lock()
	defer c.receiveRootMu.Unlock()
	if c.receiveRoot != nil {
		return c.receiveRoot, nil
	}
	root, err := receivefs.OpenRoot(cmp.Or(c.Options.OutDir, "."))
	if err != nil {
		return nil, err
	}
	c.receiveRoot = root
	return root, nil
}

func (c *Client) closeReceiveFilesystem() {
	c.receiveRootMu.Lock()
	defer c.receiveRootMu.Unlock()
	if c.receiveRoot != nil {
		_ = c.receiveRoot.Close()
		c.receiveRoot = nil
	}
}

type gitIgnorePattern struct {
	negate, dirOnly bool
	segs            []string
}

func parseGitIgnorePattern(line string) (gitIgnorePattern, bool) {
	line = strings.TrimRight(line, "\r")
	if line == "" || line[0] == '#' {
		return gitIgnorePattern{}, false
	}
	// Strip unescaped trailing ASCII spaces per gitignore(5).
	for len(line) > 0 && line[len(line)-1] == ' ' {
		bs := 0
		for i := len(line) - 2; i >= 0 && line[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		line = line[:len(line)-1]
	}
	var p gitIgnorePattern
	line, p.negate = strings.CutPrefix(line, "!")
	line, p.dirOnly = strings.CutSuffix(line, "/")
	if line == "" {
		return gitIgnorePattern{}, false
	}
	if !strings.Contains(line, "/") {
		line = "**/" + line
	} else if line = strings.TrimPrefix(line, "/"); line == "" {
		return gitIgnorePattern{}, false
	}
	for seg := range strings.SplitSeq(line, "/") {
		if seg == "**" && len(p.segs) > 0 && p.segs[len(p.segs)-1] == "**" {
			continue
		}
		p.segs = append(p.segs, normalizeGitGlob(seg))
	}
	if len(p.segs) > 0 && p.segs[len(p.segs)-1] == "**" {
		// Trailing /** matches entries strictly inside the prefix, not the prefix itself.
		p.segs[len(p.segs)-1] = "*"
		p.segs = append(p.segs, "**")
	}
	return p, true
}

var posixCharClasses = map[string]string{
	"alnum":  "0-9A-Za-z",
	"alpha":  "A-Za-z",
	"blank":  " \t",
	"cntrl":  "\x00-\x1f\x7f",
	"digit":  "0-9",
	"graph":  "!-~",
	"lower":  "a-z",
	"print":  " -~",
	"punct":  "!-/:-@[-`{-~",
	"space":  "\t-\r ",
	"upper":  "A-Z",
	"xdigit": "0-9A-Fa-f",
}

// normalizeGitGlob translates gitignore character-class syntax ([!...], POSIX
// classes like [:digit:], leading ] or literal -) into path.Match syntax.
func normalizeGitGlob(s string) string {
	if !strings.ContainsRune(s, '[') {
		return s
	}
	rs, b := []rune(s), strings.Builder{}
	atom := func(i int, esc bool) int {
		if rs[i] == '\\' && i+1 < len(rs) {
			b.WriteByte('\\')
			i++
		} else if esc && (rs[i] == ']' || rs[i] == '-') {
			b.WriteByte('\\')
		}
		b.WriteRune(rs[i])
		return i
	}
	for i := 0; i < len(rs); i++ {
		if rs[i] != '[' {
			i = atom(i, false)
			continue
		}
		b.WriteByte('[')
		if i++; i < len(rs) && (rs[i] == '!' || rs[i] == '^') {
			b.WriteByte('^')
			i++
		}
		for first := true; i < len(rs); i++ {
			if !first && rs[i] == ']' {
				b.WriteByte(']')
				break
			}
			first = false
			if rs[i] == '[' && i+1 < len(rs) && rs[i+1] == ':' {
				end := -1
				for j := i + 2; j+1 < len(rs); j++ {
					if rs[j] == ':' && rs[j+1] == ']' {
						end = j
						break
					}
				}
				if end >= 0 {
					expanded, ok := posixCharClasses[string(rs[i+2:end])]
					if !ok {
						return "["
					}
					b.WriteString(expanded)
					i = end + 1
					continue
				}
			}
			i = atom(i, true)
			if i+2 < len(rs) && rs[i+1] == '-' && rs[i+2] != ']' {
				b.WriteByte('-')
				i = atom(i+2, true)
			}
		}
	}
	return b.String()
}

func matchSegments(pSegs, tSegs []string) bool {
	pi, ti, starP, starT := 0, 0, -1, 0
	for ti < len(tSegs) {
		if pi < len(pSegs) && pSegs[pi] == "**" {
			starP, starT = pi, ti
			pi++
			continue
		}
		if pi < len(pSegs) {
			if ok, _ := path.Match(pSegs[pi], tSegs[ti]); ok {
				pi++
				ti++
				continue
			}
		}
		if starP < 0 {
			return false
		}
		starT++
		ti, pi = starT, starP+1
	}
	for pi < len(pSegs) && pSegs[pi] == "**" {
		pi++
	}
	return pi == len(pSegs)
}

type gitIgnoreRule struct {
	dir      string
	patterns []gitIgnorePattern
}

func (r *gitIgnoreRule) apply(absPath string, isDir, ignored bool) bool {
	relPath, err := filepath.Rel(r.dir, absPath)
	if err != nil || relPath == "." || relPath == ".." || strings.HasPrefix(relPath, ".."+string(os.PathSeparator)) {
		return ignored
	}
	segs := strings.Split(filepath.ToSlash(relPath), "/")
	for _, p := range r.patterns {
		if (!p.dirOnly || isDir) && p.negate == ignored && matchSegments(p.segs, segs) {
			ignored = !p.negate
		}
	}
	return ignored
}

func gitRulesMatch(rules []*gitIgnoreRule, absPath string, isDir bool) bool {
	ignored := false
	for _, rule := range rules {
		ignored = rule.apply(absPath, isDir, ignored)
	}
	return ignored
}

type gitIgnoreCache struct {
	rules   map[string]*gitIgnoreRule
	gitDirs map[string]bool
}

func (c *gitIgnoreCache) ruleFor(dir string) (*gitIgnoreRule, error) {
	if rule, ok := c.rules[dir]; ok {
		return rule, nil
	}
	ignorePath := filepath.Join(dir, ".gitignore")
	var rule *gitIgnoreRule
	if info, err := os.Stat(ignorePath); err == nil && !info.IsDir() {
		data, err := os.ReadFile(ignorePath)
		if err != nil {
			return nil, err
		}
		var patterns []gitIgnorePattern
		for line := range strings.SplitSeq(string(data), "\n") {
			if p, ok := parseGitIgnorePattern(line); ok {
				patterns = append(patterns, p)
			}
		}
		if len(patterns) > 0 {
			rule = &gitIgnoreRule{dir: dir, patterns: patterns}
		}
	}
	c.rules[dir] = rule
	return rule, nil
}

func (c *gitIgnoreCache) hasGitMarker(dir string) bool {
	if has, ok := c.gitDirs[dir]; ok {
		return has
	}
	_, err := os.Stat(filepath.Join(dir, ".git"))
	c.gitDirs[dir] = err == nil
	return err == nil
}

// ancestorDirs returns directories strictly above abs (outermost first) up to
// the nearest enclosing .git root, or bounded to cwd outside any git repo.
func (c *gitIgnoreCache) ancestorDirs(abs, cwd string) []string {
	var dirs []string
	for cur := filepath.Dir(abs); cur != abs; cur = filepath.Dir(cur) {
		dirs = append(dirs, cur)
		if c.hasGitMarker(cur) {
			slices.Reverse(dirs)
			return dirs
		}
		if filepath.Dir(cur) == cur {
			break
		}
	}
	idx := slices.Index(dirs, cwd)
	if idx < 0 {
		return nil
	}
	dirs = dirs[:idx+1]
	slices.Reverse(dirs)
	return dirs
}

func (c *gitIgnoreCache) ancestorRules(abs, cwd string) ([]*gitIgnoreRule, bool, error) {
	var rules []*gitIgnoreRule
	for _, dir := range c.ancestorDirs(abs, cwd) {
		if len(rules) > 0 && gitRulesMatch(rules, dir, true) {
			return nil, true, nil
		}
		rule, err := c.ruleFor(dir)
		if err != nil {
			return nil, false, err
		}
		if rule != nil {
			rules = append(rules, rule)
		}
	}
	return rules, false, nil
}

func gitWalk(ctx context.Context, dir string, active []*gitIgnoreRule, cache *gitIgnoreCache, files map[string]bool) error {
	type frame struct {
		dir   string
		saved []*gitIgnoreRule
	}
	var frames []frame

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return err
		}
		for len(frames) > 0 && !isChild(frames[len(frames)-1].dir, path) {
			active = frames[len(frames)-1].saved
			frames = frames[:len(frames)-1]
		}
		if path != dir && gitRulesMatch(active, path, info.IsDir()) {
			files[path] = true
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.IsDir() {
			return nil
		}
		reset := path != dir && cache.hasGitMarker(path)
		rule, ruleErr := cache.ruleFor(path)
		if ruleErr != nil {
			return ruleErr
		}
		if reset || rule != nil {
			frames = append(frames, frame{dir: path, saved: active})
			if reset {
				active = nil
			}
			if rule != nil {
				active = append(active[:len(active):len(active)], rule)
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Errorf("filepath error")
	}
	return err
}

func isChild(parentPath, childPath string) bool {
	relPath, err := filepath.Rel(parentPath, childPath)
	if err != nil {
		return false
	}
	// Only "." or a component that is exactly ".." (optionally followed by more
	// path segments) means childPath is not under parentPath. A bare HasPrefix
	// on ".." wrongly rejects legitimate children whose name merely starts with
	// ".." (e.g. "..cache"), matching the pathWithin helper in utils.
	return relPath != ".." && !strings.HasPrefix(relPath, ".."+string(os.PathSeparator))
}

// This function retrieves the important file information
// for every file that will be transferred
func GetFilesInfo(fnames []string, zipfolder bool, ignoreGit bool, exclusions []string) (filesInfo []FileInfo, emptyFolders []FileInfo, totalNumberFolders int, err error) {
	return GetFilesInfoContext(context.Background(), fnames, zipfolder, ignoreGit, exclusions)
}

// GetFilesInfoContext is GetFilesInfo with cancellation support.
func GetFilesInfoContext(ctx context.Context, fnames []string, zipfolder bool, ignoreGit bool, exclusions []string) (filesInfo []FileInfo, emptyFolders []FileInfo, totalNumberFolders int, err error) {
	return GetFilesInfoWithExactExclusionsContext(ctx, fnames, zipfolder, ignoreGit, exclusions, nil)
}

// GetFilesInfoWithExactExclusions retrieves file information while applying
// both the legacy substring exclusions and exact relative-path exclusions.
func GetFilesInfoWithExactExclusions(fnames []string, zipfolder bool, ignoreGit bool, exclusions, exactExclusions []string) (filesInfo []FileInfo, emptyFolders []FileInfo, totalNumberFolders int, err error) {
	return GetFilesInfoWithExactExclusionsContext(context.Background(), fnames, zipfolder, ignoreGit, exclusions, exactExclusions)
}

// GetFilesInfoWithExactExclusionsContext retrieves file information while
// allowing a large directory walk or zip operation to be canceled.
func GetFilesInfoWithExactExclusionsContext(ctx context.Context, fnames []string, zipfolder bool, ignoreGit bool, exclusions, exactExclusions []string) (filesInfo []FileInfo, emptyFolders []FileInfo, totalNumberFolders int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err = ctx.Err(); err != nil {
		return
	}
	var paths []string
	for _, fname := range fnames {
		if err = ctx.Err(); err != nil {
			return
		}
		if !strings.Contains(fname, "*") {
			paths = append(paths, fname)
			continue
		}
		matches, globErr := filepath.Glob(fname)
		if globErr != nil {
			err = globErr
			return
		}
		paths = append(paths, matches...)
	}
	// An unmatched wildcard is fine if another argument supplied a path.
	if len(fnames) > 0 && len(paths) == 0 {
		err = fmt.Errorf("no files match %s", strings.Join(fnames, " "))
		return
	}

	ignoredPaths := make(map[string]bool)
	if ignoreGit {
		if err = ctx.Err(); err != nil {
			return
		}
		cache := gitIgnoreCache{rules: map[string]*gitIgnoreRule{}, gitDirs: map[string]bool{}}
		cwd, _ := os.Getwd()
		if cwd != "" {
			cwd = filepath.Clean(cwd)
		}
		for _, p := range paths {
			if err = ctx.Err(); err != nil {
				return
			}
			var abs string
			if abs, err = filepath.Abs(p); err != nil {
				return
			}
			info, statErr := os.Lstat(p)
			if statErr != nil {
				continue
			}
			isDir := info.IsDir()
			isRepoRoot := isDir && cache.hasGitMarker(abs)
			var ancestors []*gitIgnoreRule
			if !(isRepoRoot && abs == cwd) {
				var ancestorIgnored bool
				if ancestors, ancestorIgnored, err = cache.ancestorRules(abs, cwd); err != nil {
					return
				}
				if ancestorIgnored || gitRulesMatch(ancestors, abs, isDir) {
					ignoredPaths[abs] = true
					continue
				}
			}
			if isDir {
				if isRepoRoot {
					ancestors = nil
				}
				if err = gitWalk(ctx, abs, ancestors, &cache, ignoredPaths); err != nil {
					return
				}
			}
		}
	}
	for _, fpath := range paths {
		if err = ctx.Err(); err != nil {
			return
		}
		stat, errStat := os.Lstat(fpath)

		if errStat != nil {
			err = errStat
			return
		}

		absPath, errAbs := filepath.Abs(fpath)

		if errAbs != nil {
			err = errAbs
			return
		}
		if stat.IsDir() && zipfolder {
			if ignoredPaths[absPath] {
				continue
			}
			if fpath[len(fpath)-1:] != "/" {
				fpath += "/"
			}
			fpath = filepath.Dir(fpath)
			dest := zipArchiveName(absPath)
			err = utils.ZipDirectoryWithExactExclusionsContext(ctx, dest, fpath, ignoredPaths, exclusions, exactExclusions)
			if err != nil {
				return
			}
			utils.MarkFileForRemoval(dest)
			stat, errStat = os.Lstat(dest)
			if errStat != nil {
				err = errStat
				return
			}
			absPath, errAbs = filepath.Abs(dest)
			if errAbs != nil {
				err = errAbs
				return
			}

			fInfo := FileInfo{
				Name:         stat.Name(),
				FolderRemote: "./",
				FolderSource: filepath.Dir(absPath),
				Size:         stat.Size(),
				ModTime:      stat.ModTime(),
				Mode:         stat.Mode(),
				TempFile:     true,
				IsIgnored:    ignoredPaths[absPath],
			}
			if fInfo.IsIgnored {
				continue
			}
			filesInfo = append(filesInfo, fInfo)
			continue
		}

		if stat.IsDir() {
			err = filepath.Walk(absPath,
				func(pathName string, info os.FileInfo, err error) error {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return ctxErr
					}
					if err != nil {
						return err
					}
					relPath, relErr := filepath.Rel(absPath, pathName)
					if relErr == nil && exactPathExcluded(exactExclusions, relPath) {
						if info.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
					if !info.IsDir() {
						if isDirectoryLink(pathName, info) {
							log.Debugf("skipping directory link %s", pathName)
							return nil
						}
						fInfo := FileInfo{
							Name:         info.Name(),
							FolderRemote: remoteFolderPath(filepath.Dir(absPath), filepath.Dir(pathName), string(os.PathSeparator)),
							FolderSource: filepath.Dir(pathName),
							Size:         info.Size(),
							ModTime:      info.ModTime(),
							Mode:         info.Mode(),
							TempFile:     false,
							IsIgnored:    ignoredPaths[pathName],
						}
						if fInfo.IsIgnored && ignoreGit {
							return nil
						} else {
							filesInfo = append(filesInfo, fInfo)
						}
					} else {
						if ignoredPaths[pathName] {
							return filepath.SkipDir
						}
						isEmptyFolder, _ := isEmptyFolder(pathName)
						totalNumberFolders++
						if isEmptyFolder {
							emptyFolders = append(emptyFolders, FileInfo{
								// Name: info.Name(),
								FolderRemote: remoteFolderPath(filepath.Dir(absPath), pathName, string(os.PathSeparator)),
							})
						}
					}
					return nil
				})
			if err != nil {
				return
			}

		} else {
			if exactPathExcluded(exactExclusions, stat.Name()) {
				continue
			}
			fInfo := FileInfo{
				Name:         stat.Name(),
				FolderRemote: "./",
				FolderSource: filepath.Dir(absPath),
				Size:         stat.Size(),
				ModTime:      stat.ModTime(),
				Mode:         stat.Mode(),
				TempFile:     false,
				IsIgnored:    ignoredPaths[absPath],
			}
			if fInfo.IsIgnored && ignoreGit {
				continue
			} else {
				filesInfo = append(filesInfo, fInfo)
			}
		}
	}
	return
}

// zipArchiveName names the archive of a folder after its absolute path. The
// archive name is also the root folder of its entries, which cannot be "." or
// ".." as in "croc send --zip .".
func zipArchiveName(absPath string) string {
	name := filepath.Base(absPath)
	if name == string(os.PathSeparator) {
		// a filesystem root such as "/" or `C:\` has no name of its own
		name = "root"
	}
	return name + ".zip"
}

// isDirectoryLink reports whether info, from Lstat, is a link to a directory
// that is not a symlink, such as an NTFS junction. Go reports these as
// irregular files and filepath.Walk does not enter them; sent as files they
// arrive empty, or fail to open (Documents\My Music denies reads).
func isDirectoryLink(path string, info os.FileInfo) bool {
	if info.Mode()&os.ModeIrregular == 0 {
		return false
	}
	target, err := os.Stat(path)
	return err == nil && target.IsDir()
}

// remoteFolderPath returns folderPath relative to parentDir, using forward
// slashes and a trailing slash, as sent to the receiver. parentDir may be a
// filesystem root such as "/" or `D:\` that already ends in a separator.
func remoteFolderPath(parentDir, folderPath, separator string) string {
	prefix := parentDir
	if !strings.HasSuffix(prefix, separator) {
		prefix += separator
	}
	return strings.ReplaceAll(strings.TrimPrefix(folderPath, prefix), separator, "/") + "/"
}

func exactPathExcluded(exclusions []string, candidate string) bool {
	candidate = utils.NormalizeRelativePath(candidate)
	for _, exclusion := range exclusions {
		if candidate == utils.NormalizeRelativePath(exclusion) {
			return true
		}
	}
	return false
}

func (c *Client) sendCollectFiles(filesInfo []FileInfo) (err error) {
	c.FilesToTransfer = filesInfo
	c.sourceSnapshots = make([]os.FileInfo, len(filesInfo))
	totalFilesSize := int64(0)
	requestedAlgorithm := c.Options.HashAlgorithm
	if requestedAlgorithm == "" {
		requestedAlgorithm = defaultHashAlgorithm
		c.Options.HashAlgorithm = requestedAlgorithm
	}
	c.preparedHashAlgorithm = requestedAlgorithm
	progressiveCandidate := requestedAlgorithm == progressiveHashOption
	if progressiveCandidate {
		c.preparedHashAlgorithm = progressiveHashAlgorithm
	}
	preparedFirstRegular := false
	var scratch filePreparationScratch

	for i, fileInfo := range c.FilesToTransfer {
		fullPath := sourceFilePath(fileInfo)

		if len(fileInfo.Name) > c.longestFilename {
			c.longestFilename = len(fileInfo.Name)
		}

		if fileInfo.Mode&os.ModeSymlink != 0 {
			log.Debugf("%s is symlink", fileInfo.Name)
			target, readErr := os.Readlink(fullPath)
			if readErr != nil {
				return fmt.Errorf("read symlink %q: %w", fullPath, readErr)
			}
			if fileInfo.Symlink != "" && fileInfo.Symlink != target {
				return fmt.Errorf("symlink target changed while preparing %q", fullPath)
			}
			c.FilesToTransfer[i].Symlink = target
			log.Debugf("%+v", c.FilesToTransfer[i])
		}

		prepareNow := !progressiveCandidate || !fileInfo.Mode.IsRegular() || fileInfo.Size == 0 || !preparedFirstRegular
		if fileInfo.Mode.IsRegular() && fileInfo.Size > 0 && prepareNow {
			preparedFirstRegular = true
		}
		if prepareNow {
			if err = c.prepareFile(i, c.preparedHashAlgorithm, &scratch); err != nil {
				return err
			}
		}
		totalFilesSize += fileInfo.Size
		log.Debugf("file %d info: %+v", i, c.FilesToTransfer[i])
		fmt.Fprintf(os.Stderr, "\r                                 ")
		output, _ := termui.Output(os.Stderr)
		fmt.Fprintf(output, "\rSending %d files (%s)", i, utils.ByteCountDecimal(totalFilesSize))
	}
	log.Debugf("longestFilename: %+v", c.longestFilename)
	fname := fmt.Sprintf("%d files", len(c.FilesToTransfer))
	folderName := fmt.Sprintf("%d folders", c.TotalNumberFolders)
	displayName := ""
	if len(c.FilesToTransfer) == 1 {
		displayName = c.FilesToTransfer[0].Name
		fname = quotedFilename(displayName, false)
	}
	if strings.HasPrefix(displayName, "croc-stdin-") {
		displayName = "stdin"
		fname = quotedFilename(displayName, false)
		if c.Options.SendingText {
			displayName = "text"
			fname = quotedFilename(displayName, false)
		}
	}

	fmt.Fprintf(os.Stderr, "\r                                 ")
	output, colorEnabled := termui.Output(os.Stderr)
	if displayName != "" {
		fname = quotedFilename(displayName, colorEnabled)
	}
	if c.TotalNumberFolders > 0 {
		fmt.Fprintf(output, "\rSending %s and %s (%s)\n", fname, folderName, utils.ByteCountDecimal(totalFilesSize))
	} else {
		fmt.Fprintf(output, "\rSending %s (%s)\n", fname, utils.ByteCountDecimal(totalFilesSize))
	}
	return
}

const compressionSampleSize = 256 << 10

// shouldCompressFile keeps the small-file probe cheap. Large files use the
// same sample budget spread across five windows, so a quiet intro or a header
// does not select compression for an otherwise incompressible media file.
func shouldCompressFile(path string, sample, compressedOutput []byte) (bool, []byte) {
	file, err := os.Open(path)
	if err != nil {
		return true, compressedOutput
	}
	defer file.Close()
	if info, statErr := file.Stat(); statErr == nil && info.Size() > bundle.NativeMaxBytes && len(sample) >= 5 {
		const windows = 5
		windowSize := len(sample) / windows
		compressible := 0
		for i := range windows {
			offset := (info.Size() - int64(windowSize)) / (windows - 1) * int64(i)
			n, readErr := file.ReadAt(sample[:windowSize], offset)
			if readErr != nil && readErr != io.EOF {
				return true, compressedOutput
			}
			if n == 0 {
				return true, compressedOutput
			}
			compressedOutput = compress.CompressTo(compressedOutput, sample[:n])
			// Marginal byte savings do not justify decoding a large file on
			// the receiver. Require five percent in most sampled windows.
			if len(compressedOutput)*100 < n*95 {
				compressible++
			}
		}
		return compressible > windows/2, compressedOutput
	}
	n, err := file.Read(sample)
	if err != nil && err != io.EOF {
		return true, compressedOutput
	}
	if n == 0 {
		return false, compressedOutput
	}
	compressedOutput = compress.CompressTo(compressedOutput, sample[:n])
	return len(compressedOutput)*100 < n*98, compressedOutput
}

func (c *Client) currentFileUsesCompression() bool {
	if c.Options.NoCompress {
		return false
	}
	// Older peers only understand the global switch and expect all chunks to
	// be compressed whenever NoCompress is false.
	if !c.peerPerFileCompression {
		return true
	}
	return c.FilesToTransferCurrentNum >= 0 &&
		c.FilesToTransferCurrentNum < len(c.FilesToTransfer) &&
		c.FilesToTransfer[c.FilesToTransferCurrentNum].IsCompressed
}

func (c *Client) broadcastOnLocalNetwork(useipv6 bool) {
	var timeLimit time.Duration
	// if we don't use an external relay, the broadcast messages need to be sent continuously
	if c.Options.OnlyLocal {
		timeLimit = -1 * time.Second
	} else {
		timeLimit = 30 * time.Second
	}
	// look for peers first
	settings := peerdiscovery.Settings{
		Limit:     -1,
		Payload:   []byte("croc" + c.localRelayPort),
		Delay:     20 * time.Millisecond,
		TimeLimit: timeLimit,
		StopChan:  c.stop.stopChan,
	}
	if useipv6 {
		settings.IPVersion = peerdiscovery.IPv6
	} else {
		settings.MulticastAddress = c.Options.MulticastAddress
	}

	discoveries, err := peerdiscovery.Discover(settings)
	log.Debugf("discoveries: %+v", discoveries)

	if err != nil {
		log.Debug(err)
	}
}

func (c *Client) transferOverLocalRelay(errchan chan<- error) {
	timer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-timer.C:
	case <-c.stop.ctx.Done():
		timer.Stop()
		errchan <- c.stop.ctx.Err()
		return
	}
	log.Debug("establishing connection")
	if !c.Options.OnlyLocal {
		c.rememberReconnectRelayAddress(c.Options.RelayAddress)
		c.rememberReconnectRelayAddress(c.Options.RelayAddress6)
	}
	localControlAddress := "127.0.0.1:" + c.localRelayPort
	var banner string
	conn, banner, _, _, err := tcp.ConnectToTCPServerControlContext(c.stop.ctx, localControlAddress, c.Options.RelayPassword, c.Options.RoomName)
	log.Debugf("banner: %s", banner)
	if err != nil {
		err = fmt.Errorf("could not connect to 127.0.0.1:%s: %w", c.localRelayPort, err)
		log.Debug(err)
		if c.Options.OnlyLocal || c.stop.ctx.Err() != nil {
			errchan <- err
		}
		// Otherwise this is not fatal because the external relay is still racing.
		return
	}
	stopClose := context.AfterFunc(c.stop.ctx, conn.Close)
	defer stopClose()
	defer conn.Close()
	log.Debugf("local connection established: %+v", conn)
	for {
		if err := c.ctxErr(); err != nil {
			errchan <- err
			return
		}
		data, receiveErr := conn.Receive()
		if receiveErr != nil {
			if ctxErr := c.stop.ctx.Err(); ctxErr != nil {
				errchan <- ctxErr
			} else if c.Options.OnlyLocal {
				errchan <- receiveErr
			}
			return
		}
		if bytes.Equal(data, handshakeRequest) {
			break
		} else if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
		} else {
			log.Debugf("received unexpected handshake payload (%d bytes)", len(data))
		}
	}
	c.setRelayControlRoute(localControlAddress, "", true)
	c.setConnection(0, conn)
	log.Debug("exchanged header message")
	c.Options.RelayPorts = strings.Split(banner, ",")
	if c.Options.NoMultiplexing {
		log.Debug("no multiplexing")
		c.Options.RelayPorts = []string{c.Options.RelayPorts[0]}
	}
	c.markSenderRouteReady()
	errchan <- c.transferWithReconnect(func(attempt int) error {
		if attempt == 0 {
			return nil
		}
		return c.senderReconnectRelayAttempt(attempt)
	})
}

func (c *Client) senderWaitForHandshake(conn *comm.Comm) error {
	var kB []byte
	for {
		if err := c.ctxErr(); err != nil {
			return err
		}
		var dataMessage SimpleMessage
		log.Trace("waiting for bytes")
		data, errConn := conn.Receive()
		if errConn != nil {
			log.Tracef("[%+v] had error: %s", conn, errConn.Error())
			return errConn
		}
		json.Unmarshal(data, &dataMessage)
		log.Tracef("received local-probe frame (%d bytes)", len(data))
		if kB != nil {
			var decryptErr error
			var dataDecrypt []byte
			dataDecrypt, decryptErr = decryptLocalProbePayload(kB, data)
			if decryptErr != nil {
				log.Tracef("error decrypting local-probe frame: %v", decryptErr)
				if strings.Contains(decryptErr.Error(), "message authentication failed") {
					return decryptErr
				}
			} else {
				data = dataDecrypt
				log.Tracef("decrypted local-probe frame (%d bytes)", len(data))
			}
		}
		if bytes.Equal(data, ipRequest) {
			if len(kB) == 0 {
				return errors.New("local IP request arrived before PAKE authentication")
			}
			log.Tracef("got ipRequest")
			var ips []string
			if !c.Options.DisableLocal {
				var err error
				ips, err = c.lookupLocalIPs()
				if err != nil {
					log.Tracef("error getting local ips: %v", err)
				}
				ips = append([]string{c.localRelayPort}, ips...)
			}
			log.Tracef("sending %d encrypted local endpoint candidates", len(ips))
			bips, err := json.Marshal(ips)
			if err != nil {
				log.Tracef("error marshalling ips: %v", err)
			}
			bips, err = encryptLocalProbePayload(kB, bips)
			if err != nil {
				log.Tracef("error encrypting ips: %v", err)
			}
			if err = conn.Send(bips); err != nil {
				return err
			}
		} else if dataMessage.Kind == "pake1" {
			log.Trace("got pake1")
			if dataMessage.Version != pakekey.ProtocolVersion {
				return incompatiblePakeVersionError{got: dataMessage.Version}
			}
			if dataMessage.Curve == "" {
				return pakeHandshakeError{err: fmt.Errorf("local probe did not specify a curve")}
			}
			B, pakeError := pakekey.Init(
				[]byte(c.pakePassphrase),
				1,
				dataMessage.Curve,
				pakekey.PurposeLocalProbe,
				c.Options.RoomName,
			)
			initiator := append([]byte(nil), dataMessage.Bytes...)
			if pakeError == nil {
				pakeError = B.Update(initiator)
			}
			if pakeError == nil {
				var sharedKey []byte
				sharedKey, pakeError = B.SessionKey()
				if pakeError == nil {
					responder := B.Bytes()
					salt := make([]byte, pakekey.SaltSize)
					if _, pakeError = rand.Read(salt); pakeError != nil {
						return pakeError
					}
					var keys pakekey.Keys
					keys, pakeError = pakekey.Derive(sharedKey, pakekey.Context{
						Purpose:   pakekey.PurposeLocalProbe,
						Room:      c.Options.RoomName,
						Curve:     dataMessage.Curve,
						Initiator: initiator,
						Responder: responder,
						Salt:      salt,
					})
					if pakeError != nil {
						return pakeError
					}
					kB = keys.EncryptionKey
					dataMessage.Bytes = responder
					dataMessage.Bytes2 = salt
					dataMessage.Kind = "pake2"
					dataMessage.Version = pakekey.ProtocolVersion
					data, _ = json.Marshal(dataMessage)
					if pakeError = conn.Send(data); pakeError != nil {
						return pakeError
					}
				}
			}
			if pakeError != nil {
				return pakeError
			}
		} else if bytes.Equal(data, handshakeRequest) {
			log.Trace("got handshake")
			return nil
		} else if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
			continue
		} else {
			log.Tracef("[%+v] got unexpected local-probe frame (%d bytes)", conn, len(data))
			return fmt.Errorf("gracefully refusing using the public relay")
		}
	}
}

// receiveControlFrame ignores relay keepalives while a pre-transfer control
// exchange is waiting for its next application frame. A keepalive may be
// queued immediately after room admission, before the peer's PAKE response.
// Always consume the whole reply before reporting an expired discovery budget:
// abandoning a read can leave a late reply or partial frame in the connection
// that will next be used for compressed transfer messages. An actual read error
// makes the connection unusable and must abort the transfer.
func receiveControlFrame(conn *comm.Comm) ([]byte, error) {
	return receiveControlFrameWithBudget(conn, localProbeResponseTimeout)
}

func receiveControlFrameWithBudget(conn *comm.Comm, responseBudget time.Duration) ([]byte, error) {
	started := time.Now()
	budget := started.Add(responseBudget)
	deadline := started.Add(localProbeReadTimeout)
	for {
		data, err := conn.ReceiveWithDeadline(deadline)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
			continue
		}
		if time.Now().After(budget) {
			return nil, errLocalProbeExpired
		}
		return data, nil
	}
}

func isFatalSenderRouteError(err error) bool {
	if err == nil {
		return false
	}
	errString := err.Error()
	return strings.Contains(errString, "refusing files") ||
		strings.Contains(errString, "bad password") ||
		strings.Contains(errString, "message authentication failed")
}

func (c *Client) waitForAlternateSenderRoute(errchan <-chan error, originalErr error) error {
	wait := c.senderRouteWaitOverride
	if wait <= 0 {
		wait = defaultAlternateSenderRouteTimeout
	}
	timeout := time.NewTimer(wait)
	defer timeout.Stop()

	select {
	case <-c.senderRouteReady:
		select {
		case err := <-errchan:
			return err
		case <-c.stop.ctx.Done():
			return c.stop.ctx.Err()
		}
	case err := <-errchan:
		return err
	case <-timeout.C:
		log.Debug("timed out waiting for alternate sender route")
		return originalErr
	case <-c.stop.ctx.Done():
		return c.stop.ctx.Err()
	}
}

func (c *Client) lookupLocalIPs() ([]string, error) {
	if c.localIPLookup != nil {
		return c.localIPLookup()
	}
	return utils.GetLocalIPs()
}

func (c *Client) reconnectRelayAttempt(handshake func(*comm.Comm) error) error {
	room := c.nextReconnectRoom
	if room == "" {
		return transferDisconnectError{err: fmt.Errorf("missing reconnect room")}
	}
	candidates := c.reconnectRelayCandidates()
	if len(candidates) == 0 {
		return fmt.Errorf("missing relay control address")
	}
	var reconnectErrors []string
	for _, address := range candidates {
		conn, banner, ipaddr, capability, err := tcp.ConnectToTCPServerControlContext(c.stop.ctx, address, c.Options.RelayPassword, room)
		if err != nil {
			reconnectErrors = append(reconnectErrors, fmt.Sprintf("%s: %v", address, err))
			continue
		}
		errc := make(chan error, 1)
		go func() {
			errc <- handshake(conn)
		}()
		select {
		case err = <-errc:
		case <-time.After(reconnectCandidateHandshakeTimeout):
			err = fmt.Errorf("timed out waiting for reconnect handshake")
		case <-c.stop.ctx.Done():
			err = c.stop.ctx.Err()
		}
		if err != nil {
			conn.Close()
			reconnectErrors = append(reconnectErrors, fmt.Sprintf("%s: %v", address, err))
			continue
		}
		c.setRelayControlRoute(address, capability, c.relayControlRouteIsPeerToPeer(address))
		c.setConnection(0, conn)
		c.Options.RoomName = room
		c.Options.RelayPorts = strings.Split(banner, ",")
		if c.Options.NoMultiplexing && c.Options.IsSender {
			c.Options.RelayPorts = []string{c.Options.RelayPorts[0]}
		}
		c.ExternalIP = ipaddr
		return nil
	}
	return fmt.Errorf("could not reconnect to any relay: %s", strings.Join(reconnectErrors, "; "))
}

func (c *Client) senderReconnectRelayAttempt(attempt int) error {
	return c.reconnectRelayAttempt(c.senderWaitForHandshake)
}

func (c *Client) receiverReconnectRelayAttempt(attempt int) error {
	c.setReceiveStatus(receiveStatusConnecting)
	if err := c.reconnectRelayAttempt(func(conn *comm.Comm) error {
		return conn.Send(handshakeRequest)
	}); err != nil {
		return err
	}
	log.Debug("exchanged reconnect header message")
	c.setReceiveStatus(receiveStatusWaitingForSender)
	return nil
}

// countSendFolders includes parents that appear only implicitly in file paths.
func countSendFolders(files, emptyFolders []FileInfo) (int, error) {
	folders := make(map[string]struct{})
	for _, entries := range [][]FileInfo{files, emptyFolders} {
		for _, entry := range entries {
			for dir := path.Clean(entry.FolderRemote); dir != "." && dir != "/"; dir = path.Dir(dir) {
				if _, seen := folders[dir]; seen {
					break // The ancestors were counted with this folder.
				}
				folders[dir] = struct{}{}
			}
		}
	}
	// Only paths containing a space after conversion can collide because of
	// that conversion. Use the receiver's portable comparison for both sides.
	destinations := make(map[string]string)
	for dir := range folders {
		dest := receivefs.PlainSpaces(dir)
		if !strings.Contains(dest, " ") {
			continue
		}
		key := receivefs.CollisionKey(dest)
		if other, exists := destinations[key]; exists && receivefs.CollisionKey(other) != receivefs.CollisionKey(dir) {
			return 0, fmt.Errorf("%w: folders %q and %q conflict after space conversion", receivefs.ErrPathCollision, other, dir)
		}
		destinations[key] = dir
	}
	return len(folders), nil
}

// Send sends the selected files and empty folders.
func (c *Client) Send(filesInfo []FileInfo, emptyFoldersToTransfer []FileInfo, totalNumberFolders int) (err error) {
	defer func() { err = c.redactError(err) }()
	go c.stop.done()
	defer c.stop.Cancel()
	defer c.closeTailcatBundle()
	var skipped int
	warningContext := c.symlinkWarningContext(c.clientContext())
	filesInfo, skipped, err = prepareSendSymlinks(warningContext, filesInfo)
	if err != nil {
		return err
	}
	utils.ReportSkippedSymlinks(warningContext, skipped)
	if skipped > 0 && len(filesInfo) == 0 && len(emptyFoldersToTransfer) == 0 {
		fmt.Fprintln(c.symlinkWarningOutput(), "No supported files to transfer.")
		c.updateLifecycle(func(state *transferLifecycle) { state.Successful = true })
		return nil
	}
	// Reuse the walk's count unless filtering or space conversion can change it.
	filtered := skipped > 0 || len(c.Options.Exclude) > 0 || len(c.Options.ExcludeFile) > 0 || c.Options.GitIgnore
	changesFolder := func(f FileInfo) bool { return receivefs.PlainSpaces(f.FolderRemote) != f.FolderRemote }
	if filtered || slices.ContainsFunc(filesInfo, changesFolder) || slices.ContainsFunc(emptyFoldersToTransfer, changesFolder) {
		totalNumberFolders, err = countSendFolders(filesInfo, emptyFoldersToTransfer)
		if err != nil {
			return err
		}
	}
	c.EmptyFoldersToTransfer = emptyFoldersToTransfer
	c.TotalNumberFolders = totalNumberFolders
	c.TotalNumberOfContents = len(filesInfo)
	c.FilesToTransfer = filesInfo
	c.tailcat.transferBytes.Store(totalLogicalTransferSize(filesInfo))
	c.startTailcatPreparation()
	hashResult := make(chan error, 1)
	go func() {
		prepareErr := c.sendCollectFiles(filesInfo)
		c.finishFilePreparation(prepareErr)
		hashResult <- prepareErr
	}()
	flags := &strings.Builder{}
	// Public relay codes already determine the rendezvous address on receivers.
	if !c.Options.PublicRelay && c.Options.RelayAddress != models.DEFAULT_RELAY && !c.Options.OnlyLocal {
		flags.WriteString("--relay " + shellQuote(c.Options.RelayAddress) + " ")
	}
	if c.Options.RelayPassword != models.DEFAULT_PASSPHRASE {
		flags.WriteString("--pass " + shellQuote(c.Options.RelayPassword) + " ")
	}
	if c.Options.PAKE == pakekey.ModePQ {
		flags.WriteString("--pake pq ")
	}
	webURL := ""
	if c.Options.Transport != TransportDERP {
		relayHint := c.Options.RelayAddress
		if c.Options.PublicRelay {
			relayHint = ""
		}
		webURL = webReceiveURL(c.Options.WebOrigin, c.Options.SharedSecret, relayHint)
		if c.Options.PAKE == pakekey.ModePQ {
			webURL += "&pake=pq"
		}
	}
	clipboardNotice := ""
	if !c.Options.DisableClipboard {
		clipboardText := formatClipboardText(c.Options.SharedSecret, flags.String(), c.Options.ExtendedClipboard)
		if copyToClipboard(clipboardText, true, c.Options.ExtendedClipboard) {
			clipboardNotice = "code copied to clipboard"
			if c.Options.ExtendedClipboard {
				clipboardNotice = "command copied to clipboard"
			}
		}
	}
	output, colorEnabled := termui.Output(os.Stderr)
	fmt.Fprint(output, formatSendInstructions(c.Options.SharedSecret, flags.String(), webURL, clipboardNotice, colorEnabled))
	if c.Options.ShowQrCode && webURL != "" {
		showReceiveCommandQrCode(webURL)
	}
	if c.Options.Ask {
		machid, _ := machineid.ID()
		fmt.Fprintf(os.Stderr, "\rYour machine ID is '%s'\n", displayMachineID(machid))
	}
	// c.spinner.Suffix = " waiting for recipient..."
	// c.spinner.Start()
	// create channel for quitting
	// connect to the relay for messaging
	errchan := make(chan error, 1)

	if !c.Options.DisableLocal {
		// add two things to the error channel
		errchan = make(chan error, 2)
		if err := c.setupLocalRelay(); err != nil {
			return fmt.Errorf("start local relay: %w", err)
		}
		// broadcast on ipv4
		go c.broadcastOnLocalNetwork(false)
		// broadcast on ipv6
		go c.broadcastOnLocalNetwork(true)
		go c.transferOverLocalRelay(errchan)
	}

	if !c.Options.OnlyLocal {
		go func() {
			defer c.markExternalIPReady()
			route, routeErr := c.connectRelayControl(c.Options.RelayAddress6, c.Options.RelayAddress)
			if routeErr != nil {
				routeErr = fmt.Errorf("%w: could not connect to %s: %v", ErrRelayConnection, c.Options.RelayAddress, routeErr)
				log.Debug(routeErr)
				errchan <- routeErr
				return
			}
			log.Debugf("banner: %s", route.banner)
			log.Debugf("connection established: %+v", route.connection)
			stopClose := context.AfterFunc(c.stop.ctx, route.connection.Close)
			defer stopClose()
			defer route.connection.Close()
			// Preserve the public relay's observation before a direct route can
			// switch the sender to its own loopback relay.
			c.ExternalIP = route.externalIP
			c.markExternalIPReady()
			if routeErr = c.senderWaitForHandshake(route.connection); routeErr != nil {
				errchan <- routeErr
				return
			}

			c.setRelayControlRoute(route.address, route.capability, false)
			c.setConnection(0, route.connection)
			c.Options.RelayPorts = strings.Split(route.banner, ",")
			if c.Options.NoMultiplexing {
				log.Debug("no multiplexing")
				c.Options.RelayPorts = []string{c.Options.RelayPorts[0]}
			}
			log.Debug("exchanged header message")
			c.markSenderRouteReady()
			errchan <- c.transferWithReconnect(func(attempt int) error {
				if attempt == 0 {
					return nil
				}
				return c.senderReconnectRelayAttempt(attempt)
			})
		}()
	} else {
		c.markExternalIPReady()
	}

	select {
	case err = <-hashResult:
		if err != nil {
			return err
		}
		err = <-errchan
	case err = <-errchan:
	}
	if err == nil {
		return // no error
	} else {
		log.Debugf("error from errchan: %v", c.redactError(err))
		if strings.Contains(err.Error(), "could not secure channel") {
			return err
		}
	}
	if !c.Options.DisableLocal {
		if isFatalSenderRouteError(err) {
			return err
		}
		log.Debugf("waiting for alternate sender route after: %v", c.redactError(err))
		err = c.waitForAlternateSenderRoute(errchan, err)
	}
	return err
}

func showReceiveCommandQrCode(command string) {
	qrCode, err := qrcode.New(command, qrcode.Medium)
	if err == nil {
		fmt.Println(qrCode.ToSmallString(false))
	}
}

// ShowReceiveCommandQrCode prints a QR code for a share URL.
func ShowReceiveCommandQrCode(command string) {
	showReceiveCommandQrCode(command)
}

func webReceiveURL(origin, code string, relay ...string) string {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		origin = "https://getcroc.com"
	}
	origin = strings.TrimSuffix(origin, "/")
	link := origin + "/?code=" + url.QueryEscape(code)
	if len(relay) > 0 && relay[0] != "" {
		link += "&relay=" + url.QueryEscape(relay[0])
	}
	return link
}

type peerDiscoveryResult struct {
	discoveries []peerdiscovery.Discovered
	err         error
}

var (
	receivePeerDiscoveryTimeout   = 500 * time.Millisecond
	receivePeerDiscoveryTimeLimit = 200 * time.Millisecond
	peerDiscover                  = peerdiscovery.Discover
)

func (c *Client) discoverReceivePeers() (discoveries []peerdiscovery.Discovered) {
	c.setReceiveStatus(receiveStatusLookingForSender)
	resultChan := make(chan peerDiscoveryResult, 2)
	stopDiscovery := make(chan struct{})
	var closeOnce sync.Once
	closeDiscovery := func() {
		closeOnce.Do(func() {
			close(stopDiscovery)
		})
	}
	defer closeDiscovery()
	go func() {
		select {
		case <-c.stop.stopChan:
			closeDiscovery()
		case <-stopDiscovery:
		}
	}()

	startDiscovery := func(settings peerdiscovery.Settings) {
		settings.StopChan = stopDiscovery
		discover := peerDiscover
		go func() {
			found, err := discover(settings)
			resultChan <- peerDiscoveryResult{
				discoveries: found,
				err:         err,
			}
		}()
	}

	startDiscovery(peerdiscovery.Settings{
		Limit:            1,
		Payload:          []byte("ok"),
		Delay:            20 * time.Millisecond,
		TimeLimit:        receivePeerDiscoveryTimeLimit,
		MulticastAddress: c.Options.MulticastAddress,
	})
	startDiscovery(peerdiscovery.Settings{
		Limit:     1,
		Payload:   []byte("ok"),
		Delay:     20 * time.Millisecond,
		TimeLimit: receivePeerDiscoveryTimeLimit,
		IPVersion: peerdiscovery.IPv6,
	})

	timer := time.NewTimer(receivePeerDiscoveryTimeout)
	defer timer.Stop()
	for remaining := 2; remaining > 0; remaining-- {
		select {
		case result := <-resultChan:
			if result.err != nil {
				log.Debugf("peer discovery failed: %v", result.err)
				continue
			}
			discoveries = append(discoveries, result.discoveries...)
		case <-timer.C:
			log.Debug("peer discovery timed out")
			return
		case <-c.stop.stopChan:
			return
		}
	}
	return
}

// Receive will receive a file
func (c *Client) Receive() (err error) {
	defer func() { err = c.redactError(err) }()
	go c.stop.done()
	defer c.stop.Cancel()
	defer c.closeTailcatBundle()
	defer c.clearReceiveStatus()
	if _, err = c.receiveFilesystem(); err != nil {
		return err
	}
	defer c.closeReceiveFilesystem()
	// recipient will look for peers first
	// and continue if it doesn't find any within 100 ms
	usingLocal := false
	isIPset := false

	if c.Options.OnlyLocal || c.Options.IP != "" {
		c.Options.RelayAddress = ""
		c.Options.RelayAddress6 = ""
	}

	if c.Options.IP != "" {
		// check ip version
		if strings.Count(c.Options.IP, ":") >= 2 {
			log.Debug("assume ipv6")
			c.Options.RelayAddress6 = c.Options.IP
		}
		if strings.Contains(c.Options.IP, ".") {
			log.Debug("assume ipv4")
			c.Options.RelayAddress = c.Options.IP
		}
		isIPset = true
	}

	c.setReceiveStatus(receiveStatusConnecting)
	var route relayControlResult
	if !c.Options.DisableLocal && !isIPset {
		log.Debug("racing peer discovery with the public relay")
		route, usingLocal, err = c.connectReceiverRelayControl(c.Options.RelayAddress6, c.Options.RelayAddress)
	} else {
		route, err = c.connectReceiverPublicRelayControl(c.stop.ctx, c.Options.RelayAddress6, c.Options.RelayAddress)
	}
	if err != nil {
		err = fmt.Errorf("could not connect to %s: %w", c.Options.RelayAddress, err)
		log.Debug(err)
		return
	}
	c.ExternalIP = route.externalIP
	if usingLocal {
		c.ExternalIPConnected = route.address
	}
	stopClose := context.AfterFunc(c.stop.ctx, route.connection.Close)
	defer stopClose()
	defer route.connection.Close()
	c.setConnection(0, route.connection)
	c.setRelayControlRoute(route.address, route.capability, usingLocal || isIPset)
	log.Debugf("receiver connection established: %+v", c.connection(0))
	log.Debugf("banner: %s", route.banner)
	banner := route.banner

	if c.Options.TestFlag {
		log.Debugf("TEST FLAG ENABLED, TESTING LOCAL IPS")
	}
	if c.Options.TestFlag || (!usingLocal && !c.Options.DisableLocal && !isIPset) {
		// ask the sender for their local ips and port
		// and try to connect to them
		var ips []string
		if route.probeAuthenticated {
			ips = route.localIPs
		} else {
			ips, err = c.requestLocalIPs(c.connection(0), receiveControlFrame)
		}
		if err != nil {
			if !errors.Is(err, errLocalProbeExpired) {
				return fmt.Errorf("local discovery failed: %w", err)
			}
			log.Debug("local discovery exceeded its budget; using relay")
		}

		if len(ips) > 1 {
			port := ips[0]
			ips = ips[1:]
			for _, ip := range ips {
				ipv4Addr, ipv4Net, errNet := net.ParseCIDR(fmt.Sprintf("%s/24", ip))
				log.Debugf("ipv4Add4: %+v, ipv4Net: %+v, err: %+v", ipv4Addr, ipv4Net, errNet)

				// For peer-to-peer connectivity within a LAN, the sender and receiver don't need to be on the same subnet.
				// Even with NAT routers in their respective local networks,
				// a receiver behind NAT can establish direct access to the sender without requiring internet connectivity.
				// Conversely, the local networks on the sender and receiver may overlap but not be connected.
				// This often occurs with 192.168.0.0/30 and 192.168.1.0/30 subnets.

				// localIps, _ := utils.GetLocalIPs()
				// haveLocalIP := false
				// for _, localIP := range localIps {
				// 	localIPparsed := net.ParseIP(localIP)
				// 	log.Debugf("localIP: %+v, localIPparsed: %+v", localIP, localIPparsed)
				// 	if ipv4Net.Contains(localIPparsed) {
				// 		haveLocalIP = true
				// 		log.Debugf("ip: %+v is a local IP", ip)
				// 		break
				// 	}
				// }
				// if !haveLocalIP {
				// 	log.Debugf("%s is not a local IP, skipping", ip)
				// 	continue
				// }

				serverTry := net.JoinHostPort(ip, port)
				conn, banner2, externalIP, _, errConn := tcp.ConnectToTCPServerControlContext(c.stop.ctx, serverTry, c.Options.RelayPassword, c.Options.RoomName, 500*time.Millisecond)
				if errConn != nil {
					log.Debug(c.redactError(errConn))
					log.Debug("could not connect to " + serverTry)
					continue
				}
				log.Debugf("local connection established to %s", serverTry)
				log.Debugf("banner: %s", banner2)
				// reset to the local port
				banner = banner2
				c.setRelayControlRoute(serverTry, "", true)
				c.ExternalIPConnected = peerIP(serverTry)
				c.ExternalIP = externalIP
				c.connection(0).Close()
				c.setConnection(0, conn)
				break
			}
		}
	}

	if err = c.connection(0).Send(handshakeRequest); err != nil {
		log.Errorf("handshake send error: %v", err)
	}
	// The sender alone decides how many data connections carry chunks, and it
	// starts a worker on every one it opens. A receiver that joins fewer rooms
	// leaves the chunks sent into the others undelivered, so it joins them all.
	c.Options.RelayPorts = strings.Split(banner, ",")
	log.Debug("exchanged header message")
	c.setReceiveStatus(receiveStatusWaitingForSender)
	err = c.transferWithReconnect(func(attempt int) error {
		if attempt == 0 {
			return nil
		}
		return c.receiverReconnectRelayAttempt(attempt)
	})
	if err == nil {
		if c.numberOfTransferredFiles+len(c.EmptyFoldersToTransfer) == 0 {
			output, colorEnabled := termui.Output(os.Stderr)
			var summaryOutput io.Writer = output
			if len(c.FilesToTransfer) > 0 && c.TotalNumberOfContents == 0 {
				summaryOutput = c.symlinkWarningOutput()
			}
			fmt.Fprint(summaryOutput, formatNoTransferSummary(c.FilesToTransfer, c.numberOfUnchangedFiles, colorEnabled))
		}
	} else if !isTransferDisconnectError(err) {
		c.SendError()
	}
	return
}

func (c *Client) transfer() (err error) {
	defer c.clearPQHandshake()
	// connect to the server

	// quit with c.quit <- true
	c.quit = make(chan bool)
	attemptContext, cancelAttempt := context.WithCancelCause(c.clientContext())
	defer cancelAttempt(nil)
	attempt := &transferAttemptState{
		ctx: attemptContext, cancel: cancelAttempt,
		errc:           make(chan error, 1),
		control:        c.connection(0),
		tailcat:        tailcatAttemptState{setupDone: make(chan struct{})},
		bundleReceived: make(chan *bundleReceiveUnit, 1),
		sasDecisions:   make(chan sasDecision, 1),
	}
	defer attempt.sas.close()
	attempt.bundles.attempt = attempt
	c.bundles.active = &attempt.bundles
	defer func() {
		cleanupErr := c.finishTransferAttempt(attempt)
		if cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
			c.updateLifecycle(func(state *transferLifecycle) { state.Successful = false })
		}
		if c.bundleState().lifecycle.LastID > 0 {
			select {
			case workerErr := <-attempt.errc:
				if !isTransferDisconnectError(workerErr) && c.ctxErr() == nil {
					c.updateLifecycle(func(state *transferLifecycle) { state.Successful = false })
					err = errors.Join(err, workerErr)
				}
			default:
			}
			err = bundleVisibleError(err)
		}
		if display := c.progressDisplaySnapshot(); display != nil {
			display.close(err == nil && c.lifecycleSnapshot().Successful)
			c.barMu.Lock()
			c.progressDisplay = nil
			c.barMu.Unlock()
		}
	}()

	// if recipient, initialize with sending pake information
	log.Debug("ready")
	if !c.Options.IsSender && !c.lifecycleSnapshot().ChannelSecured {
		err = c.startPeerPake()
		if err != nil {
			return
		}
	}

	type controlResult struct {
		data []byte
		err  error
	}
	frames := make(chan controlResult)
	readRequests := make(chan struct{})
	readPending := false
	readerStop := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-readRequests:
			case <-readerStop:
				return
			}
			data, receiveErr := attempt.control.Receive()
			if receiveErr != nil {
				cancelAttempt(transferDisconnectError{err: receiveErr})
			}
			select {
			case frames <- controlResult{data, receiveErr}:
			case <-readerStop:
				return
			}
			if receiveErr != nil {
				return
			}
		}
	}()
	defer func() { close(readerStop); attempt.control.Close(); <-readerDone }()
	// The control owner serializes both peer messages and bundle worker results.
controlLoop:
	for {
		if e := c.ctxErr(); e != nil {
			log.Tracef("transfer: %v", e)
			err = e
			break
		}
		var data []byte
		var done bool
		if !readPending {
			readRequests <- struct{}{}
			readPending = true
		}
		select {
		case frame := <-frames:
			readPending = false
			data, err = frame.data, frame.err
		case decision := <-attempt.sasDecisions:
			if err = c.processSASDecision(decision, attempt); err != nil {
				break controlLoop
			}
			continue
		case <-attempt.ctx.Done():
			err = context.Cause(attempt.ctx)
			break controlLoop
		case unit := <-attempt.bundleReceived:
			if finishErr := c.finishReceivedBundle(unit); finishErr != nil {
				err = bundleVisibleError(finishErr)
				if isTransferDisconnectError(finishErr) {
					select {
					case err = <-attempt.errc:
					default:
					}
				}
				break controlLoop
			}
			continue
		case <-c.stop.ctx.Done():
			err = c.stop.ctx.Err()
		}
		if err != nil {
			log.Debugf("got error receiving: %v", c.redactError(err))
			if ctxErr := c.ctxErr(); ctxErr != nil {
				err = ctxErr
				break
			}
			select {
			case reportedErr := <-attempt.errc:
				err = reportedErr
			default:
				if !c.lifecycleSnapshot().ChannelSecured {
					err = fmt.Errorf("could not secure channel")
				} else if c.activeTransferStarted() {
					err = transferDisconnectError{err: err}
				}
			}
			break
		}
		if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
			continue
		}
		done, err = c.processMessage(data, attempt)
		if err != nil {
			log.Debugf("failed to process transfer frame (%d bytes)", len(data))
			log.Debugf("got error processing: %v", c.redactError(err))
			break
		}
		if done {
			break
		}
	}
	state := c.lifecycleSnapshot()
	if err := c.ctxErr(); err != nil && state.Successful {
		c.updateLifecycle(func(state *transferLifecycle) { state.Successful = false })
		state.Successful = false
		log.Tracef("SuccessfulTransfer: %v", c.redactError(err))
	}
	// purge errors that come from successful transfer
	if state.Successful {
		if err != nil {
			log.Debugf("purging error: %s", c.redactError(err))
		}
		err = nil
	}
	if c.Options.IsSender && state.Successful {
		for _, file := range c.FilesToTransfer {
			if file.TempFile {
				fmt.Println("Removing " + file.Name)
				os.Remove(file.Name)
			}
		}
	}

	if state.Successful && !c.Options.IsSender {
		if extractErr := c.extractReceivedArchives(); extractErr != nil {
			c.updateLifecycle(func(state *transferLifecycle) { state.Successful = false })
			err = extractErr
			log.Error(err)
		}
	}

	if c.Options.Stdout && !c.Options.IsSender && c.receiverWroteFile(c.FilesToTransferCurrentNum) {
		pathToFile := path.Join(
			c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote,
			c.FilesToTransfer[c.FilesToTransferCurrentNum].Name,
		)
		log.Debugf("pathToFile: %s", pathToFile)
		// close if not closed already
		c.receiveMutex.Lock()
		if !c.CurrentFileIsClosed && c.CurrentFile != nil {
			c.CurrentFile.Close()
			c.CurrentFileIsClosed = true
		}
		c.receiveMutex.Unlock()
		root, rootErr := c.receiveFilesystem()
		if rootErr != nil {
			return rootErr
		}
		if err = root.Remove(pathToFile); err != nil {
			log.Warnf("error removing %s: %v", pathToFile, err)
		}
		fmt.Fprint(os.Stderr, "\n")
	}
	if err != nil && strings.Contains(err.Error(), "pake not successful") {
		log.Debugf("pake error: %s", err.Error())
		err = fmt.Errorf("password mismatch")
	}
	if err != nil && strings.Contains(err.Error(), "unexpected end of JSON input") {
		log.Debugf("error: %s", err.Error())
		err = fmt.Errorf("room (secure channel) not ready, maybe peer disconnected")
	}
	if err != nil && !isTransferDisconnectError(err) {
		c.SendError()
	}
	return
}

// extractReceivedArchives treats TempFile only as an archive-candidate hint.
// The exact received file is opened through the receive root, and a complete
// ZIP manifest and size validation must succeed before any member is committed.
// The received archive remains recoverable if validation or extraction fails.
func (c *Client) extractReceivedArchives() error {
	ctx := context.Background()
	if c.stop != nil && c.stop.ctx != nil {
		ctx = c.stop.ctx
	}
	ctx = c.symlinkWarningContext(ctx)
	if c.Options.Overwrite {
		ctx = utils.WithOverwritePrompt(ctx, func(context.Context, string) (bool, error) { return true, nil })
	} else if c.Options.Prompt != nil {
		ctx = utils.WithOverwritePrompt(ctx, func(ctx context.Context, name string) (bool, error) {
			choice, err := c.answer(ctx, Question{Kind: QuestionOverwrite, Name: name, Required: true})
			return choice == "y", err
		})
	}
	root, err := c.receiveFilesystem()
	if err != nil {
		return err
	}
	for _, file := range c.FilesToTransfer {
		if !file.TempFile || file.declined {
			continue
		}
		_, archivePath, pathErr := normalizeReceiveFilePath(file.FolderRemote, file.Name)
		if pathErr != nil {
			return fmt.Errorf("received archive path failed validation: %w", pathErr)
		}
		archive, openErr := root.Open(archivePath)
		if openErr != nil {
			return fmt.Errorf("open received archive %q (archive retained): %w", archivePath, openErr)
		}
		archiveInfo, statErr := archive.Stat()
		if statErr == nil {
			statErr = utils.UnzipDirectoryFromFileAtRootWithLimitContext(ctx, root, archive, archiveInfo.Size())
		}
		closeErr := archive.Close()
		if errors.Is(statErr, context.Canceled) || errors.Is(statErr, context.DeadlineExceeded) {
			return statErr
		}
		if extractErr := errors.Join(statErr, closeErr); extractErr != nil {
			return fmt.Errorf("received archive %q failed validation or extraction (archive retained): %w", archivePath, extractErr)
		}
		if removeErr := root.Remove(archivePath); removeErr != nil {
			return fmt.Errorf("remove validated received archive: %w", removeErr)
		}
		log.Debug("removed validated received archive")
	}
	return nil
}

func (c *Client) createEmptyFolder(i int) (err error) {
	folderRemote, err := normalizeReceiveFolder(c.EmptyFoldersToTransfer[i].FolderRemote)
	if err != nil {
		return
	}
	c.EmptyFoldersToTransfer[i].FolderRemote = folderRemote
	root, err := c.receiveFilesystem()
	if err != nil {
		return err
	}
	err = root.MkdirAll(c.EmptyFoldersToTransfer[i].FolderRemote, os.ModePerm)
	if err != nil {
		return
	}
	output, colorEnabled := termui.Output(os.Stderr)
	if c.ensureProgressDisplay(false) == nil {
		fmt.Fprintln(output, termui.Filename(c.EmptyFoldersToTransfer[i].FolderRemote, colorEnabled))
	}
	c.setProgressBar(c.newProgressBar(1, " ", 0))
	c.finishProgress()
	return
}

func (c *Client) processMessageFileInfo(m message.Message) (done bool, err error) {
	if c.Options.IsSender {
		return true, errors.New("sender received file metadata")
	}
	if c.peerChunkedFileInfo {
		return true, c.rejectIncomingFileManifest(errors.New("peer sent legacy file metadata after negotiating chunked-fileinfo-v1"))
	}
	var senderInfo SenderInfo
	err = json.Unmarshal(m.Bytes, &senderInfo)
	if err != nil {
		log.Debug(err)
		return
	}
	return c.processSenderInfo(senderInfo)
}

func (c *Client) processSenderInfo(senderInfo SenderInfo) (done bool, err error) {
	if c.lifecycleSnapshot().FileInfoTransferred {
		return true, errors.New("file metadata was already finalized")
	}
	c.clearReceiveStatus()
	if err = c.acceptBundleManifest(senderInfo); err != nil {
		return true, err
	}
	c.Options.NoCompress = senderInfo.NoCompress
	c.peerPerFileCompression = supportsFeature(senderInfo.Features, perFileCompressionFeature)
	c.Options.HashAlgorithm, err = receiveHashAlgorithm(senderInfo.HashAlgorithm, c.peerProgressiveHash)
	if err != nil {
		return true, err
	}
	c.peerReconnectVersion = senderInfo.ReconnectVersion
	if c.peerInlineMetadata {
		c.ExternalIPConnected = preferredPeerIP(c.ExternalIPConnected, senderInfo.ExternalIP)
	}
	c.nextReconnectRoom = senderInfo.NextReconnectRoom
	c.TotalNumberFolders = senderInfo.TotalNumberFolders
	// a reconnect offers the file list again, keep what the user already declined
	declined := make(map[string]bool)
	c.retainReceiveDestinations()
	for _, fi := range c.FilesToTransfer {
		if fi.declined {
			declined[path.Join(fi.FolderRemote, fi.Name)] = true
		}
	}
	c.FilesToTransfer, c.EmptyFoldersToTransfer, err = validateReceiveMetadata(senderInfo.FilesToTransfer, senderInfo.EmptyFoldersToTransfer)
	if err != nil {
		return true, err
	}
	c.warnSkippedSymlinks()
	for i, fi := range c.FilesToTransfer {
		c.FilesToTransfer[i].declined = declined[path.Join(fi.FolderRemote, fi.Name)]
	}
	if err = c.beginReceiveManifest(); err != nil {
		return true, err
	}
	if err = validateSendingTextOffer(senderInfo.SendingText, c.FilesToTransfer, c.EmptyFoldersToTransfer, c.TotalNumberFolders); err != nil {
		return true, err
	}
	c.Options.SendingText = senderInfo.SendingText
	c.TotalNumberOfContents = 0
	if c.FilesToTransfer != nil {
		for _, file := range c.FilesToTransfer {
			if file.skipReason == nil {
				c.TotalNumberOfContents++
			}
		}
	}
	if c.EmptyFoldersToTransfer != nil {
		c.TotalNumberOfContents += len(c.EmptyFoldersToTransfer)
	}

	log.Debugf("using hash algorithm: %s", c.Options.HashAlgorithm)
	if c.Options.NoCompress {
		log.Debug("disabling compression")
	}
	if c.Options.SendingText {
		c.Options.Stdout = true
	}

	fname := fmt.Sprintf("%d files", len(c.FilesToTransfer))
	folderName := fmt.Sprintf("%d folders", c.TotalNumberFolders)
	displayName := ""
	if len(c.FilesToTransfer) == 1 {
		displayName = c.FilesToTransfer[0].Name
		fname = quotedFilename(displayName, false)
	}
	totalSize := int64(0)
	for i, fi := range c.FilesToTransfer {
		if fi.skipReason == nil {
			totalSize += fi.Size
		}
		if len(fi.Name) > c.longestFilename {
			c.longestFilename = len(fi.Name)
		}
		if strings.HasPrefix(fi.Name, "croc-stdin-") && c.Options.SendingText {
			c.FilesToTransfer[i].Name, err = utils.RandomFileName()
			if err != nil {
				return
			}
		}
	}
	// check the totalSize does not exceed disk space
	// usage := diskusage.NewDiskUsage(".")
	// if usage.Available() < uint64(totalSize) {
	// 	return true, fmt.Errorf("not enough disk space")
	// }

	// c.spinner.Stop()
	action := "Accept"
	if c.Options.SendingText {
		action = "Display"
		fname = "text message"
		displayName = ""
	}
	required := !c.Options.NoPrompt || c.Options.Ask || senderInfo.Ask
	senderID := displayMachineID(senderInfo.MachineID)
	if required {
		output, colorEnabled := termui.Output(os.Stderr)
		if displayName != "" {
			fname = quotedFilename(displayName, colorEnabled)
		}
		choicePrompt := termui.PromptChoices("(Y/n)", colorEnabled)
		if c.Options.Ask || senderInfo.Ask {
			machID, _ := machineid.ID()
			fmt.Fprintf(output, "\rYour machine id is '%s'.\n%s %s (%s) from '%s'? %s ", displayMachineID(machID), action, fname, utils.ByteCountDecimal(totalSize), senderID, choicePrompt)
		} else {
			if c.TotalNumberFolders > 0 {
				fmt.Fprintf(output, "\r%s %s and %s (%s)? %s ", action, fname, folderName, utils.ByteCountDecimal(totalSize), choicePrompt)
			} else {
				fmt.Fprintf(output, "\r%s %s (%s)? %s ", action, fname, utils.ByteCountDecimal(totalSize), choicePrompt)
			}
		}
	} else {
		output, colorEnabled := termui.Output(os.Stderr)
		if displayName != "" {
			fname = quotedFilename(displayName, colorEnabled)
		}
		fmt.Fprintf(output, "\rReceiving %s (%s) \n", fname, utils.ByteCountDecimal(totalSize))
	}
	if required || c.Options.Prompt != nil {
		choice, errInput := c.answer(c.clientContext(), Question{
			Kind: QuestionAccept, Name: senderID, Required: required,
			Files: slices.Clone(c.FilesToTransfer), EmptyFolders: len(c.EmptyFoldersToTransfer),
		})
		choice = strings.ToLower(choice)
		if errors.Is(errInput, context.Canceled) || errors.Is(errInput, context.DeadlineExceeded) {
			return true, errInput
		}
		if errInput != nil || (choice != "" && choice != "y" && choice != "yes") {
			err = message.Send(c.connection(0), c.Key, message.Message{
				Type:    message.TypeError,
				Message: "refusing files",
			})
			if err != nil {
				return false, err
			}
			return true, fmt.Errorf("refused files")
		}
	}
	output, _ := termui.Output(os.Stderr)
	fmt.Fprintf(output, "\nReceiving (%s)\n", c.transferDirection())

	for i := 0; i < len(c.EmptyFoldersToTransfer); i += 1 {
		root, rootErr := c.receiveFilesystem()
		if rootErr != nil {
			return false, rootErr
		}
		_, errExists := root.Stat(c.EmptyFoldersToTransfer[i].FolderRemote)
		if os.IsNotExist(errExists) {
			err = c.createEmptyFolder(i)
			if err != nil {
				return
			}
		} else {
			dir, openErr := root.Open(c.EmptyFoldersToTransfer[i].FolderRemote)
			isEmpty := openErr == nil && isEmptyDir(dir)
			if !isEmpty {
				log.Debug("asking to overwrite")
				output, colorEnabled := termui.Output(os.Stderr)
				fmt.Fprintf(output, "\n%s already has some content in it. \nDo you want to %s it with an empty folder? %s ",
					termui.Filename(c.EmptyFoldersToTransfer[i].FolderRemote, colorEnabled),
					termui.Warning("overwrite", colorEnabled),
					termui.PromptChoices("(y/N)", colorEnabled),
				)
				choice, inputErr := c.answer(c.clientContext(), Question{Kind: QuestionOverwrite, Name: c.EmptyFoldersToTransfer[i].FolderRemote, Required: true})
				if errors.Is(inputErr, context.Canceled) || errors.Is(inputErr, context.DeadlineExceeded) {
					return false, inputErr
				}
				choice = strings.ToLower(choice)
				if choice == "y" || choice == "yes" {
					err = c.createEmptyFolder(i)
					if err != nil {
						return
					}
				}
			}
		}
	}

	// if no files are to be transferred, then we can end the file transfer process
	if c.FilesToTransfer == nil {
		c.updateLifecycle(func(state *transferLifecycle) {
			state.Successful = true
			state.RecipientRequested = true
			state.FileTransferred = true
		})
		c.tailcat.terminal.Store(true)
		c.markTransferStarted()
		errStopTransfer := message.Send(c.connection(0), c.Key, message.Message{
			Type: message.TypeFinished,
		})
		if errStopTransfer != nil {
			err = errStopTransfer
		}
	}
	log.Debug(c.FilesToTransfer)
	c.updateLifecycle(func(state *transferLifecycle) { state.FileInfoTransferred = true })
	c.markStartup("file-metadata-ready")
	return
}

func (c *Client) processMessagePake(m message.Message, attempt *transferAttemptState) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if c.stop.gui {
				log.Errorf("panic: %v", r)
				c.stop.Cancel()
			} else {
				panic(r)
			}
		}
	}()
	log.Debug("received pake payload")
	if !c.Options.IsSender {
		c.setReceiveStatus(receiveStatusAuthenticatingCode)
	}
	if handled, selectErr := c.selectPeerPake(m); handled || selectErr != nil {
		return selectErr
	}
	if err := c.requireTransferPakeVersion(m.Version); err != nil {
		return err
	}
	if c.transferPakeMode() == pakekey.ModePQ {
		return c.processMessagePQ(m)
	}
	c.recordPeerFeatures(m.Features)
	if c.pakeConfirmationPending || c.Key != nil {
		return pakeHandshakeError{err: fmt.Errorf("unexpected duplicate PAKE payload")}
	}

	var salt []byte
	if c.Options.IsSender {
		// initialize curve based on the recipient's choice
		c.pakeCurve = string(m.Bytes2)
		log.Debugf("using curve %s", c.pakeCurve)
		c.Pake, err = pakekey.Init(
			[]byte(c.pakePassphrase),
			1,
			c.pakeCurve,
			pakekey.PurposeTransfer,
			c.Options.RoomName,
		)
		if err != nil {
			log.Error(err)
			return pakeHandshakeError{err: err}
		}

		// update the pake
		c.pakeInitiator = append([]byte(nil), m.Bytes...)
		err = c.Pake.Update(m.Bytes)
		if err != nil {
			return pakeHandshakeError{err: err}
		}
		c.pakeResponder = append([]byte(nil), c.Pake.Bytes()...)

		// generate salt and send it back to recipient
		log.Debug("generating salt")
		salt = make([]byte, pakekey.SaltSize)
		if _, rerr := rand.Read(salt); rerr != nil {
			log.Errorf("can't generate random numbers: %v", rerr)
			return pakeHandshakeError{err: rerr}
		}
		if err = c.derivePakeKeys(salt); err != nil {
			return pakeHandshakeError{err: err}
		}
		c.pakeConfirmationPending = true
		log.Debug("sender sending pake+salt")
		err = message.Send(c.connection(0), nil, message.Message{
			Type:     message.TypePAKE,
			Version:  pakekey.ProtocolVersion,
			Bytes:    c.pakeResponder,
			Bytes2:   salt,
			Features: c.pakeFeatures(),
		})
		if err != nil {
			return pakeHandshakeError{err: err}
		}
	} else {
		if len(c.pakeInitiator) == 0 || c.pakeCurve == "" {
			return pakeHandshakeError{err: fmt.Errorf("PAKE response arrived before initialization")}
		}
		if len(m.Bytes2) != pakekey.SaltSize {
			return pakeHandshakeError{err: fmt.Errorf("invalid PAKE salt length %d", len(m.Bytes2))}
		}
		c.pakeResponder = append([]byte(nil), m.Bytes...)
		err = c.Pake.Update(m.Bytes)
		if err != nil {
			return pakeHandshakeError{err: err}
		}
		salt = append([]byte(nil), m.Bytes2...)
		if err = c.derivePakeKeys(salt); err != nil {
			return pakeHandshakeError{err: err}
		}
		c.pakeConfirmationPending = true
		err = message.Send(c.connection(0), nil, message.Message{
			Type:    message.TypePAKEConfirm,
			Version: pakekey.ProtocolVersion,
			Bytes:   c.pakeKeys.ConfirmationA,
		})
		if err != nil {
			return pakeHandshakeError{err: err}
		}
	}
	return nil
}

func (c *Client) derivePakeKeys(salt []byte) error {
	sharedKey, err := c.Pake.SessionKey()
	if err != nil {
		return err
	}
	c.pakeKeys, err = pakekey.Derive(sharedKey, pakekey.Context{
		Purpose:   pakekey.PurposeTransfer,
		Room:      c.Options.RoomName,
		Curve:     c.pakeCurve,
		Initiator: c.pakeInitiator,
		Responder: c.pakeResponder,
		Salt:      salt,
	})
	if err != nil {
		return err
	}
	return nil
}

func (c *Client) processMessagePakeConfirm(m message.Message, attempt *transferAttemptState) error {
	if err := c.requireTransferPakeVersion(m.Version); err != nil {
		return err
	}
	if c.transferPakeMode() == pakekey.ModePQ && (len(m.Bytes2) != 0 || len(m.Features) != 0 || m.Num != 0 || m.Message != "") {
		return pakeHandshakeError{err: fmt.Errorf("invalid PQ key confirmation frame")}
	}
	if !c.pakeConfirmationPending || len(c.pakeKeys.EncryptionKey) == 0 || c.Key != nil {
		return pakeHandshakeError{err: fmt.Errorf("unexpected PAKE confirmation")}
	}

	if c.Options.IsSender {
		if !pakekey.Confirm(c.pakeKeys.ConfirmationA, m.Bytes) {
			return pakeHandshakeError{err: fmt.Errorf("recipient PAKE confirmation failed")}
		}
		if err := message.Send(c.connection(0), nil, message.Message{
			Type:    message.TypePAKEConfirm,
			Version: c.transferPakeVersion(),
			Bytes:   c.pakeKeys.ConfirmationB,
		}); err != nil {
			return pakeHandshakeError{err: err}
		}
	} else if !pakekey.Confirm(c.pakeKeys.ConfirmationB, m.Bytes) {
		return pakeHandshakeError{err: fmt.Errorf("sender PAKE confirmation failed")}
	}

	c.Key = append([]byte(nil), c.pakeKeys.EncryptionKey...)
	dataAEAD, err := crypt.NewAESGCM(c.Key)
	if err != nil {
		return pakeHandshakeError{err: err}
	}
	c.dataAEAD = dataAEAD
	if attempt != nil {
		attempt.sas.root = c.pakeKeys.SASRoot
		attempt.sas.sessionID = c.pakeKeys.SessionID
	}
	c.pakeKeys = pakekey.Keys{}
	c.pakeConfirmationPending = false
	log.Debugf("peer PAKE confirmed using %s", c.transferPakeMode())
	c.markStartup("peer-pake-complete")
	return c.beginSAS(attempt)
}

func (c *Client) activateRelayDataChannels(attempt *transferAttemptState) (err error) {
	limit := min(len(c.Options.RelayPorts), 8)
	indices := make([]int, limit)
	for i := range indices {
		indices[i] = i
	}
	if err := c.openRelayChannels(attempt, indices, !c.Options.IsSender); err != nil {
		return err
	}
	c.selectedDataTransport.Store(selectedTransportRelay)
	attempt.finishTailcatSetup()
	return c.finishDataTransportActivation()
}

func (c *Client) openRelayDataChannels(attempt *transferAttemptState, indices []int, startReceive bool) (err error) {
	var wg sync.WaitGroup
	relayControlAddress, relayCapability := c.currentRelayControlRoute()
	if relayControlAddress == "" {
		relayControlAddress = c.Options.RelayAddress
	}
	relayControlAddress = normalizeRelayAddress(relayControlAddress)
	relayHost, _, err := net.SplitHostPort(relayControlAddress)
	if err != nil {
		return fmt.Errorf("bad relay address %s: %w", relayControlAddress, err)
	}

	errc := make(chan error, len(indices))
	wg.Add(len(indices))
	for _, index := range indices {
		if index < 0 || index >= len(c.Options.RelayPorts) || index >= 8 {
			wg.Done()
			errc <- fmt.Errorf("invalid relay data index %d", index)
			continue
		}
		log.Debugf("port: [%s]", c.Options.RelayPorts[index])
		go func(j int) {
			defer wg.Done()
			server := net.JoinHostPort(relayHost, c.Options.RelayPorts[j])
			log.Debugf("connecting to %s", server)
			dataConn, _, _, fast, connErr := tcp.ConnectToTCPServerWithCapabilityContext(
				c.stop.ctx,
				server,
				c.Options.RelayPassword,
				fmt.Sprintf("%s-%d", c.Options.RoomName, j),
				relayCapability,
			)
			if connErr != nil {
				errc <- connErr
				return
			}
			attempt.dataMu.Lock()
			if attempt.dataClosed {
				attempt.dataMu.Unlock()
				dataConn.Close()
				return
			}
			installed := c.installRelayDataConnection(j+1, dataConn)
			attempt.dataMu.Unlock()
			if !installed {
				return
			}
			log.Debugf("connected to %s", server)
			if fast {
				log.Debugf("used fast relay admission on data port %d", j)
			}
			if startReceive && !c.Options.IsSender {
				c.startReceiveData(j, dataConn, attempt)
			} else if c.Options.IsSender {
				c.startLateSenderWorker(dataConn, attempt)
			}
		}(index)
	}
	wg.Wait()
	close(errc)
	for connectErr := range errc {
		if connectErr != nil {
			return fmt.Errorf("%w: could not connect transfer ports: %v", ErrRelayConnection, connectErr)
		}
	}
	return nil
}

type tailcatListenResult struct {
	listener tailcatDataListener
	err      error
}

type tailcatDialResult struct {
	bundle *tailcatDataBundle
	err    error
}

func (c *Client) advertisedExternalIP() string {
	localIPs, _ := utils.GetLocalIPs()
	return preferredPublicIP(c.ExternalIP, localIPs)
}

func (c *Client) sendExternalIP() error {
	log.Debug("sending external IP")
	return message.Send(c.connection(0), c.Key, message.Message{
		Type:    message.TypeExternalIP,
		Message: c.advertisedExternalIP(),
		Bytes:   c.pakeResponder,
	})
}

func (c *Client) finishDataTransportActivation() error {
	if !c.peerInlineMetadata {
		if !c.Options.IsSender {
			return c.sendExternalIP()
		}
		return nil
	}
	log.Debug("peer endpoint metadata will use existing transfer messages")
	c.updateLifecycle(func(state *transferLifecycle) { state.ChannelSecured = true })
	c.markStartup("transport-ready")
	if !c.Options.IsSender {
		c.setReceiveStatus(receiveStatusWaitingForFileList)
	}
	return nil
}

func (c *Client) processExternalIP(m message.Message) (done bool, err error) {
	log.Debug("received encrypted external endpoint metadata")
	if c.Options.IsSender {
		c.waitForExternalIP()
		localIPs, _ := utils.GetLocalIPs()
		advertisedIP := preferredPublicIP(c.ExternalIP, localIPs)
		log.Debugf("advertising public IP: %s", advertisedIP)
		err = message.Send(c.connection(0), c.Key, message.Message{
			Type:    message.TypeExternalIP,
			Message: advertisedIP,
		})
		if err != nil {
			return true, err
		}
	}
	c.ExternalIPConnected = preferredPeerIP(c.ExternalIPConnected, m.Message)
	log.Debug("peer endpoint metadata exchange completed")
	c.updateLifecycle(func(state *transferLifecycle) { state.ChannelSecured = true })
	c.markStartup("transport-ready")
	if !c.Options.IsSender {
		c.setReceiveStatus(receiveStatusWaitingForFileList)
	}
	return
}

func (c *Client) processMessage(payload []byte, attempt *transferAttemptState) (done bool, err error) {
	m, err := message.Decode(c.Key, payload)
	if err != nil {
		err = fmt.Errorf("problem with decoding: %w", err)
		log.Debug(err)
		return
	}

	// Only PAKE setup and confirmation messages may be unencrypted.
	if m.Type != message.TypePAKE && m.Type != message.TypePAKEConfirm && m.Type != message.TypePAKESelect && c.Key == nil {
		err = fmt.Errorf("unencrypted communication rejected")
		done = true
		return
	}

	if attempt != nil && attempt.sas.started && !attempt.sas.complete {
		switch m.Type {
		case message.TypeSASInit, message.TypeSASReveal, message.TypeSASResult, message.TypeError:
		default:
			return true, errors.New("transfer message before SAS verification completed")
		}
	}

	if c.bundleState().lifecycle.ActiveID != 0 {
		switch m.Type {
		case message.TypeFinished, message.TypeRecipientReady, message.TypeCloseSender, message.TypeCloseRecipient:
			return false, errors.New("legacy transfer message during active bundle")
		}
	}
	switch m.Type {
	case message.TypeSASInit, message.TypeSASReveal, message.TypeSASResult:
		err = c.processSASMessage(m, attempt)
	case message.TypeBundleRequest, message.TypeBundleOffer, message.TypeBundleReady, message.TypeBundleDone, message.TypeBundleClosed:
		err = bundleVisibleError(c.processBundleMessage(m, attempt))
	case message.TypeFinished:
		err = message.Send(c.connection(0), c.Key, message.Message{
			Type: message.TypeFinished,
		})
		done = true
		c.updateLifecycle(func(state *transferLifecycle) { state.Successful = true })
		c.tailcat.terminal.Store(true)
		return
	case message.TypePAKESelect:
		err = c.processMessagePakeSelect(m)
	case message.TypePAKE:
		err = c.processMessagePake(m, attempt)
		if err != nil {
			log.Debug(err)
		}
	case message.TypePAKEConfirm:
		err = c.processMessagePakeConfirm(m, attempt)
		if err != nil {
			log.Debug(err)
		}
	case message.TypeTailcatOffer:
		err = c.processTailcatOffer(m, attempt)
	case message.TypeTailcatStatus:
		err = c.processUnexpectedTailcatStatus(m)
	case message.TypeTransportSelect:
		err = c.processTransportSelect(m, attempt)
	case message.TypeExternalIP:
		done, err = c.processExternalIP(m)
	case message.TypeError:
		// c.spinner.Stop()
		log.Trace("Peer initiates interruption of my loops and goroutines")
		c.stop.Cancel()
		fmt.Print("\r")
		err = fmt.Errorf("peer error: %s", m.Message)
		return true, err
	case message.TypeFileInfo:
		done, err = c.processMessageFileInfo(m)
	case message.TypeFileInfoStart:
		err = c.processMessageFileInfoStart(m)
	case message.TypeFileInfoBatch:
		err = c.processMessageFileInfoBatch(m)
	case message.TypeFileInfoEnd:
		done, err = c.processMessageFileInfoEnd(m)
	case message.TypeFilePrepared:
		err = c.processMessageFilePrepared(m)
	case message.TypeExactHashRequest:
		err = c.processExactHashRequest(m)
	case message.TypeExactHashResult:
		err = c.processExactHashResult(m)
	case message.TypeRelayStandby:
		err = c.processRelayStandby(attempt)
	case message.TypeRelayRamp:
		err = c.processRelayRamp(attempt)
	case message.TypeRecipientReady:
		var remoteFile RemoteFileRequest
		err = json.Unmarshal(m.Bytes, &remoteFile)
		if err != nil {
			return
		}
		if remoteFile.FilesToTransferCurrentNum < 0 || remoteFile.FilesToTransferCurrentNum >= len(c.FilesToTransfer) {
			err = fmt.Errorf("invalid recipient file index %d", remoteFile.FilesToTransferCurrentNum)
			return
		}
		c.peerReconnectVersion = remoteFile.ReconnectVersion
		c.peerPerFileCompression = supportsFeature(remoteFile.Features, perFileCompressionFeature)
		if c.peerInlineMetadata {
			c.ExternalIPConnected = preferredPeerIP(c.ExternalIPConnected, remoteFile.ExternalIP)
		}
		c.FilesToTransferCurrentNum = remoteFile.FilesToTransferCurrentNum
		c.CurrentFileChunkRanges = remoteFile.CurrentFileChunkRanges
		c.CurrentFileChunkCount = utils.ChunkRangesCount(
			c.CurrentFileChunkRanges,
			c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
			models.TCP_BUFFER_SIZE/2,
		)
		log.Debugf("current file has %d requested chunks", c.CurrentFileChunkCount)
		c.updateLifecycle(func(state *transferLifecycle) { state.RecipientRequested = true })
		c.markTransferStarted()

		if c.Options.Ask {
			output, colorEnabled := termui.Output(os.Stderr)
			receiverID := displayMachineID(remoteFile.MachineID)
			fmt.Fprintf(output, "Send to machine '%s'? %s ",
				receiverID,
				termui.PromptChoices("(Y/n)", colorEnabled),
			)
			choice, errInput := c.answer(c.clientContext(), Question{Kind: QuestionSend, Name: receiverID, Required: true})
			choice = strings.ToLower(choice)
			if errors.Is(errInput, context.Canceled) || errors.Is(errInput, context.DeadlineExceeded) {
				done = true
				err = errInput
				return
			}
			if errInput != nil || (choice != "" && choice != "y" && choice != "yes") {
				err = message.Send(c.connection(0), c.Key, message.Message{
					Type:    message.TypeError,
					Message: "refusing files",
				})
				done = true
				return
			}
		}
	case message.TypeCloseSender:
		c.finishProgress()
		log.Debug("close-sender received...")
		c.updateLifecycle(func(state *transferLifecycle) {
			state.FileTransferred = false
			state.RecipientRequested = false
		})
		log.Debug("sending close-recipient")
		err = message.Send(c.connection(0), c.Key, message.Message{
			Type: message.TypeCloseRecipient,
		})
	case message.TypeCloseRecipient:
		c.updateLifecycle(func(state *transferLifecycle) {
			state.FileTransferred = false
			state.RecipientRequested = false
		})
	}
	if err != nil {
		log.Debugf("got error from processing message: %v", c.redactError(err))
		return
	}
	err = c.updateState(attempt)
	if err != nil {
		log.Debugf("got error from updating state: %v", c.redactError(err))
		return
	}
	return
}

func (c *Client) updateIfSenderChannelSecured() (err error) {
	state := c.lifecycleSnapshot()
	if c.Options.IsSender && state.ChannelSecured && !state.FileInfoTransferred {
		if err := c.waitForFilesReady(c.stop.ctx); err != nil {
			return err
		}
		if failure, ok := c.preparationErr.Load().(preparationFailure); ok {
			return failure.err
		}
		if err := c.finalizeHashNegotiation(); err != nil {
			return err
		}
		machID, _ := machineid.ID()
		nextReconnectRoom := ""
		externalIP := ""
		if c.peerInlineMetadata {
			externalIP = c.advertisedExternalIP()
		}
		if c.reconnectVersion >= ReconnectVersion {
			nextReconnectRoom, err = generateReconnectRoom()
			if err != nil {
				return
			}
			c.nextReconnectRoom = nextReconnectRoom
		}
		err = c.sendSenderInfo(SenderInfo{
			FilesToTransfer:        c.FilesToTransfer,
			EmptyFoldersToTransfer: c.EmptyFoldersToTransfer,
			MachineID:              machID,
			ExternalIP:             externalIP,
			Ask:                    c.Options.Ask,
			TotalNumberFolders:     c.TotalNumberFolders,
			SendingText:            c.Options.SendingText,
			NoCompress:             c.Options.NoCompress,
			HashAlgorithm:          c.Options.HashAlgorithm,
			ReconnectVersion:       c.reconnectVersion,
			NextReconnectRoom:      nextReconnectRoom,
			Features:               c.senderManifestFeatures(),
			BundleLimits:           c.senderBundleLimits(),
		})
		if err != nil {
			log.Error(err)
			return
		}

		c.updateLifecycle(func(state *transferLifecycle) { state.FileInfoTransferred = true })
		if c.progressiveHashActive() {
			c.startRemainingFilePreparation()
		}
	}
	return
}

// The control owner holds receiveMutex while installing the next file handle.
func (c *Client) recipientInitializeFile() (err error) {
	// start initiating the process to receive a new file
	log.Debugf("working on file %d", c.FilesToTransferCurrentNum)

	// recipient sets the file
	folderRemote, pathToFile, err := normalizeReceiveFilePath(
		c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote,
		c.FilesToTransfer[c.FilesToTransferCurrentNum].Name,
	)
	if err != nil {
		return
	}
	c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote = folderRemote
	c.FilesToTransfer[c.FilesToTransferCurrentNum].Name = path.Base(pathToFile)
	folderForFile, _ := filepath.Split(pathToFile)
	folderForFileBase := filepath.Base(folderForFile)
	root, err := c.receiveFilesystem()
	if err != nil {
		return err
	}
	if folderForFileBase != "." && folderForFileBase != "" {
		if err := root.MkdirAll(folderForFile, os.ModePerm); err != nil {
			log.Errorf("can't create %s: %v", folderForFile, err)
			return err
		}
	}
	var errOpen error
	c.CurrentFile, errOpen = root.OpenFile(
		pathToFile,
		os.O_RDWR, 0o666)
	var truncate bool // default false
	c.CurrentFileChunkRanges = []int64{}
	if errOpen == nil {
		stat, _ := c.CurrentFile.Stat()
		truncate = stat.Size() != c.FilesToTransfer[c.FilesToTransferCurrentNum].Size
		if !truncate {
			// recipient requests the file and chunks (if empty, then should receive all chunks)
			// TODO: determine the missing chunks
			c.CurrentFileChunkRanges = utils.MissingChunksFile(
				c.CurrentFile,
				c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
				models.TCP_BUFFER_SIZE/2,
			)
		}
	} else {
		c.CurrentFile, errOpen = root.OpenFile(pathToFile, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
		if errOpen != nil {
			errOpen = fmt.Errorf("could not create %s: %w", pathToFile, errOpen)
			log.Error(errOpen)
			return errOpen
		}
		errChmod := c.CurrentFile.Chmod(c.FilesToTransfer[c.FilesToTransferCurrentNum].Mode.Perm())
		if errChmod != nil {
			log.Error(errChmod)
		}
		truncate = true
	}
	if truncate {
		err := c.CurrentFile.Truncate(c.FilesToTransfer[c.FilesToTransferCurrentNum].Size)
		if err != nil {
			err = fmt.Errorf("could not truncate %s: %w", pathToFile, err)
			log.Error(err)
			return err
		}
	}
	c.FilesToTransfer[c.FilesToTransferCurrentNum].written = true
	return
}

func (c *Client) recipientGetFileReady(finished bool) (err error) {
	if finished {
		// TODO: do the last finishing stuff
		log.Debug("finished")
		err = message.Send(c.connection(0), c.Key, message.Message{
			Type: message.TypeFinished,
		})
		if err != nil {
			return
		}
		c.updateLifecycle(func(state *transferLifecycle) { state.Successful = true })
		c.tailcat.terminal.Store(true)
		c.FilesHasFinished[c.FilesToTransferCurrentNum] = struct{}{}
		return
	}

	c.receiveMutex.Lock()
	err = c.recipientInitializeFile()
	if err == nil {
		c.TotalSent = 0
		c.TotalChunksTransferred = 0
		c.CurrentFileIsClosed = false
	}
	c.receiveMutex.Unlock()
	if err != nil {
		return err
	}
	machID, _ := machineid.ID()
	externalIP := ""
	if c.peerInlineMetadata {
		externalIP = c.advertisedExternalIP()
	}
	bRequest, _ := json.Marshal(RemoteFileRequest{
		CurrentFileChunkRanges:    c.CurrentFileChunkRanges,
		FilesToTransferCurrentNum: c.FilesToTransferCurrentNum,
		MachineID:                 machID,
		ExternalIP:                externalIP,
		ReconnectVersion:          c.reconnectVersion,
		Features:                  []string{perFileCompressionFeature},
	})
	c.CurrentFileChunkCount = utils.ChunkRangesCount(
		c.CurrentFileChunkRanges,
		c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
		models.TCP_BUFFER_SIZE/2,
	)

	if !finished {
		// setup the progressbar
		c.setBar()
	}

	log.Debugf("sending recipient ready with %d chunks", c.CurrentFileChunkCount)
	c.markStartup("recipient-ready")
	err = message.Send(c.connection(0), c.Key, message.Message{
		Type:  message.TypeRecipientReady,
		Bytes: bRequest,
	})
	if err != nil {
		return
	}
	c.updateLifecycle(func(state *transferLifecycle) { state.RecipientRequested = true })
	c.markTransferStarted()
	return
}

func formatDescription(description string) string {
	return termui.FitProgressDescription(description)
}

func (c *Client) createEmptyFileAndFinish(fileInfo FileInfo, i int) (err error) {
	log.Debugf("touching file with folder / name")
	folderRemote, pathToFile, err := normalizeReceiveFilePath(fileInfo.FolderRemote, fileInfo.Name)
	if err != nil {
		return
	}
	fileInfo.FolderRemote = folderRemote
	fileInfo.Name = path.Base(pathToFile)
	root, err := c.receiveFilesystem()
	if err != nil {
		return err
	}
	if err = root.MkdirAll(fileInfo.FolderRemote, os.ModePerm); err != nil {
		log.Error(err)
		return err
	}
	if fileInfo.Symlink != "" {
		if err = validateReceiveSymlinkTarget(fileInfo.FolderRemote, fileInfo.Symlink); err != nil {
			return
		}
		log.Debug("creating symlink")
		// remove symlink if it exists
		if _, errExists := root.Lstat(pathToFile); errExists == nil {
			if err = root.Remove(pathToFile); err != nil {
				return err
			}
		}
		err = root.Symlink(fileInfo.Symlink, pathToFile)
		if err != nil {
			return
		}
	} else {
		emptyFile, errCreate := root.OpenFile(pathToFile, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
		if errCreate != nil {
			log.Error(errCreate)
			err = errCreate
			return
		}
		if errChmod := emptyFile.Chmod(fileInfo.Mode.Perm()); errChmod != nil {
			log.Error(errChmod)
		}
		emptyFile.Close()
	}
	// setup the progressbar
	description := fmt.Sprintf("%-*s", c.longestFilename, c.FilesToTransfer[i].Name)
	if len(c.FilesToTransfer) == 1 {
		description = c.FilesToTransfer[i].Name
		// description = ""
	} else {
		description = " " + description
	}
	c.setProgressBar(c.newProgressBar(1, formatDescription(description), 0))
	c.finishProgress()
	c.FilesToTransfer[i].written = true
	return
}

// In particular, --stdout cleanup must never remove a skipped or unchanged file.
func (c *Client) receiverWroteFile(index int) bool {
	return index >= 0 && index < len(c.FilesToTransfer) && c.FilesToTransfer[index].written
}

var receiveFileHash = utils.HashOpenFileCtx
var receiveOverwriteInput = utils.GetInputContext

// hashReceiveFile hashes name, a path in the receive folder, through the
// receive root, so it reads the same file croc writes even if the folder is
// replaced on disk.
func (c *Client) hashReceiveFile(ctx context.Context, name string, algorithm string, hash func(context.Context, *os.File, string, ...bool) ([]byte, error)) ([]byte, error) {
	root, err := c.receiveFilesystem()
	if err != nil {
		return nil, err
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return hash(ctx, f, algorithm, !c.Options.SendingText)
}

func (c *Client) askReceiveOverwrite(ctx context.Context, root *receivefs.Root, fileInfo FileInfo, resumable bool) (bool, error) {
	action := "Overwrite"
	promptDetail := ""
	promptSpacing := " "
	if resumable {
		var missingRanges []int64 // nil counts every chunk as missing, as for a file that cannot be opened
		if existing, err := root.Open(path.Join(fileInfo.FolderRemote, fileInfo.Name)); err == nil {
			missingRanges = utils.MissingChunksFile(existing, fileInfo.Size, models.TCP_BUFFER_SIZE/2)
			existing.Close()
		}
		missingBytes := utils.ChunkRangesBytes(
			missingRanges,
			fileInfo.Size,
			models.TCP_BUFFER_SIZE/2,
		)
		percentDone := 100 - float64(missingBytes)/float64(fileInfo.Size)*100
		if percentDone < 99 {
			action = "Resume"
			promptDetail = fmt.Sprintf(" (%2.1f%%)", percentDone)
			promptSpacing = "   "
		}
	}

	log.Debug("asking to overwrite")
	output, colorEnabled := termui.Output(os.Stderr)
	styledAction := termui.Warning(action, colorEnabled)
	styledChoice := termui.PromptChoices("(y/N)", colorEnabled)
	if action == "Resume" {
		styledAction = action
	}
	destination := path.Join(fileInfo.FolderRemote, fileInfo.Name)
	fmt.Fprintf(output, "\n%s %s%s? %s%s(use --overwrite to omit) ",
		styledAction,
		quotedFilename(destination, colorEnabled),
		promptDetail,
		styledChoice,
		promptSpacing,
	)
	read := receiveOverwriteInput
	if c.Options.Prompt != nil {
		read = func(ctx context.Context, _ string) (string, error) {
			return c.answer(ctx, Question{Kind: QuestionOverwrite, Name: destination, Required: true})
		}
	}
	choice, inputErr := read(ctx, "")
	if errors.Is(inputErr, context.Canceled) || errors.Is(inputErr, context.DeadlineExceeded) {
		return false, inputErr
	}
	choice = strings.ToLower(choice)
	if choice != "y" && choice != "yes" {
		fmt.Fprintf(output, "Skipping %s\n", quotedFilename(destination, colorEnabled))
		return false, nil
	}
	return true, nil
}

func (c *Client) updateIfRecipientHasFileInfo() (err error) {
	state := c.lifecycleSnapshot()
	if c.bundleState().lifecycle.ActiveID != 0 {
		return nil
	}
	if c.Options.IsSender || !state.FileInfoTransferred || state.RecipientRequested {
		return
	}
	if c.bundleSessionEligible() {
		return c.requestNextBundleUnit()
	}
	for i, file := range c.FilesToTransfer {
		if i < c.FilesToTransferCurrentNum {
			continue
		}
		decision, err := c.preflightReceiveFile(i)
		if err != nil {
			return err
		}
		if decision.pending {
			return nil
		}
		if !decision.requested {
			continue
		}
		file = c.FilesToTransfer[i]
		if file.Size == 0 || file.Symlink != "" {
			if err := c.createEmptyFileAndFinish(file, i); err != nil {
				return err
			}
			c.FilesHasFinished[i] = struct{}{}
			c.numberOfTransferredFiles++
			continue
		}
		c.FilesToTransferCurrentNum = i
		c.numberOfTransferredFiles++
		folder, _ := filepath.Split(file.FolderRemote)
		if folder != c.LastFolder && !c.Options.SendingText && folder != "./" {
			output, color := termui.Output(os.Stderr)
			fmt.Fprintf(output, "\r%s\n", termui.Filename(folder, color))
		}
		c.LastFolder = folder
		return c.recipientGetFileReady(false)
	}
	return c.recipientGetFileReady(true)
}

func (c *Client) fmtPrintUpdate() {
	c.finishedNum++
	if display := c.progressDisplaySnapshot(); display != nil {
		display.completeFile(c.finishedNum)
		return
	}
	if c.TotalNumberOfContents > 1 {
		output, colorEnabled := termui.Output(os.Stderr)
		fmt.Fprintln(output, termui.Success(fmt.Sprintf(" %d/%d", c.finishedNum, c.TotalNumberOfContents), colorEnabled))
	} else {
		fmt.Fprintf(os.Stderr, "\n")
	}
}

func (c *Client) updateState(attempt *transferAttemptState) (err error) {
	err = c.updateIfSenderChannelSecured()
	if err != nil {
		return
	}

	err = c.updateIfRecipientHasFileInfo()
	if err != nil {
		return
	}

	state := c.lifecycleSnapshot()
	if c.Options.IsSender && state.RecipientRequested && !state.FileTransferred {
		log.Debug("start sending data!")

		c.startSendProgress()

		c.updateLifecycle(func(state *transferLifecycle) { state.FileTransferred = true })
		c.markTransferStarted()
		// setup the progressbar
		c.setBar()
		c.mutex.Lock()
		c.TotalSent = 0
		c.mutex.Unlock()
		c.CurrentFileIsClosed = false
		log.Debug("beginning sending comms")
		pathToFile := path.Join(
			c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderSource,
			c.FilesToTransfer[c.FilesToTransferCurrentNum].Name,
		)
		if err = c.validateSourceUnchanged(c.FilesToTransferCurrentNum); err != nil {
			return err
		}
		c.fread, err = os.Open(pathToFile)
		c.numfinished = 0
		if err != nil {
			return
		}
		c.startSenderChunkQueue(attempt, c.fread)
	}
	return
}

func (c *Client) setBar() {
	description := fmt.Sprintf("%-*s", c.longestFilename, c.FilesToTransfer[c.FilesToTransferCurrentNum].Name)
	folder, _ := filepath.Split(c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote)
	if folder == "./" {
		description = c.FilesToTransfer[c.FilesToTransferCurrentNum].Name
	} else if !c.Options.IsSender {
		description = " " + description
	}
	c.setProgressBar(c.newProgressBar(
		c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
		formatDescription(description),
		100*time.Millisecond,
	))
	byteToDo := utils.ChunkRangesBytes(
		c.CurrentFileChunkRanges,
		c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
		models.TCP_BUFFER_SIZE/2,
	)
	if byteToDo > 0 {
		bytesDone := c.FilesToTransfer[c.FilesToTransferCurrentNum].Size - byteToDo
		log.Debug(byteToDo)
		log.Debug(c.FilesToTransfer[c.FilesToTransferCurrentNum].Size)
		log.Debug(bytesDone)
		if bytesDone > 0 {
			c.addProgress(bytesDone)
		}
	}
}

func (c *Client) receiveData(i int, dataConn *comm.Comm, attempt *transferAttemptState) {
	defer func() {
		if r := recover(); r != nil {
			attempt.report(fmt.Errorf("receive data panic: %v", r))
		}
	}()
	log.Tracef("%d receiving data", i)
	var receiveBuffer []byte
	var decompressedBuffer []byte
	for {
		data, err := dataConn.ReceiveInto(receiveBuffer)
		if err != nil {
			if c.selectedDataTransport.Load() == selectedTransportTailcat && c.tailcat.terminal.Load() && tailcattransport.IsExpectedClose(err) {
				return
			}
			if c.ctxErr() == nil {
				if c.activeTransferStarted() {
					attempt.report(transferDisconnectError{err: err})
				} else if c.selectedDataTransport.Load() == selectedTransportTailcat {
					attempt.report(c.tailcatError("data connection", err, ""))
				}
			}
			return
		}
		receiveBuffer = data
		if bytes.Equal(data, []byte{1}) {
			log.Trace("got ping")
			continue
		}

		if c.dataAEAD == nil {
			attempt.report(fmt.Errorf("data cipher is not initialized"))
			return
		}
		data, err = crypt.DecryptAEADInPlace(data, c.dataAEAD)
		if err != nil {
			attempt.report(err)
			return
		}
		c.markStartup("first-decrypted-data-byte")
		if unit := attempt.bundles.receive.Load(); unit != nil {
			if unit.compressed {
				data, err = compress.DecompressTo(decompressedBuffer, data, maxDecompressedChunkSize)
				if err != nil {
					attempt.report(err)
					return
				}
				decompressedBuffer = data
			}
			if err = unit.accept(data, attempt); err != nil {
				attempt.report(err)
				return
			}
			continue
		}
		if c.currentFileUsesCompression() {
			data, err = compress.DecompressTo(decompressedBuffer, data, maxDecompressedChunkSize)
			if err != nil {
				attempt.report(fmt.Errorf("decompress data chunk: %w", err))
				return
			}
			decompressedBuffer = data
		}
		if len(data) < 9 || len(data) > maxDecompressedChunkSize {
			attempt.report(fmt.Errorf("invalid data chunk size: %d", len(data)))
			return
		}

		// get position
		position := binary.LittleEndian.Uint64(data[:8])
		fileSize := c.FilesToTransfer[c.FilesToTransferCurrentNum].Size
		if err = chunkFits(fileSize, position, len(data)-8); err != nil {
			attempt.report(fmt.Errorf("invalid data chunk bounds: %w", err))
			return
		}
		positionInt64 := int64(position)

		c.receiveMutex.Lock()
		if c.CurrentFileIsClosed || c.CurrentFile == nil {
			c.receiveMutex.Unlock()
			log.Tracef("was closed %d", i)
			return
		}
		if err := c.ctxErr(); err != nil {
			c.CurrentFileIsClosed = true
			file := c.CurrentFile
			c.receiveMutex.Unlock()
			log.Tracef("stopping: %v", err)
			if err := file.Close(); err != nil {
				log.Tracef("closing %s: %v", file.Name(), err)
			} else {
				log.Tracef("Successful closing %s", file.Name())
			}
			log.Tracef("sending close-sender")
			if sendErr := message.Send(c.connection(0), c.Key, message.Message{
				Type: message.TypeCloseSender,
			}); sendErr != nil {
				log.Tracef("sending close-sender: %v", sendErr)
			}
			return
		}
		receiveFile := c.CurrentFile
		c.receiveMutex.Unlock()

		// os.File supports concurrent WriteAt calls. Keep disk I/O outside the
		// state lock so all relay connections can write in parallel.
		_, err = receiveFile.WriteAt(data[8:], positionInt64)
		if err != nil {
			attempt.report(err)
			return
		}

		c.receiveMutex.Lock()
		if c.CurrentFileIsClosed || c.CurrentFile != receiveFile {
			c.receiveMutex.Unlock()
			return
		}
		c.TotalSent += int64(len(data[8:]))
		c.TotalChunksTransferred++
		finished := c.TotalChunksTransferred == c.CurrentFileChunkCount ||
			c.TotalSent == c.FilesToTransfer[c.FilesToTransferCurrentNum].Size
		if finished {
			c.CurrentFileIsClosed = true
		}
		c.receiveMutex.Unlock()

		c.addProgress(int64(len(data[8:])))
		if finished {
			log.Debug("finished receiving!")
			if err = receiveFile.Close(); err != nil {
				log.Debugf("error closing %s: %v", receiveFile.Name(), err)
			} else {
				log.Debugf("Successful closing %s", receiveFile.Name())
			}
			if c.Options.Stdout || c.Options.SendingText {
				pathToFile := path.Join(
					c.FilesToTransfer[c.FilesToTransferCurrentNum].FolderRemote,
					c.FilesToTransfer[c.FilesToTransferCurrentNum].Name,
				)
				root, rootErr := c.receiveFilesystem()
				if rootErr != nil {
					attempt.report(rootErr)
					return
				}
				file, openErr := root.Open(pathToFile)
				if openErr != nil {
					attempt.report(openErr)
					return
				}
				b, readErr := io.ReadAll(file)
				closeErr := file.Close()
				if readErr != nil {
					attempt.report(readErr)
					return
				}
				if closeErr != nil {
					attempt.report(closeErr)
					return
				}
				fmt.Print(string(b))
			}
			log.Debug("sending close-sender")
			err = message.Send(c.connection(0), c.Key, message.Message{
				Type: message.TypeCloseSender,
			})
			if err != nil {
				if c.ctxErr() == nil {
					attempt.report(transferDisconnectError{err: err})
				}
				return
			}
		}
	}
}

func chunkFits(size int64, position uint64, payloadLength int) error {
	if size < 0 {
		return fmt.Errorf("negative declared file size: %d", size)
	}
	if position > math.MaxInt64 {
		return fmt.Errorf("chunk position overflows int64: %d", position)
	}
	positionInt64 := int64(position)
	if positionInt64 < 0 || positionInt64 > size {
		return fmt.Errorf("chunk position %d exceeds declared file size %d", position, size)
	}
	if payloadLength < 0 || int64(payloadLength) > size-positionInt64 {
		return fmt.Errorf("chunk ending at %d exceeds declared file size %d", position+uint64(max(payloadLength, 0)), size)
	}
	return nil
}

func (c *Client) sendData(i int, dataConn *comm.Comm, fread *os.File, queue *requestedChunkQueue, attempt *transferAttemptState) {
	defer func() {
		if r := recover(); r != nil {
			attempt.report(fmt.Errorf("send data panic: %v", r))
		}
		log.Debugf("finished with %d", i)
	}()

	chunkSize := int64(models.TCP_BUFFER_SIZE / 2)
	payload := make([]byte, 8+chunkSize)
	var encryptedBuffer []byte
	var compressedBuffer []byte
	for {
		if err := c.ctxErr(); err != nil {
			log.Tracef("stopping send %d: %v", i, err)
			return
		}
		if attempt.ctx != nil && attempt.ctx.Err() != nil {
			return
		}
		readingPos, ok := queue.claim()
		if !ok {
			return
		}

		n, errRead := fread.ReadAt(payload[8:], readingPos)
		if n == 0 {
			if attempt.ctx != nil && attempt.ctx.Err() != nil {
				return
			}
			if errRead == nil {
				errRead = io.ErrUnexpectedEOF
			}
			attempt.report(errRead)
			return
		}
		if c.limiter != nil {
			r := c.limiter.ReserveN(time.Now(), n)
			log.Debugf("Limiting Upload for %d", r.Delay())
			timer := time.NewTimer(r.Delay())
			select {
			case <-timer.C:
			case <-c.stop.ctx.Done():
				r.Cancel()
				timer.Stop()
				return
			case <-attempt.contextDone():
				r.Cancel()
				timer.Stop()
				return
			}
		}
		if n > 0 {
			binary.LittleEndian.PutUint64(payload[:8], uint64(readingPos))
			plain := payload[:8+n]
			var dataToSend []byte
			var err error
			if queue.compressed {
				compressedBuffer = compress.CompressTo(compressedBuffer, plain)
				dataToSend, err = crypt.EncryptAEADTo(encryptedBuffer, compressedBuffer, c.dataAEAD)
			} else {
				dataToSend, err = crypt.EncryptAEADTo(encryptedBuffer, plain, c.dataAEAD)
			}
			if err != nil {
				attempt.report(err)
				return
			}
			encryptedBuffer = dataToSend
			if err = dataConn.Send(dataToSend); err != nil {
				if c.ctxErr() == nil {
					attempt.report(transferDisconnectError{err: err})
				}
				return
			}
			if queue.progress != nil {
				queue.progress(readingPos, n)
			} else {
				c.addProgress(int64(n))
			}
			c.mutex.Lock()
			c.TotalSent += int64(n)
			c.mutex.Unlock()
			queue.complete()
		}

		if errRead != nil {
			if attempt.ctx != nil && attempt.ctx.Err() != nil {
				return
			}
			if errRead == io.EOF {
				break
			}
			attempt.report(errRead)
			return
		}
	}
}

// isExecutableInPath checks for the availability of an executable
func isExecutableInPath(executableName string) bool {
	_, err := exec.LookPath(executableName)
	return err == nil
}

// copyToClipboard tries to send the code to the operating system clipboard
func copyToClipboard(str string, quiet bool, extendedClipboard bool) bool {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	// Windows should always have clip.exe in PATH by default
	case "windows":
		cmd = exec.Command("clip")
	// MacOS uses pbcopy
	case "darwin":
		cmd = exec.Command("pbcopy")
	// These Unix-like systems are likely using Xorg(with xclip or xsel) or Wayland(with wl-copy or waycopy)
	case "linux", "android", "hurd", "freebsd", "openbsd", "netbsd", "dragonfly", "solaris", "illumos", "plan9":
		if os.Getenv("XDG_SESSION_TYPE") == "wayland" { // Wayland running
			if isExecutableInPath("wl-copy") {
				cmd = exec.Command("wl-copy")
			} else if isExecutableInPath("waycopy") {
				cmd = exec.Command("waycopy")
			}
		} else if os.Getenv("XDG_SESSION_TYPE") == "x11" || os.Getenv("XDG_SESSION_TYPE") == "xorg" { // Xorg running
			if isExecutableInPath("xclip") {
				cmd = exec.Command("xclip", "-selection", "clipboard")
			} else if isExecutableInPath("xsel") {
				cmd = exec.Command("xsel", "-b")
			}
		} else if isExecutableInPath("termux-clipboard-set") {
			cmd = exec.Command("termux-clipboard-set")
		}
	default:
		return false
	}
	// Nothing has been found
	if cmd == nil {
		return false
	}
	// Sending stdin into the available clipboard program
	cmd.Stdin = bytes.NewReader([]byte(str))
	if err := cmd.Run(); err != nil {
		log.Debugf("error copying to clipboard: %v", err)
		return false
	}
	if !quiet {
		output, colorEnabled := termui.Output(os.Stderr)
		if extendedClipboard {
			fmt.Fprintln(output, termui.Success("Command copied to clipboard!", colorEnabled))
		} else {
			fmt.Fprintln(output, termui.Success("Code copied to clipboard!", colorEnabled))
		}
	}
	return true
}

// CopyToClipboard copies a croc share value using the platform clipboard helper.
func CopyToClipboard(value string, quiet bool, extended bool) {
	copyToClipboard(value, quiet, extended)
}

// parseUploadLimit parses a --throttleUpload value such as "500k" into bytes
// per second. The optional suffix k, m or g (any case) multiplies by 1024,
// 1024^2 or 1024^3.
func parseUploadLimit(value string) (int64, error) {
	number := value
	multiplier := int64(1)
	switch value[len(value)-1] {
	case 'k', 'K':
		multiplier = 1024
	case 'm', 'M':
		multiplier = 1024 * 1024
	case 'g', 'G':
		multiplier = 1024 * 1024 * 1024
	}
	if multiplier != 1 {
		number = value[:len(value)-1]
	}
	limit, err := strconv.ParseInt(number, 10, 64)
	if err != nil || limit <= 0 || limit > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("invalid upload limit %q: use a positive whole number with an optional k, m or g suffix, e.g. 500k", value)
	}
	return limit * multiplier, nil
}
