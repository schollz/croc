package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/internal/banner"
	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/stretchr/testify/require"
)

// Public test vectors from the trial. No signing key is needed to run tests.
const signedBanner = "v1:JzE8TdrLwvJ5PcdxhhMgqFXxDWyIxWJ+l/WZq4beZM50OBWUWqkBX3HeoABHf/IVZKp595MSsxSZa4vFlWdwCg==:help is needed|Donations have covered 80% of the $320/month server costs.|Your contribution is needed to sustain this service.|Every $1 helps sustain croc: https://github.com/sponsors/schollz|                        BTC: 3DkN7b4X2qBHA6je6UsnmkcLPJNsrKYN2Y|                     PayPal: https://paypal.me/zackscholl"

const signedBlank = "v1:Tbq5i0FL9BWtBXDJFh0XLtJ23aWmBjYx6AHRXdj36Cy17ynkuIT2XzQTi0ogUaLvICrTVos/puBdDruxqtQJBw==:"

func runBanner(t *testing.T, ctx context.Context, lookup lookupMessageTXT, args ...string) string {
	t.Helper()
	app := newApp()
	app.Writer, app.ErrWriter = io.Discard, io.Discard
	var out strings.Builder
	app.OnParsed = func(c *cli.Context) {
		showStartupMessage(c, &out, false, lookup)
	}
	require.NoError(t, app.RunContext(ctx, append([]string{"croc"}, args...)))
	return out.String()
}

func setupBannerTest(t *testing.T) string {
	t.Helper()
	unsetEnv(t, "CROC_RELAY")
	unsetEnv(t, "CROC_RELAY6")
	dir := t.TempDir()
	t.Setenv("CROC_CONFIG_DIR", dir)
	return dir
}

func TestStartupMessage(t *testing.T) {
	setupBannerTest(t)
	require.Equal(t, []string{}, banner.Verify(signedBlank))
	require.Nil(t, banner.Verify(signedBlank+"unsigned text"))
	want, err := os.ReadFile("testdata/banner.txt")
	require.NoError(t, err)
	for _, test := range []struct {
		name    string
		records []string
		err     error
		want    string
	}{
		{"signed", []string{signedBanner}, nil, string(want)},
		{"signed blank", []string{signedBlank}, nil, ""},
		{"missing", nil, nil, ""},
		{"empty", []string{""}, nil, ""},
		{"ambiguous", []string{signedBanner, signedBanner}, nil, ""},
		{"error", []string{signedBanner}, errors.New("offline"), ""},
		{"tampered", []string{strings.Replace(signedBanner, "80%", "90%", 1)}, nil, ""},
		{"wrong version", []string{"v2" + signedBanner[2:]}, nil, ""},
		{"invalid base64", []string{"v1:!:test"}, nil, ""},
		{"oversize", []string{strings.Repeat("A", 1025)}, nil, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := runBanner(t, t.Context(), func(context.Context, string, string, string) ([]string, error) {
				return test.records, test.err
			}, "--help")
			require.Equal(t, test.want, got)
		})
	}
	var out strings.Builder
	writeStartupMessage(&out, true, []string{"Hi", "界界", "Note: yes"})
	require.Contains(t, out.String(), termui.Bold+termui.BrightMagenta+"Hi"+termui.Reset)
	require.Equal(t, "+-----------+\n|    Hi     |\n| 界界      |\n| Note: yes |\n+-----------+\n", termui.Plain(out.String()))
}

