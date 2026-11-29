// Package webcli implements the standalone akesi-web server command.
package webcli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/homura-ai/akesi/internal/cli"
	log "github.com/homura-ai/akesi/src/logger"
	"github.com/homura-ai/akesi/src/models"
	"github.com/homura-ai/akesi/src/publicrelay"
	storeapi "github.com/homura-ai/akesi/src/store"
	"github.com/homura-ai/akesi/src/utils"
	buildversion "github.com/homura-ai/akesi/src/version"
	"github.com/homura-ai/akesi/src/webassets"
	"github.com/homura-ai/akesi/src/webrelay"
)

// Version specifies the version reported by akesi-web.
var Version = buildversion.Value

// Run parses args, runs the web server, and stops it when ctx is cancelled.
func Run(ctx context.Context, args []string) error {
	runtime.GOMAXPROCS(runtime.NumCPU())
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		args = []string{"akesi-web"}
	}
	return newApp(ctx).Run(args)
}

func newApp(ctx context.Context) *cli.App {
	app := cli.NewApp()
	app.Name = "akesi-web"
	app.Version = Version
	app.Compiled = time.Now()
	app.Usage = "serve the akesi website and browser relay"
	app.UsageText = "akesi-web [OPTIONS] [public-host[:port]]"
	app.ArgsUsage = "[public-host[:port]]"
	app.Flags = []cli.Flag{
		&cli.StringFlag{Name: "bind", Value: "127.0.0.1:9014", Usage: "local HTTP bind address"},
		&cli.StringFlag{Name: "relays", Aliases: []string{"relay"}, Value: strings.Join(publicrelay.Relays(), ","), Usage: "ordered comma-separated upstream relay hosts"},
		&cli.StringFlag{Name: "ports", Value: "9009,9010,9011,9012,9013,9014,9015,9016,9017", Usage: "allowed upstream relay ports"},
		&cli.StringFlag{Name: "pass", Value: models.DEFAULT_PASSPHRASE, Usage: "password for the relay", EnvVars: []string{"AKESI_PASS", "CROC_PASS"}},
		&cli.StringFlag{Name: "stun", Value: defaultSTUNServers, Usage: "comma-separated STUN servers that browsers use for direct WebRTC transfers (empty disables STUN)"},
		&cli.BoolFlag{Name: "debug", Usage: "enable debug logging"},
		&cli.StringFlag{Name: "store-dir", Usage: "enable encrypted temporary storage in this directory"},
		&cli.StringFlag{Name: "store-max-transfer", Value: "1GiB", Usage: "maximum plaintext bytes per stored transfer"},
		&cli.StringFlag{Name: "store-quota", Value: "5GiB", Usage: "maximum managed stored-transfer bytes"},
		&cli.StringFlag{Name: "store-min-free", Value: "512MiB", Usage: "disk space to keep free"},
		&cli.IntFlag{Name: "store-max-files", Value: 100, Usage: "maximum files per stored transfer"},
		&cli.IntFlag{Name: "store-downloads", Value: 1, Usage: "maximum verified downloads per stored transfer", EnvVars: []string{"AKESI_STORE_DOWNLOADS", "CROC_STORE_DOWNLOADS"}},
		&cli.StringFlag{Name: "store-max-expiration", Value: "0", Usage: "maximum stored lifetime (m, h, d, or w; 0 is unlimited)", EnvVars: []string{"AKESI_STORE_MAX_EXPIRATION", "CROC_STORE_MAX_EXPIRATION"}},
		&cli.IntFlag{Name: "store-create-rate", Value: storeapi.DefaultCreatePerHour, Usage: "stored transfers created per client IP per hour", EnvVars: []string{"AKESI_STORE_CREATE_RATE", "CROC_STORE_CREATE_RATE"}},
		&cli.IntFlag{Name: "store-active-uploads", Value: storeapi.DefaultActiveUploads, Usage: "concurrent uploads per client IP", EnvVars: []string{"AKESI_STORE_ACTIVE_UPLOADS", "CROC_STORE_ACTIVE_UPLOADS"}},
		&cli.DurationFlag{Name: "store-upload-timeout", Value: storeapi.DefaultUploadTimeout, Usage: "maximum time to read each stored-transfer request body", EnvVars: []string{"AKESI_STORE_UPLOAD_TIMEOUT", "CROC_STORE_UPLOAD_TIMEOUT"}},
		&cli.StringSliceFlag{Name: "store-trusted-proxy", Usage: "trusted reverse-proxy CIDR for client IP forwarding", EnvVars: []string{"AKESI_STORE_TRUSTED_PROXY", "CROC_STORE_TRUSTED_PROXY"}},
	}
	app.HideHelp = false
	app.HideVersion = false
	app.Action = func(c *cli.Context) error {
		return serve(ctx, c)
	}
	return app
}

