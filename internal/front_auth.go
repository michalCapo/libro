package libro

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// frontAuth guards Libro's port. Every local process and every web page can
// reach 127.0.0.1, so pages, assets and terminal sockets need the secret of
// this Libro run. The desktop window gets it from its environment; a browser
// or a phone signs in once with a one-time link, or types its code where it
// cannot edit an address, and keeps a cookie. The cookie's secret is saved,
// so signed-in browsers stay signed in when Libro restarts.
type frontAuth struct {
	secret       string // per run, for the desktop window
	cookieSecret string // kept across restarts, for browsers and phones

	mu       sync.Mutex
	codes    map[string]time.Time // one-time sign-in codes -> expiry
	failures int                  // wrong codes since the last sign-in
}

const (
	authPath     = "/_libro/auth"
	loginCodeTTL = 10 * time.Minute
	// authEnv passes the secret to the window, or from a window that started Libro.
	authEnv = "LIBRO_AUTH"
	// cookieSecretFile in the data folder keeps browsers signed in across
	// restarts; deleting it signs every browser and phone out at the next start.
	cookieSecretFile = "browser-sign-in"
	// cookieMaxAge is the longest a browser keeps a cookie (400 days).
	cookieMaxAge = 400 * 24 * time.Hour
	// authHeader carries the secret from Electron, scoped strictly to Libro's own
	// host and port so no other localhost service receives it.
	authHeader = "X-Libro-Auth"
	// codeAlphabet leaves out letters and digits that read alike (0/o, 1/l/i).
	codeAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"
	codeLength   = 8
	// maxCodeFailures wrong codes cancel every open code, so codes cannot be guessed.
	maxCodeFailures = 10
)

var authSecretPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// newFrontAuth uses the secret of a window that started Libro, else a new one.
// Terminals must not inherit it. The cookie secret is read from dataDir, or
// made and saved there.
func newFrontAuth(dataDir string) (*frontAuth, error) {
	secret := os.Getenv(authEnv)
	_ = os.Unsetenv(authEnv)
	if !authSecretPattern.MatchString(secret) {
		var err error
		if secret, err = randomHex(32); err != nil {
			return nil, err
		}
	}
	cookieSecret, err := savedCookieSecret(filepath.Join(dataDir, cookieSecretFile))
	if err != nil {
		return nil, err
	}
	return &frontAuth{secret: secret, cookieSecret: cookieSecret, codes: map[string]time.Time{}}, nil
}

// savedCookieSecret reads the saved secret, or saves a new one. Two Libros
// starting at once agree on one: a new file is linked into place only where
// none exists, and the one that loses reads the winner's.
func savedCookieSecret(path string) (string, error) {
	read := func() string {
		data, err := os.ReadFile(path)
		if secret := strings.TrimSpace(string(data)); err == nil && authSecretPattern.MatchString(secret) {
			return secret
		}
		return ""
	}
	if secret := read(); secret != "" {
		return secret, nil
	}
	secret, err := randomHex(32)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.WriteString(secret + "\n")
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err = os.Link(temp.Name(), path); err == nil {
		return secret, nil
	}
	if saved := read(); saved != "" {
		return saved, nil
	}
	// A damaged file, or a file system without links: replace it.
	if err = os.Rename(temp.Name(), path); err != nil {
		return "", err
	}
	return secret, nil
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
	return err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(a.cookieSecret)) == 1
}

// newCode returns a short code a person can type on a phone.
func newCode() (string, error) {
	data := make([]byte, codeLength)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	for i, b := range data {
		// 256 is not a multiple of the alphabet size; the slight bias is harmless
		// because wrong codes are limited.
		data[i] = codeAlphabet[int(b)%len(codeAlphabet)]
	}
	return string(data), nil
}

// normalizeCode accepts a code as typed: any case, with spaces or a dash.
func normalizeCode(code string) string {
	return strings.NewReplacer("-", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(code)))
}

// displayCode splits a code in two halves for reading aloud or typing.
func displayCode(code string) string {
	if len(code) != codeLength {
		return code
	}
	return code[:codeLength/2] + "-" + code[codeLength/2:]
}

