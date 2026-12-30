package croc

import (
	"strings"
	"testing"

	"github.com/schollz/croc/v11/src/models"
)

func TestFormatSendInstructionsPlain(t *testing.T) {
	const (
		secret = "acid-pink-fostered-succeeding"
		flags  = "--relay relay.example:9009 "
		webURL = "https://getcroc.com/?code=acid-pink-fostered-succeeding"
	)

	want := `On the other computer, run:
  croc --relay relay.example:9009 acid-pink-fostered-succeeding

Or open:
  https://getcroc.com/?code=acid-pink-fostered-succeeding
`

	got := formatSendInstructions(secret, flags, webURL, "", false)
	if got != want {
		t.Fatalf("plain instructions differ:\nwant: %q\n got: %q", want, got)
	}
	if strings.Contains(got, "\x1b") {
		t.Fatalf("plain instructions contain an ANSI escape: %q", got)
	}
}

func TestFormatSendInstructionsColor(t *testing.T) {
	const (
		secret = "acid-pink-fostered-succeeding"
		flags  = "--relay relay.example:9009 "
		webURL = "https://getcroc.com/?code=acid-pink-fostered-succeeding"
	)

	styledSecret := secretColorPrefix + secret + colorReset
	want := `On the other computer, run:
  croc --relay relay.example:9009 ` + styledSecret + `

Or open:
  https://getcroc.com/?code=acid-pink-fostered-succeeding
`

	got := formatSendInstructions(secret, flags, webURL, "", true)
	if got != want {
		t.Fatalf("colored instructions differ:\nwant: %q\n got: %q", want, got)
	}
	if count := strings.Count(got, secretColorPrefix); count != 1 {
		t.Fatalf("color prefix count = %d; want 1", count)
	}
	urlSection := got[strings.Index(got, "Or open:"):]
	if strings.Contains(urlSection, "\x1b") {
		t.Fatal("browser URL contains an ANSI escape")
	}
}

func TestFormatSendInstructionsClipboardNotice(t *testing.T) {
	const secret = "film-alibi-jet"
	want := `On the other computer, run:
  croc film-alibi-jet (code copied to clipboard)

Or open:
  https://getcroc.com/?code=film-alibi-jet
`

	got := formatSendInstructions(
		secret,
		"",
		"https://getcroc.com/?code=film-alibi-jet",
		"code copied to clipboard",
		false,
	)
	if got != want {
		t.Fatalf("instructions differ:\nwant: %q\n got: %q", want, got)
	}
}

func TestFormatSendInstructionsWithoutBrowserURL(t *testing.T) {
	const secret = "film-alibi-jet"
	want := `On the other computer, run:
  croc film-alibi-jet
`

	got := formatSendInstructions(secret, "", "", "", false)
	if got != want {
		t.Fatalf("instructions differ:\nwant: %q\n got: %q", want, got)
	}
	if strings.Contains(got, "Or open:") || strings.Contains(got, "getcroc.com") {
		t.Fatalf("DERP instructions contain browser receive output: %q", got)
	}
}

func TestFormatClipboardTextHasNoStyling(t *testing.T) {
	const secret = "acid-pink-fostered-succeeding"

	tests := []struct {
		name     string
		extended bool
		want     string
	}{
		{name: "code only", want: secret},
		{
			name:     "extended command",
			extended: true,
			want:     `CROC_SECRET="acid-pink-fostered-succeeding" croc --relay relay.example:9009`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := formatClipboardText(secret, "--relay relay.example:9009 ", test.extended)
			if got != test.want {
				t.Fatalf("clipboard text = %q; want %q", got, test.want)
			}
			if strings.Contains(got, "\x1b") {
				t.Fatalf("clipboard text contains an ANSI escape: %q", got)
			}
		})
	}
}

func TestFormatExtendedClipboardOmitsSenderTransport(t *testing.T) {
	got := formatClipboardText("acid-pink-fostered-succeeding", "--relay relay.example:9009 ", true)
	want := `CROC_SECRET="acid-pink-fostered-succeeding" croc --relay relay.example:9009`
	if got != want {
		t.Fatalf("clipboard text = %q; want %q", got, want)
	}
}

func TestFormatExtendedClipboardShellQuotesSecret(t *testing.T) {
	tests := []struct {
		secret string
		want   string
	}{
		{secret: "my$code-123", want: `CROC_SECRET='my$code-123' croc --pass 'foo&bar'`},
		{secret: "my-code-`id`", want: "CROC_SECRET='my-code-`id`' croc --pass 'foo&bar'"},
		{secret: "it's-my-code", want: `CROC_SECRET='it'\''s-my-code' croc --pass 'foo&bar'`},
	}
	for _, test := range tests {
		if got := formatClipboardText(test.secret, "--pass 'foo&bar' ", true); got != test.want {
			t.Errorf("formatClipboardText(%q) = %q; want %q", test.secret, got, test.want)
		}
	}
}

func TestShellQuote(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "acid-pink-fostered-succeeding", want: "acid-pink-fostered-succeeding"},
		{in: "relay.example:9009", want: "relay.example:9009"},
		{in: "foo&bar", want: "'foo&bar'"},
		{in: "two words", want: "'two words'"},
		{in: "it's", want: `'it'\''s'`},
		{in: "$HOME", want: "'$HOME'"},
		{in: "[::1]:9009", want: "'[::1]:9009'"},
		{in: "", want: "''"},
	}
	for _, test := range tests {
		if got := shellQuote(test.in); got != test.want {
			t.Errorf("shellQuote(%q) = %q; want %q", test.in, got, test.want)
		}
	}
}

func TestFormatSendInstructionsQuotesSecret(t *testing.T) {
	want := `On the other computer, run:
  croc --pass 'foo&bar' 'my code'
`
	got := formatSendInstructions("my code", "--pass 'foo&bar' ", "", "", false)
	if got != want {
		t.Fatalf("instructions differ:\nwant: %q\n got: %q", want, got)
	}
}

func TestReceiveInstructionsRelay(t *testing.T) {
	const link = "https://getcroc.com/?code=1234-relay-flag-test"
	tests := []struct {
		name               string
		opts               Options
		wantFlags, wantURL string
	}{
		{"relay", Options{RelayAddress: "127.0.0.1:9010"}, "--relay 127.0.0.1:9010 ", link + "&relay=127.0.0.1%3A9010"},
		{"relay6", Options{RelayAddress6: "[::1]:9010"}, "--relay6 '[::1]:9010' ", link + "&relay=%5B%3A%3A1%5D%3A9010"},
		{"default port", Options{RelayAddress: "relay.example"}, "--relay relay.example ", link + "&relay=relay.example%3A9009"},
		{"bare ipv6", Options{RelayAddress6: "::1"}, "--relay6 ::1 ", link + "&relay=%5B%3A%3A1%5D%3A9009"},
		{"public", Options{PublicRelay: true, RelayAddress: "relay.example:9009"}, "", link},
		{"local", Options{OnlyLocal: true}, "", link},
		{"derp", Options{Transport: TransportDERP, RelayAddress: "relay.example:9010"}, "--relay relay.example:9010 ", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.SharedSecret = "1234-relay-flag-test"
			tc.opts.RelayPassword = models.DEFAULT_PASSPHRASE
			flags, webURL := receiveInstructions(tc.opts)
			if flags != tc.wantFlags || webURL != tc.wantURL {
				t.Errorf("got (%q, %q), want (%q, %q)", flags, webURL, tc.wantFlags, tc.wantURL)
			}
		})
	}
}
