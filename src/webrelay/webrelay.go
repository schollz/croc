// Package webrelay serves the embedded croc web client and exposes its
// deliberately small WebSocket-to-TCP bridge. The bridge never participates
// in the croc protocol; it only forwards an opaque byte stream to one fixed
// relay host and an allowlisted relay port.
package webrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/schollz/croc/v11/src/store"
	buildversion "github.com/schollz/croc/v11/src/version"
)

const (
	defaultDialTimeout     = 10 * time.Second
	defaultPingInterval    = 25 * time.Second
	maxWebSocketMessage    = 65 * 1024 * 1024
	curlInstallerEvent     = "installer-curl"
	curlInstallerEventPath = "/"
)

// Config configures the unified croc web server.
type Config struct {
	// ResolveRelays supplies a DNS directory; nil uses the default resolver when
	// no explicit RelayHost or RelayHosts is configured.
	ResolveRelays  func(context.Context) (publicrelay.Directory, error)
	DiscoverRelays bool
	ListenAddress  string
	RelayHosts     []string
	// RelayHost is retained as a single-host configuration shorthand.
	RelayHost      string
	AllowedPorts   []string
	OriginPatterns []string
	DialTimeout    time.Duration
	// PingInterval is the time between WebSocket pings. They keep quiet
	// control connections open through proxies that close idle ones.
	PingInterval   time.Duration
	PublicAddress  string
	RelayPassword  string
	StaticFiles    fs.FS
	StoreService   *store.Service
	UmamiURL       string
	UmamiWebsiteID string
	GoogleAdSense  string
	GoogleAdsTXT   string

	trackCurlInstaller func()
}

type handler struct {
	routes                 http.Handler
	routeMu                sync.RWMutex
	refreshMu              sync.Mutex
	resolveRelays          func(context.Context) (publicrelay.Directory, error)
	nextRefresh            time.Time
	activeAddresses        map[string]int
	compatibilityAddresses []string

	relayHosts     []string
	allowedPorts   map[string]struct{}
	originPatterns []string
	dialTimeout    time.Duration
	pingInterval   time.Duration
	runtimeConfig  runtimeConfig
	static         http.Handler
}

type runtimeConfig struct {
	GatewayURL      string             `json:"gatewayURL"`
	RelayAddresses  []string           `json:"relayAddresses"`
	RelayCandidates []string           `json:"relayCandidates,omitempty"`
	PublicRelay     bool               `json:"publicRelay,omitempty"`
	RelayPassword   string             `json:"relayPassword"`
	Store           store.PublicConfig `json:"store"`
}

// Handler returns the unified croc web handler. It serves the embedded client,
// /config.js, /healthz, and /ws?relay=<index>&port=<allowlisted relay port>.
func Handler(config Config) (http.Handler, error) {
	normalized, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	static, err := newStaticHandler(
		normalized.StaticFiles,
		normalized.UmamiURL,
		normalized.UmamiWebsiteID,
		normalized.GoogleAdSense,
		normalized.trackCurlInstaller,
	)
	if err != nil {
		return nil, err
	}

	h := &handler{
		activeAddresses: make(map[string]int),
		resolveRelays:   normalized.ResolveRelays,
		relayHosts:      normalized.RelayHosts,
		allowedPorts:    make(map[string]struct{}, len(normalized.AllowedPorts)),
		originPatterns:  normalized.OriginPatterns,
		dialTimeout:     normalized.DialTimeout,
		pingInterval:    normalized.PingInterval,
		runtimeConfig: runtimeConfig{
			GatewayURL: "/ws",
			RelayAddresses: func() []string {
				addresses := make([]string, len(normalized.RelayHosts))
				for index, host := range normalized.RelayHosts {
					addresses[index] = net.JoinHostPort(host, normalized.AllowedPorts[0])
				}
				return addresses
			}(),
			RelayPassword: normalized.RelayPassword,
			Store: func() store.PublicConfig {
				if normalized.StoreService == nil {
					return store.PublicConfig{}
				}
				return normalized.StoreService.PublicConfig()
			}(),
		},
		static: static,
	}
	for _, port := range normalized.AllowedPorts {
		h.allowedPorts[port] = struct{}{}
	}
	if normalized.DiscoverRelays && h.resolveRelays == nil {
		h.resolveRelays = publicrelay.DefaultResolver().Resolve
	}
	h.runtimeConfig.PublicRelay = h.resolveRelays != nil
	if err := h.refreshDirectory(context.Background(), true); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", h.health)
	mux.HandleFunc("/ws", h.websocket)
	mux.HandleFunc("/config.js", h.config)
	if normalized.GoogleAdsTXT != "" {
		mux.HandleFunc("/ads.txt", adsTXT(normalized.GoogleAdsTXT))
	}
	if normalized.StoreService != nil {
		mux.Handle("/api/v1/store/transfers", normalized.StoreService)
		mux.Handle("/api/v1/store/transfers/", normalized.StoreService)
	}
	mux.Handle("/", h.static)
	h.routes = mux
	return h, nil
}

