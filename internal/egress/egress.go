// Package egress is the SSRF guard for outbound HTTP to user-entered URLs: OAuth client
// metadata documents, notification webhooks. Public unicast addresses only, checked on the address actually
// dialed (after DNS resolution, so DNS rebinding cannot slip a private address in), no proxy, no redirects,
// bounded time, header size and body size (MaxBody: reading past it fails, so libraries that read whole bodies,
// like go-oidc, cannot be fed an endless answer).
package egress

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// blockedNets are non-public ranges that netip's predicates do not cover (CGNAT, "this network", IETF protocol
// assignments, benchmarking, reserved class E, and the IPv6 ranges that can embed or tunnel to private IPv4
// addresses or reach a site network: IPv4-compatible ::/96, NAT64, 6to4, Teredo and deprecated site-local fec0::/10).
var blockedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure's platform endpoint (wire server), a public address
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

// InternalIP is PublicIP plus private networks (RFC 1918, IPv6 ULA) for identity providers on the internal network
// (ADNEK_SSO_PRIVATE_ISSUERS). Loopback, link-local (cloud metadata at 169.254.169.254), CGNAT and the IPv6 metadata
// address stay blocked.
func InternalIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsPrivate() {
		return ip != awsMetadataV6
	}
	return PublicIP(ip)
}

var awsMetadataV6 = netip.MustParseAddr("fd00:ec2::254")

// MaxBody is the most a guarded client reads of a response body.
const MaxBody = 1 << 20

// ErrBodyTooLarge is returned by a guarded client's response body read past MaxBody.
var ErrBodyTooLarge = errors.New("egress: response body larger than 1 MiB")

// limitBodies caps every response body at MaxBody.
type limitBodies struct{ http.RoundTripper }

func (t limitBodies) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil {
		resp.Body = &limitedBody{ReadCloser: resp.Body, left: MaxBody}
	}
	return resp, err
}

type limitedBody struct {
	io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 { // one more byte means the body is too large
		var one [1]byte
		n, err := b.ReadCloser.Read(one[:])
		if n > 0 {
			return 0, ErrBodyTooLarge
		}
		return 0, err
	}
	p = p[:min(int64(len(p)), b.left)]
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, err
}

// NewClient returns a guarded client: every dialed address must pass allow (PublicIP in production; tests pass
// their own to reach httptest servers), no proxy, no redirects, timeout for the whole exchange, bodies capped at
// MaxBody. tlsCfg nil = system roots.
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
		Transport: limitBodies{&http.Transport{
			Proxy:                  nil,
			DialContext:            d.DialContext,
			TLSClientConfig:        tlsCfg,
			TLSHandshakeTimeout:    timeout,
			ResponseHeaderTimeout:  timeout,
			MaxResponseHeaderBytes: 16 << 10,
			DisableKeepAlives:      true,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