func serve(ctx context.Context, c *cli.Context) error {
	if c.Args().Len() > 1 {
		return errors.New("akesi-web accepts one public website address")
	}
	if c.Bool("debug") {
		log.SetLevel("debug")
		log.Debug("debug mode on")
	} else {
		log.SetLevel("info")
	}

	publicAddress := c.Args().First()
	bindAddress, origin, err := resolveServeAddress(
		publicAddress,
		c.String("bind"),
		c.IsSet("bind"),
	)
	if err != nil {
		return err
	}

	var storeService *storeapi.Service
	storeDirectory := strings.TrimSpace(c.String("store-dir"))
	if storeDirectory != "" {
		for _, flag := range []string{"store-downloads", "store-create-rate", "store-active-uploads"} {
			if c.Int(flag) < 1 {
				return fmt.Errorf("--%s must be positive", flag)
			}
		}
		if c.Duration("store-upload-timeout") <= 0 {
			return errors.New("--store-upload-timeout must be positive")
		}
		maxExpiration, parseErr := storeapi.ParseExpiration(c.String("store-max-expiration"), true)
		if parseErr != nil {
			return fmt.Errorf("invalid --store-max-expiration: %w", parseErr)
		}
		maxTransfer, parseErr := utils.ParseByteSize(c.String("store-max-transfer"))
		if parseErr != nil {
			return fmt.Errorf("invalid --store-max-transfer: %w", parseErr)
		}
		maxTotal, parseErr := utils.ParseByteSize(c.String("store-quota"))
		if parseErr != nil {
			return fmt.Errorf("invalid --store-quota: %w", parseErr)
		}
		minFree, parseErr := utils.ParseByteSize(c.String("store-min-free"))
		if parseErr != nil {
			return fmt.Errorf("invalid --store-min-free: %w", parseErr)
		}
		var trusted []netip.Prefix
		for _, value := range c.StringSlice("store-trusted-proxy") {
			prefix, prefixErr := netip.ParsePrefix(strings.TrimSpace(value))
			if prefixErr != nil {
				return fmt.Errorf("invalid --store-trusted-proxy %q: %w", value, prefixErr)
			}
			trusted = append(trusted, prefix)
		}
		storeService, err = storeapi.New(storeapi.Config{
			Root:             storeDirectory,
			MaxTransferBytes: maxTransfer,
			MaxTotalBytes:    maxTotal,
			MinFreeBytes:     minFree,
			MaxFiles:         c.Int("store-max-files"),
			MaxDownloads:     c.Int("store-downloads"),
			MaxExpiration:    maxExpiration,
			CreatePerHour:    c.Int("store-create-rate"),
			MaxActiveUploads: c.Int("store-active-uploads"),
			UploadTimeout:    c.Duration("store-upload-timeout"),
			TrustedProxies:   trusted,
		})
		if err != nil {
			return err
		}
		defer storeService.Close()
		log.Infof("stored-transfer limits: creates_per_hour=%d active_uploads=%d upload_timeout=%s trusted_proxies=%v",
			c.Int("store-create-rate"), c.Int("store-active-uploads"), c.Duration("store-upload-timeout"), trusted)
	}

	return webrelay.Run(ctx, webrelay.Config{
		ListenAddress:  bindAddress,
		PublicAddress:  origin,
		RelayHosts:     parseRelayHosts(c.String("relays")),
		RelayPassword:  determinePass(c.String("pass")),
		STUNServers:    parseSTUNServers(c.String("stun")),
		AllowedPorts:   parseRelayPorts(c.String("ports")),
		OriginPatterns: []string{origin},
		StaticFiles:    webassets.Files(),
		StoreService:   storeService,
		UmamiURL:       os.Getenv("UMAMI_URL"),
		UmamiWebsiteID: os.Getenv("UMAMI_WEBSITE_ID"),
		GoogleAdSense:  os.Getenv("GOOGLE_ADSENSE"),
		GoogleAdsTXT:   os.Getenv("GOOGLE_ADS_TXT"),
	})
}

