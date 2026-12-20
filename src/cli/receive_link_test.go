package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/schollz/croc/v11/src/webrelay"
	"github.com/stretchr/testify/require"
)

func TestParseReceiveLink(t *testing.T) {
	for _, test := range []struct {
		input, code string
		invalid     bool
	}{
		{input: "carroll-fitted-jam"},
		{input: ""},
		{input: "http://localhost:9014/?code=carroll-fitted-jam", code: "carroll-fitted-jam"},
		{input: "https://getcroc.com/?code=stylus-timothy-tomorrow", code: "stylus-timothy-tomorrow"},
		{input: " http://[::1]:9014/?code=carroll%2Dfitted%2Djam#receive\n", code: "carroll-fitted-jam"},
		{input: "https://getcroc.com/?utm_source=cli&code=Secret%2Bwith%20spaces", code: "Secret+with spaces"},
		{input: "https://getcroc.com/", invalid: true},
		{input: "https://getcroc.com/?code=", invalid: true},
		{input: "https://getcroc.com/?code=%20%20%20", invalid: true},
		{input: "https://getcroc.com/?code=short", invalid: true},
		{input: "https://getcroc.com/?code=secret-code&code=another-code", invalid: true},
		{input: "https://getcroc.com/?code=secret-code&broken=%zz", invalid: true},
		{input: "https://getcroc.com/?code=%zz", invalid: true},
		{input: "https://user:password@getcroc.com/?code=secret-code", invalid: true},
		{input: "https:///path?code=secret-code", invalid: true},
		{input: "http:secret-code", invalid: true},
		{input: "ftp://getcroc.com/?code=secret-code", invalid: true},
	} {
		t.Run(test.input, func(t *testing.T) {
			link, code, err := parseReceiveLink(test.input)
			if test.invalid {
				require.Error(t, err)
				require.NotContains(t, err.Error(), test.input)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.code, code)
			require.Equal(t, test.code != "", link != nil)
		})
	}
}

func TestApplyReceiveLinkPublicRouting(t *testing.T) {
	oldResolve := resolvePublicDirectory
	resolvePublicDirectory = func(context.Context) (publicrelay.Directory, error) {
		return publicrelay.Directory{Addresses: publicrelay.FallbackRelays()}, nil
	}
	t.Cleanup(func() { resolvePublicDirectory = oldResolve })
	for _, origin := range []string{"https://getcroc.com", "http://getcroc.com", "https://www.getcroc.com:443"} {
		t.Run(origin, func(t *testing.T) {
			options := croc.Options{
				SharedSecret: origin + "/?code=stylus-timothy-tomorrow",
				RelayAddress: "remembered.example:9009", RelayAddress6: "remembered-ipv6.example:9009",
			}
			app := newApp()
			app.Action = func(c *cli.Context) error { return applyReceiveLink(c, &options) }
			require.NoError(t, app.Run([]string{"croc"}))
			index, err := codephrase.RelayIndex("stylus-timothy-tomorrow", len(publicrelay.FallbackRelays()))
			require.NoError(t, err)
			require.Equal(t, "stylus-timothy-tomorrow", options.SharedSecret)
			require.Equal(t, publicrelay.FallbackRelays()[index], options.RelayAddress)
			require.Empty(t, options.RelayAddress6)
			require.True(t, options.PublicRelay)
		})
	}
}

func TestApplyReceiveLinkUsesWebServerConfiguration(t *testing.T) {
	handler, err := webrelay.Handler(webrelay.Config{
		RelayHosts: []string{"127.0.0.1", "::1"}, AllowedPorts: []string{"19009", "19010"}, RelayPassword: "local-password",
		StaticFiles: fstest.MapFS{
			"index.html":  {Data: []byte("croc")},
			"default.txt": {Data: []byte("installer")},
		},
	})
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	for _, explicitPass := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit-password=%v", explicitPass), func(t *testing.T) {
			options := croc.Options{
				SharedSecret: server.URL + "/?code=carroll-fitted-jam", RelayPassword: "remembered-password",
				RelayAddress: "remembered.example:9009", RelayAddress6: models.DEFAULT_RELAY6,
			}
			app := newApp()
			app.Action = func(c *cli.Context) error {
				if c.IsSet("pass") {
					options.RelayPassword = c.String("pass")
				}
				return applyReceiveLink(c, &options)
			}
			args := []string{"croc"}
			if explicitPass {
				args = append(args, "--pass", "explicit-password")
			}
			require.NoError(t, app.Run(args))
			index, err := codephrase.RelayIndex("carroll-fitted-jam", 2)
			require.NoError(t, err)
			require.Equal(t, []string{"127.0.0.1:19009", "[::1]:19009"}[index], options.RelayAddress)
			require.Empty(t, options.RelayAddress6)
			require.Equal(t, "carroll-fitted-jam", options.SharedSecret)
			wantPassword := "local-password"
			if explicitPass {
				wantPassword = "explicit-password"
			}
			require.Equal(t, wantPassword, options.RelayPassword)
		})
	}
}

func TestApplyReceiveLinkUsesConfiguredProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "receive.invalid" || r.URL.Path != "/config.js" {
			http.Error(w, "unexpected request", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":["relay.invalid:9009"],"relayPassword":"proxied-password"};`)
	}))
	defer proxy.Close()
	t.Setenv("SOCKS5_PROXY", "")

	options := croc.Options{SharedSecret: "http://receive.invalid/?code=carroll-fitted-jam"}
	app := newApp()
	app.Action = func(c *cli.Context) error { return applyReceiveLink(c, &options) }
	require.NoError(t, app.Run([]string{"croc", "--connect", proxy.URL}))
	require.Equal(t, "relay.invalid:9009", options.RelayAddress)
	require.Equal(t, "proxied-password", options.RelayPassword)
}

func TestReceiveLinkProxy(t *testing.T) {
	// net/http caches the proxy environment on first use.
	if os.Getenv("CROC_TEST_LINK_PROXY") == "" {
		t.Setenv("CROC_TEST_LINK_PROXY", "1")
		t.Setenv("CROC_DO_CHECK", "0")
		t.Setenv("CROC_CONFIG_DIR", t.TempDir())
		t.Setenv("HTTP_PROXY", "http://http-proxy.invalid:3128")
		t.Setenv("HTTPS_PROXY", "http://https-proxy.invalid:8080")
		t.Setenv("NO_PROXY", "direct.invalid")
		for _, key := range []string{"SOCKS5_PROXY", "CROC_RELAY", "CROC_RELAY6", "CROC_STORE_TOKEN", "REQUEST_METHOD"} {
			unsetEnv(t, key)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReceiveLinkProxy$")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}

	// Stop at the first dial so no DNS lookup or network access is needed.
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	transport := oldTransport.(*http.Transport).Clone()
	transport.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
		return nil, fmt.Errorf("dial target %s", addr)
	}
	http.DefaultTransport = transport
	for _, test := range []struct {
		name, link, want string
		flags            []string
	}{
		{"HTTP_PROXY", "http://receive.invalid", "http-proxy.invalid:3128", nil},
		{"HTTPS_PROXY", "https://receive.invalid", "https-proxy.invalid:8080", nil},
		{"NO_PROXY HTTP", "http://direct.invalid", "direct.invalid:80", nil},
		{"NO_PROXY HTTPS", "https://direct.invalid", "direct.invalid:443", nil},
		{"connect", "https://receive.invalid", "proxy.example:3128", []string{"--connect", "proxy.example:3128"}},
		{"scheme", "https://receive.invalid", "proxy.example:3128", []string{"--connect", "https://proxy.example:3128"}},
		{"socks5", "https://receive.invalid", "127.0.0.1:9050", []string{"--socks5", "127.0.0.1:9050"}},
		{"both", "https://receive.invalid", "127.0.0.1:9050", []string{"--socks5", "127.0.0.1:9050", "--connect", "proxy.example:3128"}},
		{"localhost", "http://localhost:9014", "localhost:9014", []string{"--socks5", "127.0.0.1:9050"}},
		{"local-ip", "http://192.168.1.10:9014", "192.168.1.10:9014", []string{"--connect", "proxy.example:3128"}},
		{"ipv6-local", "http://[::1]:9014", "[::1]:9014", []string{"--socks5", "127.0.0.1:9050"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"croc", "--quiet"}, test.flags...)
			err := newApp().Run(append(args, test.link+"/?code=carroll-fitted-jam"))
			require.ErrorContains(t, err, "dial target "+test.want)
		})
	}
	t.Run("SOCKS5_PROXY", func(t *testing.T) {
		t.Setenv("SOCKS5_PROXY", "127.0.0.1:9050")
		err := newApp().Run([]string{"croc", "--quiet", "https://receive.invalid/?code=carroll-fitted-jam"})
		require.ErrorContains(t, err, "dial target 127.0.0.1:9050")
	})
}

func TestReceiveLinkConnectionOverrides(t *testing.T) {
	for _, flags := range [][]string{
		{"--relay", "explicit.example:9009"}, {"--relay6", "[::1]:9009"}, {"--ip", "127.0.0.1:19009"}, {"--local"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			app := newApp()
			app.Action = func(c *cli.Context) error {
				options := croc.Options{
					SharedSecret: "http://127.0.0.1:1/?code=carroll-fitted-jam",
					RelayAddress: c.String("relay"), RelayAddress6: c.String("relay6"),
					IP: c.String("ip"), OnlyLocal: c.Bool("local"), RelayPassword: "explicit-password",
				}
				want := options
				want.SharedSecret = "carroll-fitted-jam"
				require.NoError(t, applyReceiveLink(c, &options))
				require.Equal(t, want, options)
				return nil
			}
			require.NoError(t, app.Run(append([]string{"croc"}, flags...)))
		})
	}
}

