package libro

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestBrowserFrameProxyAllowsFraming(t *testing.T) {
	var base, gotHost, gotOrigin string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		gotHost, gotOrigin = req.Host, req.Header.Get("Origin")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", "default-src 'self';frame-ancestors\t'self';img-src data:, frame-ancestors 'none', script-src 'none'")
		w.Header().Set("Location", "//"+strings.TrimPrefix(base, "http://")+"/next")
		w.WriteHeader(http.StatusFound)
	}))
	defer upstream.Close()
	base = upstream.URL
	frameURL, err := browserFrameURL(upstream.URL + "/link/?a=1")
	if err != nil {
		t.Fatal(err)
	}
	framed, _ := url.Parse(frameURL)
	if framed.Hostname() != "127.0.0.1" || framed.Host == upstream.Listener.Addr().String() || framed.RequestURI() != "/link/?a=1" {
		t.Fatalf("frame URL %q", frameURL)
	}
	req, _ := http.NewRequest(http.MethodGet, frameURL, nil)
	req.Header.Set("Origin", "http://"+framed.Host)
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if gotHost != upstream.Listener.Addr().String() || gotOrigin != base {
		t.Fatalf("upstream saw Host %q Origin %q", gotHost, gotOrigin)
	}
	if resp.Header.Get("X-Frame-Options") != "" {
		t.Fatal("X-Frame-Options kept")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "default-src 'self'; img-src data:, script-src 'none'" {
		t.Fatalf("CSP %q", csp)
	}
	if location := resp.Header.Get("Location"); location != "http://"+framed.Host+"/next" {
		t.Fatalf("Location %q", location)
	}
	for _, remote := range []string{"http://example.com/", "https://localhost:3000/"} {
		if _, err := browserFrameURL(remote); err == nil {
			t.Fatalf("framed %s", remote)
		}
	}
}
