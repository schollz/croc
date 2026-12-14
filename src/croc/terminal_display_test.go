package croc

import (
	"strings"
	"testing"
)

func TestQuotedFilename(t *testing.T) {
	if got := quotedFilename("croc.txt", false); got != "'croc.txt'" {
		t.Fatalf("plain filename = %q", got)
	}
	if got := quotedFilename("croc.txt", true); got != "'\x1b[1mcroc.txt\x1b[0m'" {
		t.Fatalf("styled filename = %q", got)
	}
}

func TestDisplayMachineID(t *testing.T) {
	const hexID = "bfc0314b199d438c9a1d6fbbc89966b4"
	const uuid = "550E8400-E29B-41D4-A716-446655440000"
	for _, id := range []string{hexID, uuid, "web-" + uuid} {
		if got := displayMachineID(id); got != id {
			t.Errorf("displayMachineID(%q) = %q", id, got)
		}
	}
	for _, id := range []string{
		"", hexID[:31], "web-" + hexID, strings.Repeat("a", 4096),
		hexID + "\n", "\x1b[0m" + uuid, "web-" + uuid + "\a", hexID[:31] + "\u202e",
	} {
		if displayMachineID(id) != "unknown" {
			t.Errorf("accepted invalid machine ID %.60q", id)
		}
	}
}

func TestDisplayIP(t *testing.T) {
	for input, want := range map[string]string{
		" 127.0.0.1:9009 ":        "127.0.0.1",
		"192.168.0.1":             "192.168.0.1",
		"[2001:db8::1]":           "2001:db8::1",
		"[2001:DB8::0001]:9009":   "2001:db8::1",
		"fe80::1%eth0":            "fe80::1",
		"[fe80::1%zone\x1b]:9009": "fe80::1",
		"relay.example.com:9009":  "",
		"127.0.0.1:invalid":       "",
		"192.168.0.1\x1b[0m":      "",
		"":                        "",
	} {
		if got := displayIP(input); got != want {
			t.Errorf("displayIP(%q) = %q; want %q", input, got, want)
		}
	}
}

func TestPeerIP(t *testing.T) {
	tests := map[string]string{
		"71.212.143.50:43760":    "71.212.143.50",
		"127.0.0.1:51324":        "127.0.0.1",
		"[2001:db8::1]:43760":    "2001:db8::1",
		"2001:db8::1":            "2001:db8::1",
		"relay.example.com:9009": "relay.example.com",
		" 71.212.143.50:43760 ":  "71.212.143.50",
	}
	for input, want := range tests {
		if got := peerIP(input); got != want {
			t.Errorf("peerIP(%q) = %q; want %q", input, got, want)
		}
	}
}

func TestFormatTransferDirection(t *testing.T) {
	tests := []struct {
		name       string
		isSender   bool
		peerToPeer bool
		local      string
		peer       string
		want       string
	}{
		{name: "sender relay", isSender: true, local: "198.51.100.10:4000", peer: "203.0.113.20:5000", want: "->203.0.113.20"},
		{name: "receiver relay", local: "198.51.100.10:4000", peer: "203.0.113.20:5000", want: "<-203.0.113.20"},
		{name: "sender peer-to-peer", isSender: true, peerToPeer: true, local: "198.51.100.10:4000", peer: "203.0.113.20:5000", want: "198.51.100.10->203.0.113.20"},
		{name: "receiver peer-to-peer", peerToPeer: true, local: "198.51.100.10:4000", peer: "203.0.113.20:5000", want: "198.51.100.10<-203.0.113.20"},
		{name: "peer-to-peer without local endpoint", isSender: true, peerToPeer: true, peer: "203.0.113.20:5000", want: "->203.0.113.20"},
		{name: "invalid peer", peer: "bad\rpeer", want: "<-unknown"},
		{name: "invalid local endpoint", peerToPeer: true, isSender: true, local: "bad\x1b[0m", peer: "fe80::1%eth0", want: "->fe80::1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := formatTransferDirection(test.isSender, test.peerToPeer, test.local, test.peer)
			if got != test.want {
				t.Fatalf("transfer direction = %q; want %q", got, test.want)
			}
		})
	}
}

func TestPreferredPeerIP(t *testing.T) {
	if got := preferredPeerIP("10.0.0.2:9009", "bad\x1b[0m"); got != "10.0.0.2" {
		t.Fatalf("invalid peer displaced private fallback: %q", got)
	}
	if got := preferredPeerIP("10.0.0.2:9009", "198.51.100.23:43760"); got != "198.51.100.23" {
		t.Fatalf("public peer IP = %q; want 198.51.100.23", got)
	}
	if got := preferredPeerIP("198.51.100.23:9009", "10.0.0.2:43760"); got != "198.51.100.23" {
		t.Fatalf("public route IP = %q; want 198.51.100.23", got)
	}
	if got := preferredPeerIP("10.0.0.2:9009", ""); got != "10.0.0.2" {
		t.Fatalf("fallback peer IP = %q; want 10.0.0.2", got)
	}
}

func TestPreferredPublicIP(t *testing.T) {
	if got := preferredPublicIP("10.0.0.2:43760", []string{"172.17.0.1", "198.51.100.23"}); got != "198.51.100.23" {
		t.Fatalf("public interface IP = %q; want 198.51.100.23", got)
	}
	if got := preferredPublicIP("71.212.143.50:43760", []string{"192.168.1.2"}); got != "71.212.143.50" {
		t.Fatalf("public relay IP = %q; want 71.212.143.50", got)
	}
	if got := preferredPublicIP("10.0.0.2:43760", []string{"172.17.0.1"}); got != "10.0.0.2" {
		t.Fatalf("private fallback IP = %q; want 10.0.0.2", got)
	}
}

func TestFormatNoTransferSummary(t *testing.T) {
	files := []FileInfo{{FolderRemote: ".", Name: "test"}}
	if got := formatNoTransferSummary(files, 1, false); got != "\rAlready up to date: 'test'\n" {
		t.Fatalf("unchanged summary = %q", got)
	}
	if got := formatNoTransferSummary(files, 0, false); got != "\rNo files transferred.\n" {
		t.Fatalf("generic summary = %q", got)
	}

	colored := formatNoTransferSummary(files, 1, true)
	if strings.Contains(colored, "\x1b[32m") {
		t.Fatalf("summary status should be plain: %q", colored)
	}
	if !strings.Contains(colored, "'\x1b[1mtest\x1b[0m'") {
		t.Fatalf("filename is not emphasized: %q", colored)
	}
}

func TestReceiveStatusReplacesAndClearsTerminalLine(t *testing.T) {
	var output strings.Builder
	width := writeReceiveStatus(&output, 0, receiveStatusOpeningTransferChannels)
	width = writeReceiveStatus(&output, width, receiveStatusWaitingForFileList)
	clearReceiveStatus(&output, width)

	padding := strings.Repeat(
		" ",
		len(receiveStatusOpeningTransferChannels)-len(receiveStatusWaitingForFileList),
	)
	want := receiveStatusOpeningTransferChannels +
		"\r" + receiveStatusWaitingForFileList + padding +
		"\r" + strings.Repeat(" ", len(receiveStatusWaitingForFileList)) + "\r"
	if got := output.String(); got != want {
		t.Fatalf("receive status output = %q; want %q", got, want)
	}
}
