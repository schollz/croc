package banner

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSign(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	record, err := Sign(key, "Title\r\n  Another: line\r\n")
	require.NoError(t, err)
	parts := strings.SplitN(record, ":", 3)
	require.Equal(t, "Title|  Another: line", parts[2])
	require.True(t, ed25519.Verify(pub, []byte("v1:"+parts[2]), mustDecode(t, parts[1])))
	require.Nil(t, Verify(record), "a different key must be rejected")
	for _, bad := range []string{"two|lines", "\nempty title", "a\n\nb", "a\t", "\x1b[2J", "x\ry", "\u202etest", "\xff", "\u009b", strings.Repeat("a", 121), strings.Repeat("a\n", 11), strings.Repeat(strings.Repeat("a", 100)+"\n", 10)} {
		_, err := Sign(key, bad)
		require.Error(t, err, "%q", bad)
	}
}

func TestSignBlankMessage(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	want := "v1:" + base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte("v1:"))) + ":"
	for _, input := range []string{"", "\n", " \n", "\t", "\r\n \t\r\n"} {
		record, err := Sign(key, input)
		require.NoError(t, err)
		require.Equal(t, want, record)
		require.Nil(t, Verify(record), "a blank message still requires the trusted key")
	}
}

func mustDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	require.NoError(t, err)
	return b
}
