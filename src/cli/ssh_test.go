package cli

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/stretchr/testify/require"
)

func TestSSHCommandDefaults(t *testing.T) {
	app := newApp()
	for _, command := range app.Commands {
		if command.Name != "ssh" {
			continue
		}
		command.Action = func(ctx *cli.Context) error {
			require.Equal(t, 12*time.Hour, ctx.Duration("duration"))
			require.Equal(t, 2*time.Minute, ctx.Duration("reconnect-window"))
			require.False(t, ctx.Bool("headless"))
			require.False(t, ctx.Bool("no-reconnect"))
			require.Equal(t, "auto", ctx.String("transport"))
			return nil
		}
		require.NoError(t, app.Run([]string{"croc", "ssh"}))
		return
	}
	t.Fatal("ssh command not found")
}

func TestFormatSSHJoinCommand(t *testing.T) {
	command := formatSSHJoinCommand("acid-acorn-acre-acts-ahead-alien", "", "pass123", false)
	if runtime.GOOS == "windows" {
		require.Equal(t, "croc ssh acid-acorn-acre-acts-ahead-alien", command)
	} else {
		require.Equal(t, "CROC_SECRET='acid-acorn-acre-acts-ahead-alien' croc ssh", command)
	}
	require.Equal(t, command, termui.Plain(formatSSHJoinCommand("acid-acorn-acre-acts-ahead-alien", "", "pass123", true)))
}

func TestFormatSSHJoinCommandIncludesCustomRelay(t *testing.T) {
	command := formatSSHJoinCommand("acid-acorn-acre-acts-ahead-alien", "relay.example:9009", "custom-pass", false)
	if runtime.GOOS == "windows" {
		require.Contains(t, command, `--relay "relay.example:9009"`)
		require.Contains(t, command, `--pass "custom-pass"`)
	} else {
		require.Contains(t, command, "CROC_RELAY='relay.example:9009'")
		require.Contains(t, command, "CROC_PASS='custom-pass'")
	}
}

func TestFormatSSHBrowserLinks(t *testing.T) {
	links := formatSSHBrowserLinks(
		"https://akesi.meowc.at",
		"acid-acorn-acre-acts-ahead-alien",
		"badge-baker-basin-beach-beard-beast",
	)
	require.Equal(t, `  Browser read/write: https://akesi.meowc.at/#ssh?code=acid-acorn-acre-acts-ahead-alien
  Browser read-only:  https://akesi.meowc.at/#ssh?code=badge-baker-basin-beach-beard-beast
`, links)
	require.Equal(t,
		"https://files.example/croc/#ssh?code=word%2Fword+%3F%26",
		sshBrowserURL("https://files.example/croc", "word/word ?&"),
	)
}

func TestFormatShellAssignmentEscapesApostrophes(t *testing.T) {
	require.Equal(t, `CROC_PASS='don'\''t'\''panic'`, formatShellAssignment("CROC_PASS", "don't'panic", false))
}

func TestFormatUnixSSHCodeMessage(t *testing.T) {
	message := formatUnixSSHCodeMessage("acid-acorn-acre-acts-ahead-alien", "", "pass123", false)
	require.Contains(t, message, "process list")
	require.Contains(t, message, "CROC_SECRET='acid-acorn-acre-acts-ahead-alien' croc ssh")
	require.False(t, strings.Contains(message, "\x1b"))
}

func TestWebURLSetting(t *testing.T) {
	run := func(t *testing.T, args ...string) (string, error) {
		t.Helper()
		var got string
		var gotErr error
		app := newApp()
		for _, command := range app.Commands {
			if command.Name == "ssh" {
				command.Action = func(ctx *cli.Context) error {
					got, gotErr = webURLSetting(ctx)
					return nil
				}
			}
		}
		require.NoError(t, app.Run(append([]string{"croc"}, append(args, "ssh")...)))
		return got, gotErr
	}

	t.Run("default", func(t *testing.T) {
		t.Setenv("CROC_WEB_URL", "")
		got, err := run(t)
		require.NoError(t, err)
		require.Equal(t, "https://akesi.meowc.at", got)
	})
	t.Run("environment", func(t *testing.T) {
		t.Setenv("CROC_WEB_URL", "https://files.example/croc/")
		got, err := run(t)
		require.NoError(t, err)
		require.Equal(t, "https://files.example/croc", got)
	})
	t.Run("flag", func(t *testing.T) {
		t.Setenv("CROC_WEB_URL", "https://env.example")
		got, err := run(t, "--web-url", "http://127.0.0.1:9014/")
		require.NoError(t, err)
		require.Equal(t, "http://127.0.0.1:9014", got)
	})
	for _, invalid := range []string{"akesi.meowc.at", "ftp://akesi.meowc.at", "https://", "https://a.example/?x=1", "https://a.example/#ssh", "https://user@a.example"} {
		t.Run("rejects "+invalid, func(t *testing.T) {
			t.Setenv("CROC_WEB_URL", "")
			_, err := run(t, "--web-url", invalid)
			require.Error(t, err)
		})
	}
}
