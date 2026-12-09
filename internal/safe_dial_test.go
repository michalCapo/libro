package libro

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestPublicIP(t *testing.T) {
	for address, public := range map[string]bool{
		"8.8.8.8": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "::1": false, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false,
		"169.254.169.254": false, "fe80::1": false, "0.0.0.0": false, "0.1.2.3": false, "224.0.0.1": false,
		"100.100.100.100": false, "198.18.0.1": false, "64:ff9b::7f00:1": false, "::ffff:127.0.0.1": false,
		"::ffff:10.0.0.1": false, "fd00::1": false,
	} {
		if got := publicIP(net.ParseIP(address)); got != public {
			t.Errorf("publicIP(%s) = %v", address, got)
		}
	}
}

// A page may name local services; only the exact local host and port configured may be local.
func TestPublicTransportRefusesLocalAddresses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()
	serverURL, _ := url.Parse(server.URL)
	otherURL, _ := url.Parse(other.URL)
	localhostSamePort := &url.URL{Scheme: "http", Host: "localhost:" + serverURL.Port()}
	publicDomain := &url.URL{Scheme: "https", Host: "example.com"}

	cases := []struct {
		name      string
		trusted   *url.URL
		reachable bool
	}{
		{"none", nil, false},
		{"different host", localhostSamePort, false},
		{"different port on same local host", otherURL, false},
		{"public domain", publicDomain, false},
		{"exact local host and port", serverURL, true},
	}
	for _, tc := range cases {
		transport := publicTransport(tc.trusted)
		response, err := (&http.Client{Transport: transport}).Get(server.URL)
		if err == nil {
			_ = response.Body.Close()
		}
		transport.CloseIdleConnections()
		if (err == nil) != tc.reachable {
			t.Errorf("%s: err=%v, want reachable=%v", tc.name, err, tc.reachable)
		}
	}
	if explicitLocalHost("example.com") || explicitLocalHost("8.8.8.8") {
		t.Fatal("public host treated as explicit local host")
	}
	if !explicitLocalHost("localhost") || !explicitLocalHost("app.localhost") || !explicitLocalHost("127.0.0.1") || !explicitLocalHost("192.168.1.5") {
		t.Fatal("local host not recognized")
	}
}
