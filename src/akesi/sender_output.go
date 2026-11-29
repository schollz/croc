package akesi

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/homura-ai/akesi/src/termui"
)

func formatUnlimitedPortForwardNotice(ports []uint16) string {
	return fmt.Sprintf("\nRouter port forwarding: akesi is requesting unlimited TCP forwards for ports %v.\n"+
		"Normal shutdown removes them. A crash can leave them behind indefinitely.\n"+
		"After akesi has stopped, run: akesi cleanup-ports\n\n", ports)
}

func formatHostedInvitationNotice(address netip.AddrPort) string {
	if !address.IsValid() {
		return ""
	}
	return fmt.Sprintf("Hosted invitation: anyone who sees this code can learn your public IP address (%s).\n\n", address.Addr())
}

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

func formatSendInstructions(secret, flags, webURL, clipboardNotice string, colorEnabled bool) string {
	if clipboardNotice != "" {
		clipboardNotice = " (" + clipboardNotice + ")"
	}
	instructions := fmt.Sprintf(`On the other computer, run:
  akesi %s%s%s
`, flags, colorSecret(secret, colorEnabled), clipboardNotice)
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
	return fmt.Sprintf("AKESI_SECRET=%q akesi %s", secret, strings.TrimSpace(flags))
}
