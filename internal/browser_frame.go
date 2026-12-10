package libro

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"

	r "github.com/michalCapo/g-sui/ui"
)

// Libro in a plain browser shows local applications in an iframe. Many of
// them forbid framing (X-Frame-Options, CSP frame-ancestors), which Electron
// ignores but browsers obey. A small proxy per local origin, on its own port
// so the application never shares Libro's origin, drops only those headers.
// It keeps the application's host name, so the browser sends the same cookies.
var browserFrames = struct {
	sync.Mutex
	ports map[string]string // target origin -> proxy port
}{ports: map[string]string{}}

// Each proxy keeps a port open until Libro's server ends.
const maxBrowserFrames = 32

func registerBrowserFrameRoutes(app *r.App) {
	app.GET("/browser/frame", func(w http.ResponseWriter, req *http.Request) {
		if !authorizeVoice(w, req) {
			return
		}
		frameURL, err := browserFrameURL(req.URL.Query().Get("url"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"url": frameURL})
	})
}

// browserFrameURL returns the address of raw through its framing proxy.
func browserFrameURL(raw string) (string, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "http" || !isLoopbackName(target.Hostname()) {
		return "", errors.New("only local http addresses can be framed")
	}
	port := target.Port()
	if port == "" {
		port = "80"
	}
	if port == Port() {
		return "", errors.New("the Libro workspace needs no proxy")
	}
	host := strings.ToLower(target.Hostname())
	origin := &url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
	// The proxy listens on 127.0.0.1; a browser reaches it by these names.
	frameHost := host
	if host == "0.0.0.0" || strings.Contains(host, ":") {
		frameHost = "localhost"
	}
	proxyPort, err := browserFramePort(origin, frameHost)
	if err != nil {
		return "", err
	}
	framed := *target
	framed.Host = net.JoinHostPort(frameHost, proxyPort)
	return framed.String(), nil
}

func isLoopbackName(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func browserFramePort(target *url.URL, frameHost string) (string, error) {
	browserFrames.Lock()
	defer browserFrames.Unlock()
	if port, ok := browserFrames.ports[target.String()]; ok {
		return port, nil
	}
	if len(browserFrames.ports) >= maxBrowserFrames {
		return "", errors.New("too many local applications are open")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	browserFrames.ports[target.String()] = port
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort(frameHost, port)}
	go func() { _ = http.Serve(listener, loopbackHostOnly(browserFrameProxy(target, proxy))) }()
	return port, nil
}

// browserFrameProxy passes requests on as if the browser had opened the
// application itself: its own Host, and its own origin in Origin and Referer.
// Redirects to the application come back through the proxy.
func browserFrameProxy(target, proxy *url.URL) http.Handler {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialLoopback
	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			for _, name := range []string{"Origin", "Referer"} {
				if value, ok := strings.CutPrefix(pr.In.Header.Get(name), proxy.String()); ok && (value == "" || value[0] == '/') {
					pr.Out.Header.Set(name, target.String()+value)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			allowFraming(resp.Header)
			if location, err := resp.Request.URL.Parse(resp.Header.Get("Location")); err == nil && resp.Header.Get("Location") != "" && sameOrigin(location, target) {
				location.Scheme, location.Host = proxy.Scheme, proxy.Host
				resp.Header.Set("Location", location.String())
			}
			return nil
		},
	}
}

func sameOrigin(u, origin *url.URL) bool {
	port := u.Port()
	if port == "" && u.Scheme == "http" {
		port = "80"
	}
	return u.Scheme == origin.Scheme && strings.EqualFold(net.JoinHostPort(u.Hostname(), port), origin.Host)
}

// dialLoopback connects only to this computer, whatever a resolver or an
// HTTP proxy setting says about the name.
func dialLoopback(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips := []string{host}
	if !isLoopbackName(host) {
		return nil, errors.New("not a local address")
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		ips = []string{"127.0.0.1", "::1"}
	}
	var dialer net.Dialer
	for _, ip := range ips {
		var conn net.Conn
		if conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip, port)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// allowFraming drops the headers that forbid showing a page in a frame.
func allowFraming(header http.Header) {
	header.Del("X-Frame-Options")
	for _, name := range []string{"Content-Security-Policy", "Content-Security-Policy-Report-Only"} {
		values := header.Values(name)
		header.Del(name)
		for _, value := range values {
			if value = withoutFrameAncestors(value); value != "" {
				header.Add(name, value)
			}
		}
	}
}

// withoutFrameAncestors removes the frame-ancestors directive from every
// policy of a CSP header and keeps all other directives.
func withoutFrameAncestors(header string) string {
	var policies []string
	for policy := range strings.SplitSeq(header, ",") {
		var kept []string
		for directive := range strings.SplitSeq(policy, ";") {
			if fields := strings.Fields(directive); len(fields) > 0 && !strings.EqualFold(fields[0], "frame-ancestors") {
				kept = append(kept, strings.TrimSpace(directive))
			}
		}
		if len(kept) > 0 {
			policies = append(policies, strings.Join(kept, "; "))
		}
	}
	return strings.Join(policies, ", ")
}