func TestReceiveLinkRejectsInvalidConfiguration(t *testing.T) {
	for _, body := range []string{
		"<html>not croc-web</html>",
		`window.__CROC_RUNTIME_CONFIG__ = {};`,
		`window.__CROC_RUNTIME_CONFIG__ = {invalid};`,
		`window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":["localhost:0"]};`,
		`window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":["localhost:65536"]};`,
		`window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":["localhost"]};`,
		`window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":["localhost:0","localhost:65536"]};`,
		`window.__CROC_RUNTIME_CONFIG__ = {}; alert("should never execute");`,
		strings.Repeat("x", (64<<10)+1),
	} {
		t.Run(fmt.Sprintf("body-length=%d", len(body)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/config.js", r.URL.RequestURI())
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			app := newApp()
			options := croc.Options{
				SharedSecret:    server.URL + "/?code=secret-code",
				RelayCandidates: []string{"existing.example:9009"},
			}
			app.Action = func(c *cli.Context) error {
				return applyReceiveLink(c, &options)
			}
			err := app.Run([]string{"croc"})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret-code")
			require.Equal(t, []string{"existing.example:9009"}, options.RelayCandidates)
		})
	}
}

func TestApplyReceiveLinkFiltersInvalidRelayCandidates(t *testing.T) {
	const code = "carroll-fitted-jam"
	for _, tc := range []struct {
		name     string
		pool     []string
		rawOrder []string
		want     []string
	}{
		{
			name:     "valid primary with invalid fallback",
			pool:     []string{"localhost:0", "relay.example:9009"},
			rawOrder: []string{"relay.example:9009", "localhost:0"},
			want:     []string{"relay.example:9009"},
		},
		{
			name:     "invalid primary falls back to valid entry",
			pool:     []string{"relay.example:9009", "localhost:0"},
			rawOrder: []string{"localhost:0", "relay.example:9009"},
			want:     []string{"relay.example:9009"},
		},
		{
			name:     "keeps valid order and drops invalid middle entry",
			pool:     []string{"bad-relay", "relay-a.example:9009", "relay-b.example:9009"},
			rawOrder: []string{"relay-a.example:9009", "bad-relay", "relay-b.example:9009"},
			want:     []string{"relay-a.example:9009", "relay-b.example:9009"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.rawOrder, publicrelay.LegacyCandidates(code, tc.pool))

			quoted := make([]string, len(tc.pool))
			for i, addr := range tc.pool {
				quoted[i] = fmt.Sprintf("%q", addr)
			}
			body := fmt.Sprintf(`window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":[%s],"relayPassword":"pool-password"};`, strings.Join(quoted, ","))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/config.js", r.URL.RequestURI())
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()

			options := croc.Options{SharedSecret: server.URL + "/?code=" + code}
			app := newApp()
			app.Action = func(c *cli.Context) error { return applyReceiveLink(c, &options) }
			require.NoError(t, app.Run([]string{"croc"}))
			require.Equal(t, tc.want, options.RelayCandidates)
			require.Equal(t, tc.want[0], options.RelayAddress)
			require.Equal(t, "pool-password", options.RelayPassword)
		})
	}
}

func TestReceiveLinkConfigurationCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	app := newApp()
	app.Action = func(c *cli.Context) error {
		return applyReceiveLink(c, &croc.Options{SharedSecret: server.URL + "/?code=secret-code"})
	}
	require.ErrorIs(t, app.RunContext(ctx, []string{"croc"}), context.Canceled)
}

// Run the CLI in a child process so the prompt uses its real stdin reader and
// each input mode is tested with classic mode disabled and isolated settings.
func TestReceiveBrowserLinkInputs(t *testing.T) {
	if mode := os.Getenv("CROC_TEST_RECEIVE_LINK_INPUT"); mode != "" {
		args := []string{"croc", "--no-update-check", "--out", os.Getenv("CROC_TEST_RECEIVE_LINK_OUT")}
		if mode == "argument" {
			args = append(args, os.Getenv("CROC_TEST_RECEIVE_LINK_URL"))
		}
		err := newApp().Run(args)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected output-directory error after link resolution, got %v", err)
		}
		return
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/config.js" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		requests.Add(1)
		_, _ = io.WriteString(w, `window.__CROC_RUNTIME_CONFIG__ = {"relayAddresses":["127.0.0.1:19009"],"relayPassword":"local-password"};`)
	}))
	defer server.Close()
	link := strings.Replace(server.URL, "127.0.0.1", "localhost", 1) + "/?code=carroll-fitted-jam"
	for _, mode := range []string{"argument", "environment", "prompt"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CROC_CONFIG_DIR", t.TempDir())
			t.Setenv("CROC_SECRET", "")
			t.Setenv("CROC_STORE_TOKEN", "")
			for _, variable := range []string{"CROC_RELAY", "CROC_RELAY6", "CROC_PASS"} {
				unsetEnv(t, variable)
			}
			t.Setenv("CROC_TEST_RECEIVE_LINK_INPUT", mode)
			t.Setenv("CROC_TEST_RECEIVE_LINK_URL", link)
			t.Setenv("CROC_TEST_RECEIVE_LINK_OUT", filepath.Join(t.TempDir(), "nonexistent"))
			if mode == "environment" {
				t.Setenv("CROC_SECRET", link)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReceiveBrowserLinkInputs$")
			if mode == "prompt" {
				command.Stdin = strings.NewReader(link + "\n")
			}
			output, err := command.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
	require.EqualValues(t, 3, requests.Load())
}
