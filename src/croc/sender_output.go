package croc

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/croc/v11/src/termui"
)

const (
	secretColorPrefix = termui.Yellow
	colorReset        = termui.Reset
)

func colorSecret(secret string, enabled bool) string {
	if !enabled {
		return secret
	}
	return termui.Secret(secret, true)
}

// shellQuote returns s quoted for a POSIX shell when it contains characters a
// shell would interpret, so the printed receive command can be pasted as is.
// Plain values such as relay addresses and generated codes are left untouched.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./_-", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// The printed command and extended clipboard use the same flags.
func receiveInstructions(opts Options) (string, string) {
	var flags strings.Builder
	// A custom --relay6 is used on its own and leaves RelayAddress empty.
	relayFlag, relayAddress := "--relay ", opts.RelayAddress
	if relayAddress == "" && opts.RelayAddress6 != "" {
		relayFlag, relayAddress = "--relay6 ", opts.RelayAddress6
	}
	// Public relay codes already determine the rendezvous address on receivers.
	if opts.PublicRelay {
		relayAddress = ""
	}
	if relayAddress != "" && relayAddress != models.DEFAULT_RELAY && !opts.OnlyLocal {
		flags.WriteString(relayFlag + shellQuote(relayAddress) + " ")
	}
	if opts.RelayPassword != models.DEFAULT_PASSPHRASE {
		flags.WriteString("--pass " + shellQuote(opts.RelayPassword) + " ")
	}
	if opts.PAKE == pakekey.ModePQ {
		flags.WriteString("--pake pq ")
	}
	webURL := ""
	if opts.Transport != TransportDERP {
		// Receive links require a port even if the sender omitted it.
		webURL = webReceiveURL(opts.WebOrigin, opts.SharedSecret, normalizeRelayAddress(relayAddress))
		if opts.PAKE == pakekey.ModePQ {
			webURL += "&pake=pq"
		}
	}
	return flags.String(), webURL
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

func formatSendInstructions(secret, flags, webURL, clipboardNotice string, colorEnabled bool) string {
	if clipboardNotice != "" {
		clipboardNotice = " (" + clipboardNotice + ")"
	}
	instructions := fmt.Sprintf(`On the other computer, run:
  croc %s%s%s
`, flags, colorSecret(shellQuote(secret), colorEnabled), clipboardNotice)
	if webURL != "" {
		instructions += fmt.Sprintf(`
Or open:
  %s
`, webURL)
	}
	return instructions
}

func formatClipboardText(secret, flags string, extended bool) string {
	if !extended {
		return secret
	}
	if quoted := shellQuote(secret); quoted != secret {
		return fmt.Sprintf("CROC_SECRET=%s croc %s", quoted, strings.TrimSpace(flags))
	}
	return fmt.Sprintf("CROC_SECRET=%q croc %s", secret, strings.TrimSpace(flags))
}
