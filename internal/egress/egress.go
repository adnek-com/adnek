// Package egress is the SSRF guard for outbound HTTP to user-entered URLs: OAuth client
// metadata documents, notification webhooks. Public unicast addresses only, checked on the address actually
// dialed (after DNS resolution, so DNS rebinding cannot slip a private address in), no proxy, no redirects,
// bounded time and header size. Callers bound the body size themselves (io.LimitReader).
package egress

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// blockedNets are non-public ranges that netip's predicates do not cover (CGNAT, "this network", IETF protocol
// assignments, benchmarking, NAT64 and 6to4, which can embed private IPv4 addresses).
var blockedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

// PublicIP reports whether ip may be connected to: global unicast, not private, loopback, link-local or one of
// blockedNets. IPv4-mapped IPv6 addresses are judged as IPv4.
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range blockedNets {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// NewClient returns a guarded client: every dialed address must pass allow (PublicIP in production; tests pass
// their own to reach httptest servers), no proxy, no redirects, timeout for the whole exchange. tlsCfg nil =
// system roots.
func NewClient(timeout time.Duration, allow func(netip.Addr) bool, tlsCfg *tls.Config) *http.Client {
	d := &net.Dialer{
		Timeout: timeout,
		ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !allow(ap.Addr()) {
				return fmt.Errorf("egress: address %s is not public", address)
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                  nil,
			DialContext:            d.DialContext,
			TLSClientConfig:        tlsCfg,
			TLSHandshakeTimeout:    timeout,
			ResponseHeaderTimeout:  timeout,
			MaxResponseHeaderBytes: 16 << 10,
			DisableKeepAlives:      true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
