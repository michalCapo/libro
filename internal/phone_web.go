package libro

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The phone page shows a Browser panel's page through Libro, because the phone
// reaches only Libro's own address. Each local address a Browser panel shows
// gets a host name of its own one label under the phone's address, such as
// w-1a2b3c4d5e6f.c-1234.localhost: the page keeps its own origin, so its
// cookies, absolute paths (/assets/...), WebSocket and client-side routes work,
// and its scripts cannot act as the signed-in Libro. A path under Libro's
// address would share Libro's origin and break pages that read their path.
// Libro passes such requests on only to the local address of an open Browser
// panel, and only from a phone that got a one-time ticket from the signed-in
// phone page.

const (
	phoneWebEnterPath = "/__libro_web_enter"
	phoneWebTicketTTL = 2 * time.Minute
	maxPhoneWebTicket = 64
)

var phoneWebLabelPattern = regexp.MustCompile(`^w-[0-9a-f]{12}$`)

var phoneWeb = struct {
	sync.Mutex
	tickets map[string]phoneWebTicket
}{tickets: map[string]phoneWebTicket{}}

type phoneWebTicket struct {
	label   string
	expires time.Time
}

type phoneWebInput struct {
	SID     string `json:"sid"`
	Panel   string `json:"panel"`
	Request string `json:"request"`
}

// phoneWebReply opens a panel's page on the phone: the host label and the
// one-time address that signs the phone in to it, or why it cannot open.
type phoneWebReply struct {
	Label string `json:"label,omitempty"`
	Enter string `json:"enter,omitempty"`
	Error string `json:"error,omitempty"`
}

// phoneWebTarget returns the origin of a local http address a Browser panel shows.
func phoneWebTarget(raw string) *url.URL {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "http" || target.User != nil || !isLoopbackName(target.Hostname()) {
		return nil
	}
	port := target.Port()
	if port == "" {
		port = "80"
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort(strings.ToLower(target.Hostname()), port)}
}

// phoneWebLabel names the host of a local origin on the phone.
func phoneWebLabel(origin *url.URL) string {
	sum := sha256.Sum256([]byte("libro-phone-web:" + origin.String()))
	return "w-" + hex.EncodeToString(sum[:6])
}

// phoneWebHostLabel returns the label of a panel page's host name: one w- label
// under localhost or a name under it.
func phoneWebHostLabel(host string) (string, bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	label, rest, _ := strings.Cut(strings.ToLower(strings.TrimSuffix(host, ".")), ".")
	if !phoneWebLabelPattern.MatchString(label) || rest != "localhost" && !strings.HasSuffix(rest, ".localhost") {
		return "", false
	}
	return label, true
}

// phoneWebHosts sends requests for panel pages to web and all others to next.
// The holder passes them to the server without Libro's sign-in, which a panel
// page cannot have; the server checks the phone's ticket cookie instead.
func phoneWebHosts(web, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, ok := phoneWebHostLabel(req.Host); ok {
			web.ServeHTTP(w, req)
			return
		}
		next.ServeHTTP(w, req)
	})
}

func isPhoneBrowser(app Application) bool {
	return app.Type == AppTypeURL && (app.PluginID == "browser" || app.PluginID == "")
}

// phoneWebOrigin returns the local origin with this label that an open Browser panel shows.
func phoneWebOrigin(label string) *url.URL {
	state := sm.Get(backendSessionID())
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	for _, workspace := range phoneOpenWorkspaces(state) {
		for _, app := range state.workspaceApps(workspace) {
			if target := phoneWebTarget(app.URL); target != nil && isPhoneBrowser(app) && phoneWebLabel(target) == label {
				return target
			}
		}
	}
	return nil
}

