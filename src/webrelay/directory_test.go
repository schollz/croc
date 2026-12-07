package webrelay

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/stretchr/testify/require"
)

func TestDirectoryRefreshPreservesSelectedAddress(t *testing.T) {
	current := publicrelay.Directory{Addresses: []string{"alpha.example:9009", "beta.example:9009"}, Source: "dns"}
	server, err := Handler(Config{StaticFiles: testSite(), ResolveRelays: func(context.Context) (publicrelay.Directory, error) { return current, nil }})
	require.NoError(t, err)
	h := server.(*handler)
	acquire := func(query string) string {
		t.Helper()
		address, _, ok := h.acquireRelay(httptest.NewRequest("GET", "/ws?"+query, nil))
		require.True(t, ok)
		return address
	}
	control := acquire("relay=0&port=9009&address=alpha.example:9009")
	current.Addresses = []string{"beta.example:9009", "alpha.example:9009"}
	require.NoError(t, h.refreshDirectory(t.Context(), true))
	// The old index now names beta; the explicit address still names alpha.
	data := acquire("relay=0&port=9010&address=alpha.example:9009")
	require.Equal(t, control, data)
	legacy := acquire("relay=0&port=9009")
	require.Equal(t, "beta.example:9009", legacy)
	h.releaseRelay(legacy)
	current.Addresses = []string{"beta.example:9009"}
	require.NoError(t, h.refreshDirectory(t.Context(), true))
	// An active control connection keeps a removed relay available for data.
	lateData := acquire("relay=0&port=9011&address=alpha.example:9009")
	require.Equal(t, control, lateData)
	for _, address := range []string{control, data, lateData} {
		h.releaseRelay(address)
	}
	_, _, ok := h.acquireRelay(httptest.NewRequest("GET", "/ws?address=alpha.example:9009&port=9010", nil))
	require.False(t, ok)
	_, _, ok = h.acquireRelay(httptest.NewRequest("GET", "/ws?address=arbitrary.example:9009&port=9009", nil))
	require.False(t, ok)
	_, _, ok = h.acquireRelay(httptest.NewRequest("GET", "/ws?address=beta.example:9009&port=22", nil))
	require.False(t, ok)
}

func TestDirectoryRefreshRejectsInvalidUpdateAndPublishesFallback(t *testing.T) {
	current := publicrelay.Directory{Addresses: []string{"valid.example:9009"}, Source: "dns"}
	server, err := Handler(Config{StaticFiles: testSite(), ResolveRelays: func(context.Context) (publicrelay.Directory, error) { return current, nil }})
	require.NoError(t, err)
	h := server.(*handler)
	current.Addresses = []string{"invalid"}
	require.Error(t, h.refreshDirectory(t.Context(), true))
	require.Equal(t, []string{"valid.example:9009"}, h.runtimeConfig.RelayAddresses)
	current.Addresses = []string{"valid.example:22"}
	require.ErrorContains(t, h.refreshDirectory(t.Context(), true), "not allowed")
	require.Equal(t, []string{"valid.example:9009"}, h.runtimeConfig.RelayAddresses)
	current = publicrelay.Directory{Addresses: publicrelay.FallbackRelays(), Previous: []string{"valid.example:9009"}, Source: "fallback"}
	require.NoError(t, h.refreshDirectory(t.Context(), true))
	response := httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest("GET", "/config.js", nil))
	require.Equal(t, 200, response.Code)
	require.Contains(t, response.Body.String(), `"relayAddresses":["1.getcroc.com:9009","2.getcroc.com:9009","3.getcroc.com:9009","4.getcroc.com:9009"]`)
	require.Contains(t, response.Body.String(), `"relayCandidates":["valid.example:9009"]`)
	require.Contains(t, response.Body.String(), `"publicRelay":true`)
}
