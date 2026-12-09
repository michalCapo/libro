package libro

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Address ranges that are not the public internet, beyond those net.IP names:
// "this network", shared carrier NAT (also Tailscale), benchmark networks and
// the NAT64 prefix that maps to IPv4 addresses.
var nonPublicNetworks = func() []*net.IPNet {
	var networks []*net.IPNet
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "198.18.0.0/15", "64:ff9b::/96"} {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		networks = append(networks, network)
	}
	return networks
}()

func publicIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, network := range nonPublicNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

// explicitLocalHost reports whether host explicitly names a local or private
// endpoint (a non-public IP literal, localhost, *.localhost, *.local, or a
// single-label internal name). Public DNS names must never be exempted from
// publicIP checks, or DNS rebinding could pivot them to 127.0.0.1 / private IPs.
func explicitLocalHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !publicIP(ip)
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || !strings.Contains(host, ".")
}

func defaultURLPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// publicTransport connects only to public addresses, so a web page cannot make
// Libro call services on this computer or network. Every address a name
// resolves to is checked, on each request and redirect. When trusted explicitly
// names a local endpoint, only that exact host and port may reach non-public IPs.
func publicTransport(trusted *url.URL) *http.Transport {
	var trustedHost, trustedPort string
	if trusted != nil && explicitLocalHost(trusted.Hostname()) {
		trustedHost = strings.ToLower(trusted.Hostname())
		trustedPort = defaultURLPort(trusted)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Transport{
		Proxy:               nil,
		TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout:     30 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("cannot resolve %s", host)
			}
			allowLocal := trustedHost != "" && strings.EqualFold(trustedHost, host) && trustedPort == port
			if !allowLocal {
				for _, ip := range ips {
					if !publicIP(ip.IP) {
						return nil, fmt.Errorf("address %s is on a local network", host)
					}
				}
			}
			for _, ip := range ips {
				var conn net.Conn
				if conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port)); err == nil {
					return conn, nil
				}
			}
			return nil, err
		},
	}
}
