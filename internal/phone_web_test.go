package libro

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Only one w- label under localhost, or under a name below it, is a panel page.
func TestPhoneWebHostLabel(t *testing.T) {
	for host, want := range map[string]bool{
		"w-0123456789ab.c-1234.localhost:8100": true,
		"w-0123456789ab.localhost":             true,
		"W-0123456789AB.localhost.":            true,
		"c-1234.localhost:8100":                false,
		"w-0123456789ab.example.com":           false,
		"x.w-0123456789ab.localhost":           false,
		"w-0123.localhost":                     false,
		"localhost:8100":                       false,
	} {
		if _, got := phoneWebHostLabel(host); got != want {
			t.Errorf("%s: got %v, want %v", host, got, want)
		}
	}
}

// A phone opens an open Browser panel's local page with a one-time ticket and
// then sees the page as the desktop does: its own Host and Origin, its own
// cookies and redirects, never Libro's cookie or other addresses.
func TestPhoneWebPage(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var seen *http.Request
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seen = req
		http.SetCookie(w, &http.Cookie{Name: "app", Value: "1", Domain: "localhost", Path: "/"})
		w.Header().Set("X-Frame-Options", "DENY")
		http.Redirect(w, req, "http://"+req.Host+"/next", http.StatusFound)
	}))
	defer upstream.Close()
	address := upstream.URL + "/start?x=1"
	oldSM := sm
	t.Cleanup(func() { sm = oldSM })
	sm = NewStateManager()
	sm.backendSID = "phone"
	sm.states["phone"] = &AppState{Apps: []Application{
		{ID: "web", Type: AppTypeURL, PluginID: "browser", URL: address},
		{ID: "files", Type: AppTypeURL, PluginID: "files", URL: "http://localhost:1/files"},
	}}
	if reply := phoneWebOpen("files"); reply.Error == "" {
		t.Fatalf("a Files panel opened: %+v", reply)
	}
	reply := phoneWebOpen("web")
	if reply.Error != "" {
		t.Fatal(reply.Error)
	}
	host := reply.Label + ".c-1234.localhost:8100"
	get := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Accept", "text/html")
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		servePhoneWeb(rec, req)
		return rec
	}
	if rec := get("/start"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a ticket: %d", rec.Code)
	}
	// The ticket opens only its own host.
	other := httptest.NewRecorder()
	servePhoneWeb(other, httptest.NewRequest(http.MethodGet, "http://w-000000000000.localhost"+reply.Enter, nil))
	if other.Code != http.StatusForbidden {
		t.Fatalf("ticket on another host: %d", other.Code)
	}
	reply = phoneWebOpen("web")
	enter := get(reply.Enter)
	if enter.Code != http.StatusSeeOther || enter.Header().Get("Location") != "/start?x=1" {
		t.Fatalf("enter: %d %q", enter.Code, enter.Header().Get("Location"))
	}
	if again := get(reply.Enter); again.Code != http.StatusForbidden {
		t.Fatalf("a ticket works twice: %d", again.Code)
	}
	cookie := enter.Result().Cookies()[0]
	page := get("/start", cookie, &http.Cookie{Name: "app", Value: "1", Quoted: true})
	target, _ := url.Parse(upstream.URL)
	if seen == nil || seen.Host != target.Host || seen.Header.Get("Origin") != upstream.URL || seen.Header.Get("Cookie") != `app="1"` {
		t.Fatalf("upstream got %+v", seen)
	}
	if location := page.Header().Get("Location"); location != "http://"+host+"/next" {
		t.Errorf("redirect: %q", location)
	}
	if setCookie := page.Header().Get("Set-Cookie"); strings.Contains(strings.ToLower(setCookie), "domain") {
		t.Errorf("cookie keeps its domain: %q", setCookie)
	}
	if page.Header().Get("X-Frame-Options") != "" {
		t.Error("the page still refuses the phone's frame")
	}
	// A closed panel's page, and a stopped application, show why.
	upstream.Close()
	if rec := get("/start", cookie); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "is not running") {
		t.Fatalf("stopped application: %d %s", rec.Code, rec.Body.String())
	}
	sm.states["phone"].Apps = nil
	if rec := get("/start", cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("closed panel: %d", rec.Code)
	}
}
