package libro

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// frontAuth guards Libro's port. Every local process and every web page can
// reach 127.0.0.1, so pages, assets and terminal sockets need the secret of
// this Libro run. The desktop window gets it from its environment; a browser
// or a phone signs in once with a one-time link and keeps it as a cookie.
type frontAuth struct {
	secret string

	mu    sync.Mutex
	codes map[string]time.Time // one-time sign-in codes -> expiry
}

const (
	authPath     = "/_libro/auth"
	loginCodeTTL = 10 * time.Minute
	// authEnv passes the secret to the window, or from a window that started Libro.
	authEnv = "LIBRO_AUTH"
	// authHeader carries the secret from Electron, scoped strictly to Libro's own
	// host and port so no other localhost service receives it.
	authHeader = "X-Libro-Auth"
)

var authSecretPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// newFrontAuth uses the secret of a window that started Libro, else a new one.
// Terminals must not inherit it.
func newFrontAuth() (*frontAuth, error) {
	secret := os.Getenv(authEnv)
	_ = os.Unsetenv(authEnv)
	if !authSecretPattern.MatchString(secret) {
		var err error
		if secret, err = randomHex(32); err != nil {
			return nil, err
		}
	}
	return &frontAuth{secret: secret, codes: map[string]time.Time{}}, nil
}

func randomHex(size int) (string, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}

// authCookieName differs per port: browsers share cookies of one host across ports.
func authCookieName() string {
	return "libro_auth_" + Port()
}

func (a *frontAuth) allowed(req *http.Request) bool {
	if header := req.Header.Get(authHeader); header != "" {
		return subtle.ConstantTimeCompare([]byte(header), []byte(a.secret)) == 1
	}
	cookie, err := req.Cookie(authCookieName())
	return err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(a.secret)) == 1
}

// loginURL returns a one-time link that signs a browser in and opens next.
func (a *frontAuth) loginURL(host, next string) (string, error) {
	code, err := randomHex(16)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	now := time.Now()
	for old, expiry := range a.codes {
		if now.After(expiry) {
			delete(a.codes, old)
		}
	}
	a.codes[code] = now.Add(loginCodeTTL)
	a.mu.Unlock()
	query := url.Values{"code": {code}}
	if next != "" && next != "/" {
		query.Set("next", next)
	}
	return "http://" + host + ":" + Port() + authPath + "?" + query.Encode(), nil
}

// login exchanges a one-time code for the cookie and opens the page.
func (a *frontAuth) login(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		http.Error(w, "This sign-in link is used or expired. Run `libro url` for a new one.", http.StatusForbidden)
		return
	}
	code := req.URL.Query().Get("code")
	a.mu.Lock()
	expiry, ok := a.codes[code]
	delete(a.codes, code)
	a.mu.Unlock()
	if !ok || time.Now().After(expiry) {
		http.Error(w, "This sign-in link is used or expired. Run `libro url` for a new one.", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: authCookieName(), Value: a.secret, Path: "/",
		MaxAge: int((30 * 24 * time.Hour).Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, req, localNext(req.URL.Query().Get("next")), http.StatusSeeOther)
}

// localNext keeps a redirect on Libro's own pages.
func localNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	return next
}

// guard lets only signed-in requests reach next.
func (a *frontAuth) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == authPath {
			a.login(w, req)
			return
		}
		if !a.allowed(req) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Sign in first: open Libro from its window, or run `libro url` and open the link it prints.", http.StatusUnauthorized)
			return
		}
		req.Header.Del(authHeader)
		next.ServeHTTP(w, req)
	})
}

const urlHelp = `Print a one-time link that signs a browser or a phone in to the running Libro.
The link works once, within 10 minutes; the browser stays signed in until Libro restarts.
CLI: libro url.
`

// RunURLCLI prints a sign-in link from the running Libro.
func RunURLCLI(args []string, out io.Writer) error {
	if len(args) > 0 {
		_, err := io.WriteString(out, urlHelp)
		return err
	}
	raw, err := agentControlCommand(json.RawMessage(`{"action":"login-url"}`))
	if err != nil {
		return err
	}
	var reply struct {
		URL string `json:"url"`
	}
	if err = json.Unmarshal(raw, &reply); err != nil || reply.URL == "" {
		return errors.New("this Libro cannot sign in browsers; restart it (libro restart)")
	}
	_, err = fmt.Fprintln(out, reply.URL)
	return err
}

// holderHeader marks requests the holder passed on; the server's own port is
// as reachable as Libro's, so it answers only these.
const holderHeader = "X-Libro-Holder"

func fromHolder(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if subtle.ConstantTimeCompare([]byte(req.Header.Get(holderHeader)), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		req.Header.Del(holderHeader)
		next.ServeHTTP(w, req)
	})
}