// Run starts the unified web client and relay bridge and blocks until the
// context is cancelled or the server exits.
func Run(ctx context.Context, config Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, err := normalizeConfig(config)
	if err != nil {
		return err
	}
	settings, settingsErr := parseWebUmamiConfig(
		normalized.UmamiURL,
		normalized.UmamiWebsiteID,
	)
	if settingsErr != nil {
		log.Warnf("web analytics disabled: %v", settingsErr)
	} else if settings != nil {
		reporter, reporterErr := publicrelay.NewUmamiReporter(
			settings.baseURL,
			settings.websiteID,
			normalized.PublicAddress,
			buildversion.Value,
		)
		if reporterErr != nil {
			log.Warnf("web server analytics reporting disabled: %v", reporterErr)
		} else {
			defer reporter.Close()
			normalized.trackCurlInstaller = func() {
				reporter.TrackPath(curlInstallerEvent, curlInstallerEventPath)
			}
		}
	}
	httpHandler, err := Handler(normalized)
	if err != nil {
		return err
	}

	refreshCtx, stopRefresh := context.WithCancel(ctx)
	defer stopRefresh()
	relayHandler := httpHandler.(*handler)
	go relayHandler.refreshLoop(refreshCtx)
	server := &http.Server{
		Addr:              normalized.ListenAddress,
		Handler:           httpHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	if normalized.StoreService != nil {
		go normalized.StoreService.RunCleanup(ctx)
	}
	go func() {
		relayHandler.routeMu.RLock()
		relaySummary := strings.Join(relayHandler.runtimeConfig.RelayAddresses, ",")
		relayHandler.routeMu.RUnlock()
		log.Infof(
			"starting croc web server on %s for %s via %s (%s)",
			normalized.ListenAddress,
			normalized.PublicAddress,
			relaySummary,
			strings.Join(normalized.AllowedPorts, ","),
		)
		errc <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
			return shutdownErr
		}
		err = <-errc
	case err = <-errc:
	}

	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func normalizeConfig(config Config) (Config, error) {
	if config.ListenAddress == "" {
		config.ListenAddress = "127.0.0.1:9014"
	}
	if config.PublicAddress == "" {
		config.PublicAddress = config.ListenAddress
	}
	if len(config.RelayHosts) == 0 {
		if config.RelayHost != "" {
			config.RelayHosts = []string{config.RelayHost}
		} else {
			config.RelayHosts = publicrelay.FallbackRelays()
			config.DiscoverRelays = true
		}
	}
	if config.RelayPassword == "" {
		config.RelayPassword = "pass123"
	}
	hosts := make([]string, 0, len(config.RelayHosts))
	seenHosts := make(map[string]struct{}, len(config.RelayHosts))
	for _, rawHost := range config.RelayHosts {
		host := strings.TrimSpace(rawHost)
		if strings.Contains(host, "://") || strings.ContainsAny(host, "/?#") {
			return Config{}, fmt.Errorf("relay must be a host, not a URL: %q", rawHost)
		}
		if splitHost, _, splitErr := net.SplitHostPort(host); splitErr == nil {
			host = splitHost
		}
		host = strings.Trim(host, "[]")
		if host == "" {
			return Config{}, errors.New("relay host cannot be empty")
		}
		if _, exists := seenHosts[host]; exists {
			continue
		}
		seenHosts[host] = struct{}{}
		hosts = append(hosts, host)
	}
	if len(hosts) == 0 {
		return Config{}, errors.New("relay host list cannot be empty")
	}
	config.RelayHosts = hosts
	config.RelayHost = hosts[0]

	if len(config.AllowedPorts) == 0 {
		config.AllowedPorts = []string{
			"9009",
			"9010", "9011", "9012", "9013",
			"9014", "9015", "9016", "9017",
		}
	}
	seen := make(map[string]struct{}, len(config.AllowedPorts))
	ports := make([]string, 0, len(config.AllowedPorts))
	for _, rawPort := range config.AllowedPorts {
		port := strings.TrimSpace(rawPort)
		portNumber, parseErr := strconv.ParseUint(port, 10, 16)
		if parseErr != nil || portNumber == 0 {
			return Config{}, fmt.Errorf("invalid relay port %q", rawPort)
		}
		port = strconv.FormatUint(portNumber, 10)
		if _, exists := seen[port]; exists {
			continue
		}
		seen[port] = struct{}{}
		ports = append(ports, port)
	}
	config.AllowedPorts = ports
	if config.DialTimeout <= 0 {
		config.DialTimeout = defaultDialTimeout
	}
	if config.PingInterval <= 0 {
		config.PingInterval = defaultPingInterval
	}
	return config, nil
}

func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok\n")
}