// loginURL returns a one-time link that signs a browser in and opens next.
func (a *frontAuth) loginURL(host, next string) (string, error) {
	code, err := newCode()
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

// useCode consumes a one-time code. Too many wrong codes cancel all of them.
func (a *frontAuth) useCode(code string) bool {
	code = normalizeCode(code)
	a.mu.Lock()
	defer a.mu.Unlock()
	expiry, ok := a.codes[code]
	delete(a.codes, code)
	if !ok || time.Now().After(expiry) {
		if a.failures++; a.failures >= maxCodeFailures {
			clear(a.codes)
			a.failures = 0
		}
		return false
	}
	a.failures = 0
	return true
}

// login exchanges a one-time code, from a link (GET) or the sign-in form
// (POST from Libro's own page), for the cookie and opens the page.
func (a *frontAuth) login(w http.ResponseWriter, req *http.Request) {
	// Another site's requests neither use nor cancel codes: a typed or pasted
	// link comes with "none", the sign-in form with "same-origin".
	if site := req.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
		http.Error(w, "Open the sign-in link directly, not from another page.", http.StatusForbidden)
		return
	}
	var code string
	switch req.Method {
	case http.MethodGet:
		code = req.URL.Query().Get("code")
	case http.MethodPost:
		if origin := req.Header.Get("Origin"); origin != "" {
			if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, req.Host) {
				http.Error(w, "Sign in from Libro's own page.", http.StatusForbidden)
				return
			}
		}
		req.Body = http.MaxBytesReader(w, req.Body, 1<<10)
		code = req.PostFormValue("code")
	}
	if code == "" || !a.useCode(code) {
		if req.Method == http.MethodPost {
			signInPage(w, http.StatusForbidden, "This code is wrong, used or expired. Run libro url on the computer for a new one.")
			return
		}
		http.Error(w, "This sign-in link is used or expired. Run `libro url` for a new one.", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: authCookieName(), Value: a.cookieSecret, Path: "/",
		MaxAge: int(cookieMaxAge.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode,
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
			if req.Method == http.MethodGet && strings.Contains(req.Header.Get("Accept"), "text/html") {
				signInPage(w, http.StatusUnauthorized, "")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Sign in first: open Libro from its window, or run `libro url` and open the link it prints.", http.StatusUnauthorized)
			return
		}
		req.Header.Del(authHeader)
		next.ServeHTTP(w, req)
	})
}

// signInPage asks for a code where the address cannot be changed, such as
// the Vemari phone app, and stays on the address the page was opened at.
func signInPage(w http.ResponseWriter, status int, problem string) {
	if problem != "" {
		problem = `<p class="problem">` + html.EscapeString(problem) + `</p>`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sign in to Libro</title>
<style>
body{font:16px system-ui,sans-serif;margin:0;padding:2rem 1.25rem;background:#111;color:#eee}
main{max-width:22rem;margin:auto}h1{font-size:1.4rem}p{color:#bbb;line-height:1.45}
input,button{box-sizing:border-box;width:100%;font:inherit;padding:.75rem;border-radius:.5rem;border:1px solid #444}
input{background:#1c1c1c;color:#eee;font-size:1.3rem;letter-spacing:.15em;text-align:center;margin:.5rem 0 1rem}
button{background:#eee;color:#111;border:0;font-weight:600}.problem{color:#f88}code{color:#eee}
</style></head><body><main>
<h1>Sign in to Libro</h1>
<p>Run <code>libro url</code> on the computer and enter the code it prints. The code works once, within 10 minutes.</p>
`+problem+`<form method="post" action="`+authPath+`">
<input name="code" autocomplete="one-time-code" autocapitalize="none" autocorrect="off" spellcheck="false" placeholder="abcd-efgh" required autofocus>
<button type="submit">Sign in</button>
</form></main></body></html>
`)
}

const urlHelp = `Print a one-time link and its code that sign a browser or a phone in to the running Libro.
Open the link, or enter the code on Libro's sign-in page where the address cannot be changed.
They work once, within 10 minutes; the browser stays signed in, also after Libro restarts.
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
	if link, err := url.Parse(reply.URL); err == nil && link.Query().Get("code") != "" {
		_, err = fmt.Fprintf(out, "%s\nCode: %s\n", reply.URL, displayCode(link.Query().Get("code")))
		return err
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
