package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/schollz/croc/v11/src/utils"
)

// parseReceiveLink leaves bare codes alone and extracts the exact decoded code
// from a browser link. Never include the URL or code in parsing errors.
func parseReceiveLink(value string) (*url.URL, string, error) {
	value = strings.TrimSpace(value)
	if !strings.Contains(value, "://") && !strings.HasPrefix(strings.ToLower(value), "http:") && !strings.HasPrefix(strings.ToLower(value), "https:") {
		return nil, "", nil
	}
	link, err := url.Parse(value)
	if err != nil || (link.Scheme != "http" && link.Scheme != "https") || link.Hostname() == "" || link.User != nil || link.Opaque != "" {
		return nil, "", errors.New("receive link must be an HTTP or HTTPS URL without user information")
	}
	query, err := url.ParseQuery(link.RawQuery)
	if err != nil || len(query["code"]) != 1 || strings.TrimSpace(query.Get("code")) == "" {
		return nil, "", errors.New("receive link must contain exactly one non-empty code query parameter")
	}
	code := query.Get("code")
	if _, err := codephrase.Parse(code); err != nil {
		return nil, "", fmt.Errorf("invalid receive link code: %w", err)
	}
	if hints, exists := query["relay"]; exists {
		if len(hints) != 1 || !validReceiveRelay(hints[0]) {
			return nil, "", errors.New("receive link must contain one relay host:port address")
		}
	}
	return link, code, nil
}

func validReceiveRelay(address string) bool { return publicrelay.ValidAddress(address) }

func applyReceiveLink(c *cli.Context, options *croc.Options) error {
	link, code, err := parseReceiveLink(options.SharedSecret)
	if err != nil || link == nil {
		return err
	}
	options.SharedSecret = code
	if hint := link.Query().Get("pake"); hint != "" {
		mode, err := pakekey.ParseMode(hint)
		if err != nil {
			return errors.New("invalid key exchange mode in receive link")
		}
		if mode != pakekey.ModeAuto {
			if options.PAKE != "" && options.PAKE != pakekey.ModeAuto && options.PAKE != mode {
				return errors.New("receive link key exchange mode conflicts with configured mode")
			}
			options.PAKE = mode
		}
	}
	// Explicit connection settings take precedence over the website's defaults.
	if c.IsSet("relay") || c.IsSet("relay6") || options.IP != "" || options.OnlyLocal {
		return nil
	}
	hint := link.Query().Get("relay")
	if (strings.EqualFold(link.Hostname(), "getcroc.com") || strings.EqualFold(link.Hostname(), "www.getcroc.com")) &&
		(link.Port() == "" || (link.Scheme == "https" && link.Port() == "443") || (link.Scheme == "http" && link.Port() == "80")) {
		if hint != "" {
			options.RelayAddress, options.RelayAddress6 = hint, ""
			options.RelayCandidates = nil
			return nil
		}
		directory, err := resolvePublicDirectory(c.Context)
		if err != nil {
			return err
		}
		if err := assignPublicRelayForCode(options, directory.Addresses); err != nil {
			return err
		}
		options.RelayCandidates = directory.Candidates(code)
		return nil
	}

	// Use the same ordered relay pool and password as the browser. In particular,
	// a localhost website's HTTP port is not its upstream croc TCP relay port.
	configURL := &url.URL{Scheme: link.Scheme, Host: link.Host, Path: "/config.js"}
	request, err := http.NewRequestWithContext(c.Context, http.MethodGet, configURL.String(), nil)
	if err != nil {
		return errors.New("could not request receive link relay configuration")
	}
	client, err := receiveLinkClient(c)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("could not load receive link relay configuration: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("could not load receive link relay configuration: HTTP %d", response.StatusCode)
	}
	const maxConfigSize = 64 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, maxConfigSize+1))
	if err != nil {
		return fmt.Errorf("could not read receive link relay configuration: %w", err)
	}
	if len(body) > maxConfigSize {
		return errors.New("receive link relay configuration is too large")
	}
	const prefix = "window.__CROC_RUNTIME_CONFIG__ = "
	script := strings.TrimSpace(string(body))
	if !strings.HasPrefix(script, prefix) || !strings.HasSuffix(script, ";") {
		return errors.New("invalid receive link relay configuration")
	}
	var config struct {
		RelayAddresses []string `json:"relayAddresses"`
		RelayPassword  string   `json:"relayPassword"`
	}
	// Decode only JSON; never execute JavaScript supplied by a website.
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(script, prefix), ";")), &config); err != nil {
		return errors.New("invalid receive link relay configuration")
	}
	address := hint
	var candidates []string
	if address == "" {
		rawCandidates := publicrelay.LegacyCandidates(code, config.RelayAddresses)
		if len(rawCandidates) == 0 {
			return errors.New("receive link relay pool is empty")
		}
		for _, candidate := range rawCandidates {
			if validReceiveRelay(candidate) {
				candidates = append(candidates, candidate)
			}
		}
		if len(candidates) == 0 {
			return errors.New("invalid relay address in receive link configuration")
		}
		address = candidates[0]
	} else if !validReceiveRelay(address) {
		return errors.New("invalid relay address in receive link configuration")
	}
	options.RelayCandidates = candidates
	options.RelayAddress = address
	options.RelayAddress6 = ""
	if !c.IsSet("pass") {
		options.RelayPassword = config.RelayPassword
	}
	return nil
}

func receiveLinkClient(c *cli.Context) (*http.Client, error) {
	// The CLI also populates connect from HTTP_PROXY. Only an explicit
	// --connect should override Go's HTTPS_PROXY and NO_PROXY handling.
	var connect string
	if slices.Contains(c.LocalFlagNames(), "connect") {
		connect = c.String("connect")
	}
	proxyURL, err := comm.ProxyURL(c.String("socks5"), connect)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	if proxyURL != nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = func(request *http.Request) (*url.URL, error) {
			host := request.URL.Hostname()
			if strings.EqualFold(host, "localhost") || utils.IsLocalIP(host) {
				return nil, nil
			}
			return proxyURL, nil
		}
		client.Transport = transport
	}
	return client, nil
}