func (h *handler) config(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := h.refreshDirectory(r.Context(), false); err != nil {
		log.Debugf("relay directory refresh: %v", err)
	}
	h.routeMu.RLock()
	payload, err := json.Marshal(h.runtimeConfig)
	h.routeMu.RUnlock()
	if err != nil {
		http.Error(w, "could not create runtime configuration", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = fmt.Fprintf(w, "window.__CROC_RUNTIME_CONFIG__ = %s;\n", payload)
}

func adsTXT(contents string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Length", strconv.Itoa(len(contents)))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, contents)
		}
	}
}

func (h *handler) websocket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	address, port, allowed := h.acquireRelay(r)
	if !allowed {
		http.Error(w, "relay address or port is not allowed", http.StatusForbidden)
		return
	}
	defer h.releaseRelay(address)
	host, _, _ := net.SplitHostPort(address)

	dialCtx, cancelDial := context.WithTimeout(r.Context(), h.dialTimeout)
	defer cancelDial()
	upstream, err := (&net.Dialer{}).DialContext(
		dialCtx,
		"tcp",
		net.JoinHostPort(host, port),
	)
	if err != nil {
		http.Error(w, "relay is unavailable", http.StatusBadGateway)
		return
	}

	socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: h.originPatterns,
	})
	if err != nil {
		_ = upstream.Close()
		return
	}
	socket.SetReadLimit(maxWebSocketMessage)

	streamCtx, cancelStream := context.WithCancel(context.Background())
	web := websocket.NetConn(streamCtx, socket, websocket.MessageBinary)
	// Either copy finishing ends the stream. Unblock the other copy and the
	// ping worker before releasing the relay address.
	closeConnections := sync.OnceFunc(func() {
		cancelStream()
		_ = upstream.Close()
		_ = web.Close()
	})
	copyStream := func(dst io.Writer, src io.Reader) {
		defer closeConnections()
		_, _ = io.CopyBuffer(dst, src, make([]byte, 64*1024))
	}

	var workers sync.WaitGroup
	workers.Go(func() { keepAlive(streamCtx, socket, h.pingInterval) })
	workers.Go(func() { copyStream(upstream, web) })
	workers.Go(func() { copyStream(web, upstream) })
	workers.Wait()
}

// keepAlive keeps proxies from expiring idle WebSockets. Ping waits for a
// pong, so bound that wait to one interval. Only the copy loops end the stream.
func keepAlive(ctx context.Context, socket *websocket.Conn, pingInterval time.Duration) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, pingInterval)
			_ = socket.Ping(pingCtx)
			cancel()
		}
	}
}

type staticHandler struct {
	files              fs.FS
	fileServer         http.Handler
	index              []byte
	shareIndex         []byte
	htmlPages          map[string][]byte
	installer          []byte
	trackCurlInstaller func()
}

func newStaticHandler(
	files fs.FS,
	umamiURL string,
	umamiWebsiteID string,
	googleAdSense string,
	trackCurlInstaller func(),
) (http.Handler, error) {
	if files == nil {
		return nil, errors.New("static file system cannot be empty")
	}
	// Third-party scripts can read the decryption key in a share URL fragment.
	shareIndex, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("read stored-share entry point: %w", err)
	}
	htmlPages := make(map[string][]byte)
	err = fs.WalkDir(files, ".", func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Base(filePath) != "index.html" {
			return nil
		}
		page, readErr := fs.ReadFile(files, filePath)
		if readErr != nil {
			return readErr
		}
		page = injectUmamiScript(page, umamiURL, umamiWebsiteID)
		page = injectGoogleAdSense(page, googleAdSense)
		htmlPages[filePath] = page
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read embedded HTML pages: %w", err)
	}
	index, exists := htmlPages["index.html"]
	if !exists {
		return nil, fmt.Errorf("embedded web client is missing index.html")
	}
	installer, err := fs.ReadFile(files, "default.txt")
	if err != nil {
		return nil, fmt.Errorf("embedded web client is missing default.txt: %w", err)
	}
	return &staticHandler{
		files:              files,
		fileServer:         http.FileServer(http.FS(files)),
		index:              index,
		shareIndex:         shareIndex,
		htmlPages:          htmlPages,
		installer:          installer,
		trackCurlInstaller: trackCurlInstaller,
	}, nil
}