func TestStartupMessagePolicy(t *testing.T) {
	dir := setupBannerTest(t)
	t.Setenv("SOCKS5_PROXY", "")
	t.Setenv("HTTP_PROXY", "")
	check := func(t *testing.T, args string, skip bool, socks, http string) {
		t.Helper()
		calls := make(chan []string, 2)
		got := runBanner(t, t.Context(), func(ctx context.Context, name, socks, http string) ([]string, error) {
			calls <- []string{name, socks, http}
			return []string{signedBanner}, nil
		}, strings.Fields(args)...)
		if skip {
			require.Empty(t, got)
			require.Empty(t, calls)
		} else {
			require.NotEmpty(t, got)
			require.Len(t, calls, 1)
			require.Equal(t, []string{"message.getcroc.com", socks, http}, <-calls)
		}
	}
	for _, test := range []struct {
		args        string
		skip        bool
		socks, http string
	}{
		{"--version", true, "", ""},
		{"-v", true, "", ""},
		{"--local --help", false, "", ""},
		{"--quiet send --help", false, "", ""},
		{"--no-update-check --help", false, "", ""},
		{"--ip 127.0.0.1:9009 --help", false, "", ""},
		{"--relay " + models.DEFAULT_RELAY + " send --help", false, "", ""},
		{"--relay6 " + models.DEFAULT_RELAY6 + " --help", false, "", ""},
		{"--relay private.example:9009 send --help", true, "", ""},
		{"--relay6 [::1]:9009 --help", true, "", ""},
		{"--remember --relay private.example:9009 store --help", true, "", ""},
		{"--socks5 global send --help", false, "global", ""},
		{"--socks5 global send --socks5 local --help", false, "local", ""},
		{"store --connect proxy --help", false, "", "proxy"},
		{"--connect global --help", false, "", "global"},
	} {
		t.Run(test.args, func(t *testing.T) {
			check(t, test.args, test.skip, test.socks, test.http)
		})
	}
	t.Run("environment", func(t *testing.T) {
		t.Setenv("CROC_RELAY", "private.example:9009")
		check(t, "send --help", true, "", "")
		check(t, "--relay "+models.DEFAULT_RELAY+" send --help", false, "", "")
		t.Setenv("CROC_RELAY", models.DEFAULT_RELAY)
		t.Setenv("CROC_RELAY6", "[::1]:9009")
		check(t, "--help", true, "", "")
	})
	t.Run("remembered settings", func(t *testing.T) {
		send := filepath.Join(dir, "send.json")
		receive := filepath.Join(dir, "receive.json")
		require.NoError(t, os.WriteFile(receive, []byte(`{"OnlyLocal":true,"RelayAddress":"default"}`), 0600))
		require.NoError(t, os.WriteFile(send, []byte(`{"Quiet":true,"RelayAddress6":"default"}`), 0600))
		check(t, "--help", false, "", "")
		check(t, "send --help", false, "", "")

		require.NoError(t, os.WriteFile(send, []byte(`{"RelayAddress":"non-default: private.example:9009"}`), 0600))
		check(t, "send --help", true, "", "")
		check(t, "store --help", true, "", "")
		check(t, "--help", false, "", "")
		check(t, "--remember send --help", false, "", "")
		check(t, "--relay "+models.DEFAULT_RELAY+" send --help", false, "", "")

		require.NoError(t, os.WriteFile(receive, []byte(`{"RelayAddress6":"non-default: [::1]:9009"}`), 0600))
		check(t, "--help", true, "", "")
		check(t, "--relay "+models.DEFAULT_RELAY+" --help", false, "", "")
		t.Setenv("CROC_RELAY6", models.DEFAULT_RELAY6)
		check(t, "--help", false, "", "")
	})
}

func TestStartupMessageDeadline(t *testing.T) {
	setupBannerTest(t)
	for _, cancelEarly := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		remaining := make(chan time.Duration, 1)
		start := time.Now()
		got := runBanner(t, ctx, func(ctx context.Context, _, _, _ string) ([]string, error) {
			deadline, _ := ctx.Deadline()
			remaining <- time.Until(deadline)
			if cancelEarly {
				cancel()
			}
			// Simulate a platform resolver that ignores cancellation.
			select {
			case <-release:
			case <-time.After(2 * time.Second):
			}
			return []string{signedBanner}, nil
		}, "--help")
		elapsed := time.Since(start)
		close(release)
		cancel()
		require.Empty(t, got)
		require.Len(t, remaining, 1)
		require.LessOrEqual(t, <-remaining, 200*time.Millisecond)
		if cancelEarly {
			require.Less(t, elapsed, 200*time.Millisecond)
		} else {
			require.GreaterOrEqual(t, elapsed, 200*time.Millisecond)
			require.Less(t, elapsed, time.Second)
		}
	}
}
