package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/schollz/croc/v11/src/comm"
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
	oldSocks5, oldHTTP := comm.Socks5Proxy, comm.HttpProxy
	t.Cleanup(func() { comm.Socks5Proxy, comm.HttpProxy = oldSocks5, oldHTTP })
	comm.Socks5Proxy, comm.HttpProxy = "", proxy.URL

	options := croc.Options{SharedSecret: "http://receive.invalid/?code=carroll-fitted-jam"}
	app := newApp()
	app.Action = func(c *cli.Context) error { return applyReceiveLink(c, &options) }
	require.NoError(t, app.Run([]string{"croc"}))
	require.Equal(t, "relay.invalid:9009", options.RelayAddress)
	require.Equal(t, "proxied-password", options.RelayPassword)
}

func TestReceiveLinkProxy(t *testing.T) {
	oldSocks5, oldHTTP := comm.Socks5Proxy, comm.HttpProxy
	t.Cleanup(func() { comm.Socks5Proxy, comm.HttpProxy = oldSocks5, oldHTTP })
	for _, test := range []struct {
		name, socks5, http, link, want string
	}{
		{name: "none", link: "https://croc.example.org"},
		{name: "socks5", socks5: "127.0.0.1:9050", link: "https://croc.example.org", want: "socks5://127.0.0.1:9050"},
		{name: "http", http: "proxy.example:3128", link: "https://croc.example.org", want: "http://proxy.example:3128"},
		{name: "both", socks5: "127.0.0.1:9050", http: "proxy.example:3128", link: "https://croc.example.org", want: "socks5://127.0.0.1:9050"},
		{name: "scheme", http: "https://proxy.example:3128", link: "https://croc.example.org", want: "https://proxy.example:3128"},
		{name: "localhost", socks5: "127.0.0.1:9050", link: "http://localhost:9014"},
		{name: "local-ip", socks5: "127.0.0.1:9050", link: "http://192.168.1.10:9014"},
		{name: "ipv6-local", socks5: "127.0.0.1:9050", link: "http://[::1]:9014"},
		{name: "invalid", socks5: "user:secret@bad host:1", link: "https://croc.example.org", want: "error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			comm.Socks5Proxy, comm.HttpProxy = test.socks5, test.http
			proxy := receiveLinkProxy()
			if test.socks5 == "" && test.http == "" {
				require.Nil(t, proxy)
				return
			}
			require.NotNil(t, proxy)
			proxyURL, err := proxy(httptest.NewRequest(http.MethodGet, test.link+"/config.js", nil))
			switch test.want {
			case "error":
				require.Error(t, err)
				require.NotContains(t, err.Error(), "secret")
			case "":
				require.NoError(t, err)
				require.Nil(t, proxyURL)
			default:
				require.NoError(t, err)
				require.Equal(t, test.want, proxyURL.String())
			}
		})
	}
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
			app.Action = func(c *cli.Context) error {
				return applyReceiveLink(c, &croc.Options{SharedSecret: server.URL + "/?code=secret-code"})
			}
			err := app.Run([]string{"croc"})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret-code")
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
