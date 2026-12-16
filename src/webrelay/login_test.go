package webrelay

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loginServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	host, port := startEchoServer(t)
	handler, err := Handler(Config{
		RelayHost:      host,
		AllowedPorts:   []string{port},
		OriginPatterns: []string{"example.test"},
		StaticFiles:    testSite(),
		LoginUser:      "ada",
		LoginPassword:  "correct horse",
	})
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, port
}

func postLogin(t *testing.T, client *http.Client, server, user, password, next string, header http.Header) *http.Response {
	t.Helper()
	form := url.Values{"username": {user}, "password": {password}, "next": {next}}
	request, err := http.NewRequest(http.MethodPost, server+"/login", strings.NewReader(form.Encode()))
	require.NoError(t, err)
	for key, values := range header {
		request.Header[key] = values
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func noRedirects() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func TestLoginIsOffByDefault(t *testing.T) {
	handler, err := Handler(Config{RelayHost: "127.0.0.1", AllowedPorts: []string{"9009"}, StaticFiles: testSite()})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/config.js", nil))
	assert.Equal(t, http.StatusOK, recorder.Code)
}

func TestLoginNeedsBothUserAndPassword(t *testing.T) {
	for _, config := range []Config{{LoginUser: "ada"}, {LoginPassword: "secret"}} {
		config.RelayHost, config.StaticFiles = "127.0.0.1", testSite()
		_, err := Handler(config)
		assert.Error(t, err)
	}
}

func TestLoginProtectsEverythingButHealth(t *testing.T) {
	server, port := loginServer(t)
	for path, want := range map[string]int{
		"/": http.StatusUnauthorized, "/config.js": http.StatusUnauthorized, "/assets/app.js": http.StatusUnauthorized,
		"/api/v1/store/transfers": http.StatusUnauthorized, "/ws?relay=0&port=" + port: http.StatusUnauthorized,
		"/healthz": http.StatusOK,
	} {
		response, err := http.Get(server.URL + path)
		require.NoError(t, err)
		_ = response.Body.Close()
		assert.Equal(t, want, response.StatusCode, path)
		assert.Empty(t, response.Header.Get("WWW-Authenticate"), path)
	}
}

func TestLoginPageKeepsTheRequestedLink(t *testing.T) {
	server, _ := loginServer(t)
	request, err := http.NewRequest(http.MethodGet, server.URL+"/?code=one-two-three", nil)
	require.NoError(t, err)
	request.Header.Set("Accept", "text/html")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	body := new(strings.Builder)
	_, err = io.Copy(body, response.Body)
	require.NoError(t, err)
	assert.Contains(t, body.String(), `value="/?code=one-two-three"`)
	assert.Contains(t, body.String(), `autocomplete="username"`)
	assert.Contains(t, body.String(), `autocomplete="current-password"`)
	assert.Equal(t, "no-store", response.Header.Get("Cache-Control"))
}

func TestLoginRejectsWrongDetails(t *testing.T) {
	server, _ := loginServer(t)
	for _, details := range [][2]string{{"ada", "wrong"}, {"bob", "correct horse"}, {"", ""}} {
		response := postLogin(t, noRedirects(), server.URL, details[0], details[1], "/", nil)
		assert.Equal(t, http.StatusUnauthorized, response.StatusCode)
		assert.Empty(t, response.Cookies())
	}
	response := postLogin(t, noRedirects(), server.URL, "ada", "correct horse", "/", http.Header{"Origin": {"https://evil.test"}})
	assert.Equal(t, http.StatusForbidden, response.StatusCode)
}

func TestLoginGrantsTheSiteAndTheWebSocket(t *testing.T) {
	server, port := loginServer(t)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := noRedirects()
	client.Jar = jar
	response := postLogin(t, client, server.URL, "ada", "correct horse", "/?code=one-two-three", http.Header{"Origin": {server.URL}})
	require.Equal(t, http.StatusSeeOther, response.StatusCode)
	assert.Equal(t, "/?code=one-two-three", response.Header.Get("Location"))
	require.Len(t, response.Cookies(), 1)
	assert.True(t, response.Cookies()[0].HttpOnly)
	assert.False(t, response.Cookies()[0].Secure, "plain HTTP on localhost must keep working")

	page, err := client.Get(server.URL + "/config.js")
	require.NoError(t, err)
	_ = page.Body.Close()
	assert.Equal(t, http.StatusOK, page.StatusCode)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws?relay=0&port="+port, &websocket.DialOptions{
		HTTPClient: &http.Client{Jar: jar}, HTTPHeader: http.Header{"Origin": {"https://example.test"}},
	})
	require.NoError(t, err)
	_ = connection.CloseNow()
}

func TestLoginCookieIsSecureBehindHTTPS(t *testing.T) {
	server, _ := loginServer(t)
	response := postLogin(t, noRedirects(), server.URL, "ada", "correct horse", "/", http.Header{"X-Forwarded-Proto": {"https"}})
	require.Len(t, response.Cookies(), 1)
	assert.True(t, response.Cookies()[0].Secure)
}

func TestLoginRejectsForgedAndExpiredSessions(t *testing.T) {
	gate := &loginGate{key: []byte("key")}
	for value, want := range map[string]bool{
		gate.session(time.Now().Add(time.Hour)):  true,
		gate.session(time.Now().Add(-time.Hour)): false,
		"9999999999.00":                          false,
		"nonsense":                               false,
	} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.AddCookie(&http.Cookie{Name: loginCookie, Value: value})
		assert.Equal(t, want, gate.signedIn(request), value)
	}
}

func TestLoginOnlyRedirectsWithinTheSite(t *testing.T) {
	for _, target := range []string{"https://evil.test/", "//evil.test", `/\evil.test`, "javascript:alert(1)", "", "/login"} {
		assert.Equal(t, "/", localPath(target), target)
	}
	assert.Equal(t, "/s/abc?x=1", localPath("/s/abc?x=1"))
}
