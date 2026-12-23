package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/sites"
)

// Tracking hosts (docs/tracking/multi-domain.md): a site's own subdomain, e.g. analytics.example.com for www.example.com, pointed at
// this instance by DNS, that serves adnek.js and receives the site's events. The setup endpoint tells the UI what
// to configure; the check resolves the host and fetches https://<host>/healthz, which echoes the instance id.

// TrackingSetup is what a site owner needs to set up the tracking host.
type TrackingSetup struct {
	TrackingHost         string   `json:"tracking_host" doc:"The site's tracking host; empty if none."`
	TrackingHostStrict   bool     `json:"tracking_host_strict"`
	TrackingHostVerified bool     `json:"tracking_host_verified" doc:"The organization proved control of the host (verifyTrackingHost). Pending: not served, the snippet uses the adnek host."`
	RecordName           string   `json:"record_name" doc:"DNS TXT record that proves control of the tracking host; empty without one."`
	RecordValue          string   `json:"record_value" doc:"Value of the TXT record (adnek-verification=<token>)."`
	AdminHost            string   `json:"admin_host" doc:"Host of this instance's UI and API (ADNEK_BASE_URL)."`
	PublicIPs            []string `json:"public_ips" nullable:"false" doc:"Addresses the tracking host's A/AAAA records must point at (ADNEK_PUBLIC_IPS); empty if not configured."`
	Snippet              string   `json:"snippet" doc:"Setup code (snippet_kind): the adnek.js tag, loaded from the tracking host once verified; for app sites the Flutter package setup."`
	SnippetKind          string   `json:"snippet_kind" enum:"html,flutter" doc:"html (script tag) or flutter (pubspec.yaml dependency and main.dart lines)."`
	CSP                  string   `json:"csp" doc:"Content-Security-Policy sources the site needs for the tracker."`
}

// TrackingSetupOutput is the response of getTrackingSetup.
type TrackingSetupOutput struct {
	Body TrackingSetup
}

// CheckStep is one step of the tracking host check.
type CheckStep struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// TrackingHostCheck is the result of checkTrackingHost.
type TrackingHostCheck struct {
	Host      string    `json:"host"`
	Addresses []string  `json:"addresses" nullable:"false" doc:"A/AAAA addresses the host resolves to."`
	CNAME     string    `json:"cname" doc:"Canonical name if the host is a CNAME alias; empty otherwise."`
	DNS       CheckStep `json:"dns" doc:"The host resolves, to ADNEK_PUBLIC_IPS when configured, and is not an alias of a third-party domain."`
	TLS       CheckStep `json:"tls" doc:"HTTPS works with a valid certificate for the host."`
	Instance  CheckStep `json:"instance" doc:"https://<host>/healthz is answered by this adnek instance (adnek-Instance header)."`
	OK        bool      `json:"ok" doc:"All steps passed."`
}

// TrackingHostCheckOutput is the response of checkTrackingHost.
type TrackingHostCheckOutput struct {
	Body TrackingHostCheck
}

// HostProbe configures checkTrackingHost. The zero value is production: port 443, the system resolver and roots,
// public addresses only. Tests point it at a local TLS server.
type HostProbe struct {
	Port         string                                                       // "" = 443
	LookupTXT    sites.LookupTXT                                              // nil: net.DefaultResolver (verifyTrackingHost)
	LookupIP     func(ctx context.Context, host string) ([]netip.Addr, error) // nil: net.DefaultResolver
	LookupCNAME  func(ctx context.Context, host string) (string, error)       // nil: net.DefaultResolver
	AllowPrivate bool                                                         // allow loopback/private targets
	RootCAs      *x509.CertPool                                               // nil: system roots
}

// Limits of the check: DNS, then one HTTPS request, without redirects.
const (
	checkDNSTimeout  = 3 * time.Second
	checkHTTPTimeout = 5 * time.Second
	verifyPerMinute  = 10 // TXT lookups of verifyTrackingHost per org and minute (the background job has its own budget)
)

