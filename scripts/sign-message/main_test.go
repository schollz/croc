package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSigningKey(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	seed := base64.StdEncoding.EncodeToString(key.Seed())
	private := "CROC_MESSAGE_PRIVATE_KEY=" + seed
	public := "CROC_MESSAGE_PUBLIC_KEY=" + base64.StdEncoding.EncodeToString(pub)
	for _, newline := range []string{"\n", "\r\n"} {
		config := strings.Join([]string{"# comment", private, "CLOUDFLARE_API_TOKEN=unused", public}, newline)
		got, err := signingKey(config)
		require.NoError(t, err)
		require.True(t, key.Equal(got))
	}
	for _, config := range []string{
		private, public, "CROC_MESSAGE_PRIVATE_KEY=invalid!\n" + public,
		private + "\nCROC_MESSAGE_PUBLIC_KEY=" + seed,
	} {
		_, err := signingKey(config)
		require.Error(t, err)
		require.NotContains(t, err.Error(), seed)
	}
}
