package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"github.com/schollz/croc/v11/internal/banner"
	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/termui"
)

const startupTimeout = 200 * time.Millisecond

type lookupMessageTXT func(ctx context.Context, name, socks5, httpProxy string) ([]string, error)

func showStartupMessage(c *cli.Context, out io.Writer, color bool, lookup lookupMessageTXT) {
	if c.Err() != nil || skipStartupMessage(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Context, startupTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	socks5, httpProxy := proxyFlag(c, "socks5"), proxyFlag(c, "connect")

	// A platform resolver may outlive the deadline. Only the caller writes
	// output, and a late result can always be sent without blocking.
	result := make(chan []string, 1)
	go func() {
		records, err := lookup(ctx, "message.getcroc.com", socks5, httpProxy)
		if err != nil || len(records) != 1 {
			result <- nil
			return
		}
		result <- banner.Verify(records[0])
	}()
	select {
	case <-ctx.Done():
	case lines := <-result:
		if len(lines) > 0 && ctx.Err() == nil && time.Now().Before(deadline) {
			writeStartupMessage(out, color, lines)
		}
	}
}

// send and store also define proxy flags locally. An unset command flag
// must not hide an explicit global proxy behind its empty or env default.
func proxyFlag(c *cli.Context, name string) string {
	for _, scope := range c.Lineage() {
		if slices.Contains(scope.LocalFlagNames(), name) {
			return scope.String(name)
		}
	}
	return c.String(name)
}

func skipStartupMessage(c *cli.Context) bool {
	if c.String("relay") != models.DEFAULT_RELAY || c.String("relay6") != models.DEFAULT_RELAY6 {
		return true
	}
	if c.Bool("remember") || (c.IsSet("relay") && c.IsSet("relay6")) {
		return false
	}
	// The banner precedes the normal transfer option loading.
	var file string
	switch c.Command.Name {
	case "send", "store":
		file = getSendConfigFile(false)
	case "":
		file, _ = getReceiveConfigFile(false)
	default:
		return false
	}
	var saved struct{ RelayAddress, RelayAddress6 string }
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &saved) != nil {
		return false
	}
	return resolveRelayAddress(c, "relay", models.DEFAULT_RELAY, saved.RelayAddress) != models.DEFAULT_RELAY ||
		resolveRelayAddress(c, "relay6", models.DEFAULT_RELAY6, saved.RelayAddress6) != models.DEFAULT_RELAY6
}

func writeStartupMessage(out io.Writer, color bool, lines []string) {
	width := 0
	for _, line := range lines {
		width = max(width, uniseg.StringWidth(line))
	}
	border := termui.Color("+"+strings.Repeat("-", width+2)+"+", termui.Magenta, color)
	side := termui.Color("|", termui.Magenta, color)
	fmt.Fprintln(out, border)
	for i, line := range lines {
		padding := width - uniseg.StringWidth(line)
		switch {
		case i == 0:
			line = strings.Repeat(" ", padding/2) + termui.Color(line, termui.Bold+termui.BrightMagenta, color)
			padding -= padding / 2
		case i == 1:
			line = termui.Color(line, termui.Bold+termui.Magenta, color)
		default:
			// Highlight the value in a label/value pair. Indented labels
			// retain their original alignment and terminal foreground.
			if label, value, ok := strings.Cut(line, ": "); ok {
				label += ":"
				if !strings.HasPrefix(label, " ") {
					label = termui.Color(label, termui.Magenta, color)
				}
				line = label + " " + termui.Color(value, termui.BrightMagenta, color)
			} else {
				line = termui.Color(line, termui.Magenta, color)
			}
		}
		fmt.Fprintf(out, "%s %s%s %s\n", side, line, strings.Repeat(" ", padding), side)
	}
	fmt.Fprintln(out, border)
}