func injectGoogleAdSense(index []byte, publisherID string) []byte {
	publisherID = strings.TrimSpace(publisherID)
	if publisherID == "" {
		return index
	}

	const closingHead = "</head>"
	if !strings.Contains(string(index), closingHead) {
		return index
	}
	scriptURL := "https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js?client=" +
		url.QueryEscape(publisherID)
	script := `<script async src="` + scriptURL + `" crossorigin="anonymous"></script>`
	return []byte(strings.Replace(string(index), closingHead, script+closingHead, 1))
}

type webUmamiConfig struct {
	baseURL   string
	scriptURL string
	websiteID string
}

func parseWebUmamiConfig(baseURL, websiteID string) (*webUmamiConfig, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	websiteID = strings.TrimSpace(websiteID)
	if baseURL == "" || websiteID == "" {
		return nil, nil
	}

	parsedURL, err := url.Parse(baseURL)
	if err != nil || parsedURL.Scheme != "https" || parsedURL.Host == "" {
		return nil, errors.New("Umami URL must be an absolute HTTPS URL")
	}
	scriptURL, err := url.JoinPath(baseURL, "script.js")
	if err != nil {
		return nil, fmt.Errorf("construct Umami script URL: %w", err)
	}
	return &webUmamiConfig{
		baseURL:   baseURL,
		scriptURL: scriptURL,
		websiteID: websiteID,
	}, nil
}

func injectUmamiScript(index []byte, baseURL, websiteID string) []byte {
	settings, err := parseWebUmamiConfig(baseURL, websiteID)
	if err != nil || settings == nil {
		return index
	}

	const closingHead = "</head>"
	if !strings.Contains(string(index), closingHead) {
		return index
	}
	script := `<script defer src="` + html.EscapeString(settings.scriptURL) +
		`" data-website-id="` + html.EscapeString(settings.websiteID) + `" data-performance="true"></script>`
	return []byte(strings.Replace(string(index), closingHead, script+closingHead, 1))
}

func (h *staticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if r.URL.Path == "/s" || strings.HasPrefix(r.URL.Path, "/s/") {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(h.shareIndex)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(h.shareIndex)
		}
		return
	}
	if r.URL.Path == "/__croc_download__" ||
		strings.HasPrefix(r.URL.Path, "/__croc_download__/") {
		// This namespace is handled entirely by the download service worker. If
		// a request reaches the server, returning the SPA would save index.html
		// under the offered filename and conceal the interception failure.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusNotFound)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "streaming download was not intercepted\n")
		}
		return
	}

	if r.URL.Path == "/" {
		w.Header().Set("Vary", "User-Agent")
	}
	if r.URL.Path == "/" && requestsInstaller(r.UserAgent()) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(h.installer)))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodGet {
			written, writeErr := w.Write(h.installer)
			if writeErr == nil && written == len(h.installer) &&
				requestsCurlInstaller(r.UserAgent()) && h.trackCurlInstaller != nil {
				h.trackCurlInstaller()
			}
		}
		return
	}

	requested := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if requested == "" || requested == "." {
		requested = "index.html"
	}
	info, err := fs.Stat(h.files, requested)
	if err == nil && info.IsDir() {
		routeIndex := path.Join(requested, "index.html")
		if _, exists := h.htmlPages[routeIndex]; exists {
			requested = routeIndex
		} else {
			requested = "index.html"
		}
	} else if err != nil {
		if path.Ext(requested) != "" {
			http.NotFound(w, r)
			return
		}
		routeIndex := path.Join(requested, "index.html")
		if _, exists := h.htmlPages[routeIndex]; exists {
			requested = routeIndex
		} else {
			requested = "index.html"
		}
	}

	if page, exists := h.htmlPages[requested]; exists {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Length", strconv.Itoa(len(page)))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(page)
		}
		return
	} else if requested == "croc-download-sw.js" || requested == "croc-ssh-worker.js" {
		w.Header().Set("Cache-Control", "no-cache")
	} else if strings.HasPrefix(requested, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	cloned := r.Clone(r.Context())
	cloned.URL.Path = "/" + requested
	h.fileServer.ServeHTTP(w, cloned)
}

func requestsInstaller(userAgent string) bool {
	return requestsCurlInstaller(userAgent) || requestsWgetInstaller(userAgent)
}

func requestsCurlInstaller(userAgent string) bool {
	userAgent = strings.ToLower(strings.TrimSpace(userAgent))
	return strings.HasPrefix(userAgent, "curl/")
}

func requestsWgetInstaller(userAgent string) bool {
	userAgent = strings.ToLower(strings.TrimSpace(userAgent))
	return strings.HasPrefix(userAgent, "wget/")
}