func registerTrackingHost(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getTrackingSetup", Method: http.MethodGet, Path: "/api/v1/sites/{id}/tracking-host",
		Summary: "Tracking host setup of a site", Tags: []string{"sites"},
		Description: "The tracking host and whether it is verified, the DNS TXT record that verifies it, the DNS target " +
			"(ADNEK_PUBLIC_IPS), the snippet and the CSP sources for the site. Set the host with updateSite (tracking_host).",
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*TrackingSetupOutput, error) {
		_, s, err := h.site(ctx, authz.SitesRead, in.ID)
		if err != nil {
			return nil, err
		}
		return h.trackingSetup(ctx, s)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "verifyTrackingHost", Method: http.MethodPost, Path: "/api/v1/sites/{id}/tracking-host/verify",
		Summary: "Verify a site's tracking host by its DNS TXT record", Tags: []string{"sites"},
		Description: "Looks up the TXT record record_name of getTrackingSetup (DNS only, 5 s) and, when it has the value " +
			"record_value, verifies the host for the organization: from then on it serves adnek.js and receives events, " +
			"and the snippet uses it. Pending hosts are also re-checked in the background for 7 days. 422 while the " +
			"record is not found or without a tracking host, 409 when another organization verified the host first, " +
			"429 after " + fmt.Sprint(verifyPerMinute) + " lookups per organization and minute (see Retry-After). " +
			"Returns the tracking host setup.",
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SiteInput) (*TrackingSetupOutput, error) {
		_, s, err := h.site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		if s.TrackingHost == "" {
			return nil, huma.Error422UnprocessableEntity("the site has no tracking host")
		}
		if h.o.HostProofs == nil {
			return nil, huma.Error503ServiceUnavailable("tracking host verification is not available")
		}
		if s.TrackingHostVerified {
			return h.trackingSetup(ctx, s)
		}
		tctx := authz.WithTenant(ctx, s.OrgID)
		c, err := h.o.HostProofs.TrackingHostClaim(tctx, s.OrgID, s.TrackingHost)
		switch {
		case errors.Is(err, sites.ErrNoHostClaim):
			return nil, huma.Error422UnprocessableEntity("the tracking host has no verification record; save the tracking host again")
		case err != nil:
			slog.ErrorContext(ctx, "tracking host claim", "err", err)
			return nil, huma.Error500InternalServerError("could not load the tracking host claim")
		}
		// A verified claim with a site still pending (saved while the claim was verified) is flagged without a lookup.
		ok := c.Verified
		if !ok {
			if retry, allowed := h.hostProofs.Take(fmt.Sprint(s.OrgID), verifyPerMinute, time.Now()); !allowed {
				return nil, rateLimited(retry)
			}
			var lookup sites.LookupTXT
			if h.o.HostProbe != nil {
				lookup = h.o.HostProbe.LookupTXT
			}
			ok, _ = sites.ProveHost(ctx, lookup, c) // a failed lookup reads as not found yet
		}
		err = h.o.HostProofs.RecordHostProof(tctx, s.OrgID, s.TrackingHost, ok)
		ev := audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "site.tracking_host_verified", TargetType: "site",
			TargetID: fmt.Sprint(s.ID), Details: map[string]any{"tracking_host": s.TrackingHost}}
		switch {
		case errors.Is(err, sites.ErrTrackingHostTaken):
			ev.Outcome = audit.Failure
			h.audit(ctx, ev)
			return nil, huma.Error409Conflict(sites.ErrTrackingHostTaken.Error())
		case err != nil:
			slog.ErrorContext(ctx, "record tracking host proof", "err", err)
			return nil, huma.Error500InternalServerError("could not store the verification")
		case !ok:
			name, want := sites.ChallengeRecord(c)
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("no TXT record %s with the value %s found yet; DNS changes can take a few minutes", name, want))
		}
		h.audit(ctx, ev)
		if h.o.SitesChanged != nil {
			h.o.SitesChanged() // the collector serves the host now, not after the next refresh
		}
		s.TrackingHostVerified = true
		return h.trackingSetup(ctx, s)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "checkTrackingHost", Method: http.MethodPost, Path: "/api/v1/sites/{id}/tracking-host/check",
		Summary: "Check a site's tracking host", Tags: []string{"sites"},
		Description: "Resolves the site's saved tracking host and requests https://<host>/healthz (5 s, no redirects, " +
			"public addresses only): DNS, TLS certificate and whether this instance answers. Only the saved host is " +
			"ever contacted. 422 without a tracking host.",
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SiteInput) (*TrackingHostCheckOutput, error) {
		_, s, err := h.site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		if s.TrackingHost == "" {
			return nil, huma.Error422UnprocessableEntity("the site has no tracking host")
		}
		probe := HostProbe{}
		if h.o.HostProbe != nil {
			probe = *h.o.HostProbe
		}
		return &TrackingHostCheckOutput{Body: probe.check(ctx, s, h.o.AdminHosts, h.o.PublicIPs, h.o.InstanceID, h.o.InstanceProbeKey)}, nil
	})
}

