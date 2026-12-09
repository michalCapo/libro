package libro

import (
	"net/http"
	"net/http/httptest"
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
	auth, err := newFrontAuth()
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
