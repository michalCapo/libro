package libro

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestServerAnswersOnlyTheHolder(t *testing.T) {
	handler := fromHolder("token", http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		if req.Header.Get(holderHeader) != "" {
			t.Error("the holder's token reached the application")
		}
	}))
	for header, want := range map[string]int{"": http.StatusUnauthorized, "wrong": http.StatusUnauthorized, "token": http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			req.Header.Set(holderHeader, header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("header %q: status %d, want %d", header, rec.Code, want)
		}
	}
}

func TestFrameGuard(t *testing.T) {
	handler := frameGuard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, test := range []struct {
		dest, site string
		blocked    bool
	}{
		{"iframe", "cross-site", true},
		{"frame", "cross-site", true},
		{"iframe", "same-site", true},
		{"iframe", "same-origin", false},
		{"document", "cross-site", false},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Sec-Fetch-Dest", test.dest)
		req.Header.Set("Sec-Fetch-Site", test.site)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if (rec.Code == http.StatusForbidden) != test.blocked {
			t.Errorf("%s from %s: status %d", test.dest, test.site, rec.Code)
		}
		if !test.blocked && rec.Header().Get("Content-Security-Policy") != "frame-ancestors 'self'" {
			t.Errorf("%s from %s: no frame-ancestors policy", test.dest, test.site)
		}
	}
}

func TestFrontAuthHeaderAndHeadDoesNotConsumeCode(t *testing.T) {
	auth, err := newFrontAuth(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler := auth.guard(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		if req.Header.Get(authHeader) != "" {
			t.Error("auth header was not stripped before reaching app")
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(authHeader, auth.secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("header auth status = %d, want 200", rec.Code)
	}

	link, err := auth.loginURL("127.0.0.1", "/m")
	if err != nil {
		t.Fatal(err)
	}
	headReq := httptest.NewRequest(http.MethodHead, link, nil)
	headRec := httptest.NewRecorder()
	handler.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusForbidden {
		t.Fatalf("HEAD login status = %d, want 403", headRec.Code)
	}
	getReq := httptest.NewRequest(http.MethodGet, link, nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusSeeOther {
		t.Fatalf("GET login after HEAD status = %d, want 303", getRec.Code)
	}
}

func TestSignInStaysOnLibro(t *testing.T) {
	for next, want := range map[string]string{"/m": "/m", "": "/", "//evil.example": "/", "https://evil.example": "/", "/\\evil.example": "/"} {
		if got := localNext(next); got != want {
			t.Errorf("localNext(%q) = %q, want %q", next, got, want)
		}
	}
}

func TestSignInWithTypedCode(t *testing.T) {
	auth, err := newFrontAuth(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler := auth.guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	post := func(code, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, authPath, strings.NewReader(url.Values{"code": {code}}.Encode()))
		req.Host = "c-1234.localhost:41000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	newLink := func() string {
		link, err := auth.loginURL("127.0.0.1", "/")
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(link)
		return u.Query().Get("code")
	}

	page := httptest.NewRequest(http.MethodGet, "/", nil)
	page.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, page)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "<form") {
		t.Fatalf("signed-out page: status %d, no sign-in form", rec.Code)
	}

	code := newLink()
	if rec := post(code, "http://evil.example"); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site code: status %d, want 403", rec.Code)
	}
	if rec := post(strings.ToUpper(displayCode(code)), "http://c-1234.localhost:41000"); rec.Code != http.StatusSeeOther || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("typed code: status %d, cookies %d", rec.Code, len(rec.Result().Cookies()))
	}
	if rec := post(code, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("used code: status %d, want 403", rec.Code)
	}

	code = newLink()
	for range maxCodeFailures {
		req := httptest.NewRequest(http.MethodGet, authPath+"?code=wrongcod", nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}
	if rec := post(code, "null"); rec.Code != http.StatusForbidden {
		t.Fatalf("code from an opaque origin: status %d, want 403", rec.Code)
	}
	if rec := post(code, ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("code after another site's guesses: status %d, want 303", rec.Code)
	}

	code = newLink()
	for range maxCodeFailures {
		post("wrongcod", "")
	}
	if rec := post(code, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("code after too many wrong ones: status %d, want 403", rec.Code)
	}
}

func TestSignInSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	first, err := newFrontAuth(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := newFrontAuth(dir)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: authCookieName(), Value: first.cookieSecret})
	if !second.allowed(req) {
		t.Fatal("a browser signed in before the restart is signed out")
	}
	if first.secret == first.cookieSecret {
		t.Fatal("the window's secret is saved to disk")
	}
	// Windows reports no Unix permissions.
	if info, err := os.Stat(filepath.Join(dir, cookieSecretFile)); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("saved secret: %v %v", info, err)
	}
}