// check runs the steps; a failed step skips the ones that need it.
func (p HostProbe) check(ctx context.Context, s sites.Site, admin []string, publicIPs []netip.Addr, instanceID string, probeKey []byte) TrackingHostCheck {
	host := s.TrackingHost
	res := TrackingHostCheck{Host: host, Addresses: []string{}}
	skipped := CheckStep{Message: "Not checked: the DNS step failed."}
	res.TLS, res.Instance = skipped, skipped

	dctx, cancel := context.WithTimeout(ctx, checkDNSTimeout)
	defer cancel()
	lookupIP, lookupCNAME := p.LookupIP, p.LookupCNAME
	if lookupIP == nil {
		lookupIP = func(ctx context.Context, h string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
		}
	}
	if lookupCNAME == nil {
		lookupCNAME = net.DefaultResolver.LookupCNAME
	}
	addrs, err := lookupIP(dctx, host)
	if err != nil || len(addrs) == 0 {
		res.DNS.Message = host + " has no A or AAAA record yet. Create it, then check again (DNS changes can take a while)."
		return res
	}
	for i, a := range addrs {
		addrs[i] = a.Unmap()
		res.Addresses = append(res.Addresses, addrs[i].String())
	}
	res.DNS = CheckStep{OK: true, Message: host + " resolves to " + strings.Join(res.Addresses, ", ") + "."}
	if cname, err := lookupCNAME(dctx, host); err == nil {
		if cname = strings.ToLower(strings.TrimSuffix(cname, ".")); cname != "" && cname != host {
			res.CNAME = cname
			switch {
			case slices.Contains(admin, cname):
				res.DNS.Message += " It is a CNAME to " + cname + " (this instance): this works, but A/AAAA records keep the DNS entry on your own domain."
			case sites.RegistrableDomain(cname) != sites.RegistrableDomain(s.Domain):
				res.DNS = CheckStep{Message: host + " is a CNAME to " + cname + ", a third-party domain. Point A/AAAA records at this instance instead, so visitor data stays within your own domain."}
			}
		}
	}
	if len(publicIPs) > 0 {
		for _, a := range addrs {
			if !slices.Contains(publicIPs, a) {
				res.DNS = CheckStep{Message: host + " resolves to " + a.String() + ", but this instance is at " + joinAddrs(publicIPs) + ". Fix the A/AAAA records."}
				break
			}
		}
	}
	// SSRF guard: only the saved host, only public addresses, and the connection goes to the address checked here
	// (no second lookup that DNS rebinding could answer differently).
	target := addrs[0]
	if !p.AllowPrivate {
		for _, a := range addrs {
			if !publicAddr(a) {
				msg := "Not checked: " + host + " resolves to the non-public address " + a.String() + "."
				res.TLS, res.Instance = CheckStep{Message: msg}, CheckStep{Message: msg}
				return res
			}
		}
	}
	res.TLS, res.Instance = p.fetch(ctx, host, target, instanceID, probeKey)
	res.OK = res.DNS.OK && res.TLS.OK && res.Instance.OK
	return res
}