// phoneWebOpen gives the phone a ticket for an open Browser panel's local page.
func phoneWebOpen(panelID string) phoneWebReply {
	state := sm.Get(backendSessionID())
	address := ""
	sm.mu.RLock()
	for _, workspace := range phoneOpenWorkspaces(state) {
		for _, app := range state.workspaceApps(workspace) {
			if app.ID == panelID && isPhoneBrowser(app) {
				address = app.URL
			}
		}
	}
	sm.mu.RUnlock()
	target := phoneWebTarget(address)
	if target == nil {
		return phoneWebReply{Error: "This panel shows no local page."}
	}
	page, _ := url.Parse(address)
	next := page.EscapedPath()
	if next == "" {
		next = "/"
	}
	if page.RawQuery != "" {
		next += "?" + page.RawQuery
	}
	label := phoneWebLabel(target)
	ticket, err := randomHex(32)
	if err != nil {
		return phoneWebReply{Error: "Libro could not open this page."}
	}
	now := time.Now()
	phoneWeb.Lock()
	for key, old := range phoneWeb.tickets {
		if now.After(old.expires) {
			delete(phoneWeb.tickets, key)
		}
	}
	if len(phoneWeb.tickets) >= maxPhoneWebTicket {
		phoneWeb.tickets = map[string]phoneWebTicket{}
	}
	phoneWeb.tickets[ticket] = phoneWebTicket{label: label, expires: now.Add(phoneWebTicketTTL)}
	phoneWeb.Unlock()
	enter := phoneWebEnterPath + "?" + url.Values{"ticket": {ticket}, "to": {next}}.Encode()
	if page.Fragment != "" {
		enter += "#" + page.EscapedFragment()
	}
	return phoneWebReply{Label: label, Enter: enter}
}

// phoneWebUseTicket accepts a ticket once, for the host it was made for.
func phoneWebUseTicket(ticket, label string) bool {
	phoneWeb.Lock()
	defer phoneWeb.Unlock()
	found, ok := phoneWeb.tickets[ticket]
	if !ok {
		return false
	}
	delete(phoneWeb.tickets, ticket)
	return found.label == label && time.Now().Before(found.expires)
}

// phoneWebKey signs the phone's cookies for panel pages. It comes from the
// browser sign-in secret, so deleting that file signs phones out of panel pages too.
var phoneWebKey = sync.OnceValue(func() []byte {
	secret := ""
	dir, err := libroDataDir()
	if err == nil {
		secret, err = savedCookieSecret(filepath.Join(dir, cookieSecretFile))
	}
	if err != nil {
		log.Printf("libro: phone pages sign in until Libro restarts: %v", err)
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		return key
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("libro-phone-web"))
	return mac.Sum(nil)
})

func phoneWebCookieName() string {
	return "libro_web_" + Port()
}

func phoneWebCookieValue(label string) string {
	mac := hmac.New(sha256.New, phoneWebKey())
	mac.Write([]byte(label))
	return hex.EncodeToString(mac.Sum(nil))
}

func phoneWebAllowed(req *http.Request, label string) bool {
	cookie, err := req.Cookie(phoneWebCookieName())
	return err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(phoneWebCookieValue(label))) == 1
}

// servePhoneWeb answers a panel page's host: the ticket exchange, or the
// panel's page for a phone that holds its cookie.
func servePhoneWeb(w http.ResponseWriter, req *http.Request) {
	label, _ := phoneWebHostLabel(req.Host)
	if req.URL.Path == phoneWebEnterPath {
		if !phoneWebUseTicket(req.URL.Query().Get("ticket"), label) {
			phoneWebPage(w, http.StatusForbidden, "This link is used or expired. Open the panel again on Libro's phone page.", false)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: phoneWebCookieName(), Value: phoneWebCookieValue(label), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, req, localNext(req.URL.Query().Get("to")), http.StatusSeeOther)
		return
	}
	if !phoneWebAllowed(req, label) {
		phoneWebPage(w, http.StatusUnauthorized, "Open this page from Libro's phone page.", false)
		return
	}
	target := phoneWebOrigin(label)
	if target == nil {
		phoneWebPage(w, http.StatusNotFound, "This Browser panel is closed in Libro, or it shows another page now.", false)
		return
	}
	phoneWebProxy(target, req.Host).ServeHTTP(w, req)
}

var phoneWebTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialLoopback
	return transport
}()

