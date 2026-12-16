package webrelay

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
)

const (
	loginCookie      = "croc_session"
	loginPath        = "/login"
	loginLifetime    = 12 * time.Hour
	loginFailDelay   = time.Second
	maxLoginFailures = 4
	maxLoginBody     = 8 << 10
)

//go:embed login.html
var loginHTML string

var loginPage = template.Must(template.New("login").Parse(loginHTML))

// loginGate requires a signed session cookie for every route except /healthz.
// Sessions are signed with a key created at startup, so a restart signs
// everyone out and nothing has to be stored.
type loginGate struct {
	user     [sha256.Size]byte
	password [sha256.Size]byte
	key      []byte
	failures chan struct{}
	next     http.Handler
}

func newLoginGate(user, password string, next http.Handler) (*loginGate, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &loginGate{
		user:     sha256.Sum256([]byte(user)),
		password: sha256.Sum256([]byte(password)),
		key:      key,
		failures: make(chan struct{}, maxLoginFailures),
		next:     next,
	}, nil
}

func (g *loginGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/healthz":
		g.next.ServeHTTP(w, r)
	case r.URL.Path == loginPath && r.Method == http.MethodPost:
		g.login(w, r)
	case g.signedIn(r):
		if r.URL.Path == loginPath {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		g.next.ServeHTTP(w, r)
	case r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html"):
		g.show(w, localPath(r.URL.RequestURI()), "", http.StatusOK)
	default:
		http.Error(w, "sign in first", http.StatusUnauthorized)
	}
}

func (g *loginGate) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "cross-site sign-in is not allowed", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid sign-in form", http.StatusBadRequest)
		return
	}
	next := localPath(r.PostForm.Get("next"))
	user := sha256.Sum256([]byte(strings.TrimSpace(r.PostForm.Get("username"))))
	password := sha256.Sum256([]byte(r.PostForm.Get("password")))
	if subtle.ConstantTimeCompare(user[:], g.user[:])&subtle.ConstantTimeCompare(password[:], g.password[:]) != 1 {
		// Slow guessing down without letting it tie up many requests.
		select {
		case g.failures <- struct{}{}:
			time.Sleep(loginFailDelay)
			<-g.failures
			log.Infof("web sign-in failed")
			g.show(w, next, "That username or password is not right.", http.StatusUnauthorized)
		default:
			g.show(w, next, "Too many attempts. Wait a moment and try again.", http.StatusTooManyRequests)
		}
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     loginCookie,
		Value:    g.session(time.Now().Add(loginLifetime)),
		Path:     "/",
		MaxAge:   int(loginLifetime.Seconds()),
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (g *loginGate) show(w http.ResponseWriter, next, problem string, status int) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		http.Error(w, "could not create the sign-in page", http.StatusInternalServerError)
		return
	}
	nonce := hex.EncodeToString(random)
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Referrer-Policy", "same-origin")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+nonce+
		"'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_ = loginPage.Execute(w, struct{ Nonce, Next, Error string }{nonce, next, problem})
}

func (g *loginGate) sign(expires string) string {
	mac := hmac.New(sha256.New, g.key)
	mac.Write([]byte(expires))
	return hex.EncodeToString(mac.Sum(nil))
}

func (g *loginGate) session(expires time.Time) string {
	value := strconv.FormatInt(expires.Unix(), 10)
	return value + "." + g.sign(value)
}

func (g *loginGate) signedIn(r *http.Request) bool {
	cookie, err := r.Cookie(loginCookie)
	if err != nil {
		return false
	}
	expires, signature, found := strings.Cut(cookie.Value, ".")
	if !found || !hmac.Equal([]byte(signature), []byte(g.sign(expires))) {
		return false
	}
	seconds, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && time.Now().Unix() < seconds
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && strings.EqualFold(parsed.Host, r.Host)
}

// localPath returns target when it is a path on this site, and "/" otherwise.
func localPath(target string) string {
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" ||
		!strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") ||
		strings.Contains(target, `\`) || parsed.Path == loginPath {
		return "/"
	}
	return parsed.RequestURI()
}