// fetch requests https://host/healthz from addr and reports the TLS and instance steps.
func (p HostProbe) fetch(ctx context.Context, host string, addr netip.Addr, instanceID string, probeKey []byte) (tlsStep, inst CheckStep) {
	port := p.Port
	if port == "" {
		port = "443"
	}
	dialer := &net.Dialer{Timeout: checkHTTPTimeout}
	client := &http.Client{
		Timeout: checkHTTPTimeout,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
			},
			TLSClientConfig:     &tls.Config{ServerName: host, RootCAs: p.RootCAs, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: checkHTTPTimeout,
			DisableKeepAlives:   true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/healthz", nil)
	if err != nil {
		return CheckStep{Message: err.Error()}, CheckStep{Message: "Not checked."}
	}
	req.Header.Set("User-Agent", "adnek tracking host check")
	if probeKey != nil {
		req.Header.Set(auth.ProbeHeader, auth.InstanceProbe(probeKey, time.Now()))
	}
	res, err := client.Do(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		var hostErr x509.HostnameError
		var unknown x509.UnknownAuthorityError
		var invalid x509.CertificateInvalidError
		notChecked := CheckStep{Message: "Not checked: HTTPS failed."}
		if errors.As(err, &cert) || errors.As(err, &hostErr) || errors.As(err, &unknown) || errors.As(err, &invalid) {
			return CheckStep{Message: "The certificate of " + host + " is not valid for it (" + cause(err) + "). With automatic TLS it is issued on the first request; check again in a minute."}, notChecked
		}
		return CheckStep{Message: "No HTTPS connection to " + host + ":" + port + " (" + cause(err) + "). Is port 443 open and the proxy configured for this host?"}, notChecked
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1024))
	tlsStep = CheckStep{OK: true, Message: "HTTPS works with a valid certificate."}
	switch got := res.Header.Get("adnek-Instance"); {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return tlsStep, CheckStep{Message: fmt.Sprintf("https://%s/healthz redirects (%d) instead of reaching adnek: the host is served by another server.", host, res.StatusCode)}
	case got == "" || res.StatusCode != http.StatusOK:
		return tlsStep, CheckStep{Message: fmt.Sprintf("https://%s/healthz answered %d without the adnek-Instance header: the host is not routed to adnek.", host, res.StatusCode)}
	case got != instanceID:
		return tlsStep, CheckStep{Message: "The host reaches a different adnek instance (instance " + got + ", this is " + instanceID + ")."}
	}
	return tlsStep, CheckStep{OK: true, Message: "This adnek instance answers on " + host + "."}
}

// publicAddr reports whether a is a globally routable unicast address: the egress guard's rule (SEC-10), which also
// blocks 0.0.0.0/8, 192.0.0.0/24, 198.18.0.0/15, NAT64 and 6to4 that map to internal IPv4 addresses.
func publicAddr(a netip.Addr) bool { return egress.PublicIP(a) }

func joinAddrs(as []netip.Addr) string {
	s := make([]string, len(as))
	for i, a := range as {
		s[i] = a.String()
	}
	return strings.Join(s, ", ")
}

// cause is the innermost error message (without the URL that net/http prefixes).
func cause(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err.Error()
		}
		err = u
	}
}

// HostProofStore keeps the orgs' claims on tracking hosts (sites.HostClaim, migration 00137).
type HostProofStore interface {
	TrackingHostClaim(ctx context.Context, orgID uint32, host string) (sites.HostClaim, error)
	RecordHostProof(ctx context.Context, orgID uint32, host string, proven bool) error
}

// trackingSetup is the tracking host setup of s, with the TXT record of its claim when it has a host.
func (h *handlers) trackingSetup(ctx context.Context, s sites.Site) (*TrackingSetupOutput, error) {
	origin := TrackingOrigin(h.o.BaseURL, s)
	ips := make([]string, len(h.o.PublicIPs))
	for i, a := range h.o.PublicIPs {
		ips[i] = a.String()
	}
	admin := ""
	if len(h.o.AdminHosts) > 0 {
		admin = h.o.AdminHosts[0]
	}
	out := TrackingSetup{TrackingHost: s.TrackingHost, TrackingHostStrict: s.TrackingHostStrict,
		TrackingHostVerified: s.TrackingHostVerified, AdminHost: admin, PublicIPs: ips, Snippet: h.snippet(ctx, s),
		SnippetKind: sites.SnippetKind(s), CSP: "script-src " + origin + "; connect-src " + origin}
	if s.TrackingHost != "" && h.o.HostProofs != nil {
		c, err := h.o.HostProofs.TrackingHostClaim(authz.WithTenant(ctx, s.OrgID), s.OrgID, s.TrackingHost)
		switch {
		case errors.Is(err, sites.ErrNoHostClaim): // freed by an operator: pending, without a record until it is saved again
			out.TrackingHostVerified = false
		case err != nil:
			slog.ErrorContext(ctx, "tracking host claim", "err", err)
			return nil, huma.Error500InternalServerError("could not load the tracking host claim")
		default:
			out.RecordName, out.RecordValue = sites.ChallengeRecord(c)
		}
	}
	return &TrackingSetupOutput{Body: out}, nil
}