func determinePass(value string) string {
	pass := value
	if contents, err := os.ReadFile(pass); err == nil {
		pass = string(contents)
	}
	return strings.TrimSpace(pass)
}

func parseRelayPorts(value string) []string {
	var ports []string
	for port := range strings.SplitSeq(value, ",") {
		if port = strings.TrimSpace(port); port != "" {
			ports = append(ports, port)
		}
	}
	return ports
}

func parseRelayHosts(value string) []string {
	var hosts []string
	for host := range strings.SplitSeq(value, ",") {
		if host = strings.TrimSpace(host); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func resolveServeAddress(publicAddress, bindAddress string, bindExplicit bool) (string, string, error) {
	publicAddress = strings.TrimSpace(publicAddress)
	publicExplicit := publicAddress != ""
	if publicAddress == "" {
		publicAddress = "localhost:5173"
	}
	if strings.Contains(publicAddress, "://") || strings.ContainsAny(publicAddress, "/?#") {
		return "", "", fmt.Errorf("website address must be a host or host:port: %q", publicAddress)
	}

	host, port, err := net.SplitHostPort(publicAddress)
	if err != nil {
		if strings.Contains(publicAddress, ":") {
			return "", "", fmt.Errorf("invalid website address %q: %w", publicAddress, err)
		}
		host = publicAddress
		port = ""
	}
	host = strings.Trim(host, "[]")
	if host == "" || strings.ContainsAny(host, " \t\r\n") {
		return "", "", fmt.Errorf("invalid website host %q", host)
	}
	if port != "" {
		portNumber, parseErr := strconv.ParseUint(port, 10, 16)
		if parseErr != nil || portNumber == 0 {
			return "", "", fmt.Errorf("invalid website port %q", port)
		}
	}

	bindAddress = strings.TrimSpace(bindAddress)
	if bindAddress == "" {
		bindAddress = "127.0.0.1:9014"
	}
	if publicExplicit && !bindExplicit && port != "" {
		ip := net.ParseIP(host)
		if strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
			bindAddress = publicAddress
		}
	}
	if _, bindPort, splitErr := net.SplitHostPort(bindAddress); splitErr != nil {
		return "", "", fmt.Errorf("invalid bind address %q: %w", bindAddress, splitErr)
	} else if portNumber, parseErr := strconv.ParseUint(bindPort, 10, 16); parseErr != nil || portNumber == 0 {
		return "", "", fmt.Errorf("invalid bind port %q", bindPort)
	}

	return bindAddress, publicAddress, nil
}

// defaultSTUNServers matches webrtctransport.DefaultSTUNServers, repeated here
// so akesi-web does not link pion just for the list.
const defaultSTUNServers = "stun:stun.l.google.com:19302,stun:stun1.l.google.com:19302"

func parseSTUNServers(value string) []string {
	servers := []string{}
	for server := range strings.SplitSeq(value, ",") {
		if server = strings.TrimSpace(server); server != "" {
			servers = append(servers, server)
		}
	}
	return servers
}