// phoneWebProxy passes a request on as if the phone had opened the page on
// this computer: the page's own Host, Origin and Referer, without Libro's
// cookie. Redirects and cookies stay on the phone's host for the page.
func phoneWebProxy(target *url.URL, host string) *httputil.ReverseProxy {
	own := &url.URL{Scheme: "http", Host: host}
	return &httputil.ReverseProxy{
		Transport:     phoneWebTransport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			for _, name := range []string{"Origin", "Referer"} {
				if value, ok := strings.CutPrefix(pr.In.Header.Get(name), own.String()); ok && (value == "" || value[0] == '/') {
					pr.Out.Header.Set(name, target.String()+value)
				}
			}
			// The desktop opens the page in its own window, not in a frame:
			// some pages, such as Libro, refuse frames. Sec-Fetch-Site stays as
			// sent, for the page's own checks of other sites' requests.
			if pr.In.Header.Get("Sec-Fetch-Mode") == "navigate" {
				pr.Out.Header.Set("Sec-Fetch-Dest", "document")
			}
			pr.Out.Header.Del(authHeader)
			// The page's own cookies pass as sent; only Libro's ticket cookie stays here.
			pr.Out.Header.Del("Cookie")
			var kept []string
			for _, header := range pr.In.Header.Values("Cookie") {
				for cookie := range strings.SplitSeq(header, ";") {
					if name, _, _ := strings.Cut(cookie, "="); strings.TrimSpace(name) != phoneWebCookieName() && strings.TrimSpace(cookie) != "" {
						kept = append(kept, strings.TrimSpace(cookie))
					}
				}
			}
			if len(kept) > 0 {
				pr.Out.Header.Set("Cookie", strings.Join(kept, "; "))
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			allowFraming(resp.Header)
			if raw := resp.Header.Get("Location"); raw != "" {
				if location, err := resp.Request.URL.Parse(raw); err == nil && sameOrigin(location, target) {
					location.Scheme, location.Host = own.Scheme, own.Host
					resp.Header.Set("Location", location.String())
				}
			}
			// A cookie for a whole domain, such as localhost, would reach Libro and
			// other pages. A script can still set one, as on the desktop, where
			// pages on every localhost port share cookies; Libro signs its own.
			cookies := resp.Header.Values("Set-Cookie")
			resp.Header.Del("Set-Cookie")
			for _, cookie := range cookies {
				resp.Header.Add("Set-Cookie", withoutCookieDomain(cookie))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, _ error) {
			if req.Context().Err() != nil {
				return
			}
			if req.Method == http.MethodGet && strings.Contains(req.Header.Get("Accept"), "text/html") {
				phoneWebPage(w, http.StatusBadGateway, "The application at "+target.Host+" is not running. Start it in Libro; this page tries again every few seconds.", true)
				return
			}
			http.Error(w, "the application at "+target.Host+" is not running", http.StatusBadGateway)
		},
	}
}

// withoutCookieDomain makes a Set-Cookie value a cookie of the page's own host.
func withoutCookieDomain(cookie string) string {
	parts := strings.Split(cookie, ";")
	kept := parts[:1]
	for _, part := range parts[1:] {
		name, _, _ := strings.Cut(part, "=")
		if !strings.EqualFold(strings.TrimSpace(name), "domain") {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, ";")
}

// phoneWebPage tells the phone why a panel page does not show; with retry it
// loads the page again while the application starts.
func phoneWebPage(w http.ResponseWriter, status int, message string, retry bool) {
	refresh := ""
	if retry {
		refresh = `<meta http-equiv="refresh" content="3">`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">`+refresh+`
<title>Libro</title>
<style>
body{font:16px system-ui,sans-serif;margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:1.5rem;box-sizing:border-box;text-align:center;background:#fff;color:#676773}
@media (prefers-color-scheme:dark){body{background:#1b1b1f;color:#9a9aa6}}
p{max-width:22rem;line-height:1.45}
</style></head><body><p>`+html.EscapeString(message)+`</p></body></html>
`)
}
