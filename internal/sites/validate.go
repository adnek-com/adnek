package sites

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Errors of site writes: ErrInvalidSite wraps every Normalize error; ErrSiteExists means the org already
// has a site with the same domain (domains are unique per org, case-insensitively).
var (
	ErrInvalidSite = errors.New("invalid site")
	ErrSiteExists  = errors.New("a site with this domain already exists in the organization (or in its trash: restore it there)")
	// ErrTrackingHostTaken means a site of another org uses the tracking host (a host serves one org only).
	ErrTrackingHostTaken = errors.New("this tracking host is used by another organization")
)

// MaxSiteName is the longest site name in characters.
const MaxSiteName = 100

// appIDRe matches app ids (iOS bundle ids, Android package names) with an underscore, which IDNA rejects: dot-separated
// labels of letters, digits, "_" and "-". App sites use them as domain and hosts (docs/tracking/mobile-apps.md).
var appIDRe = regexp.MustCompile(`^[a-z0-9_-]{1,63}(\.[a-z0-9_-]{1,63})+$`)

// maxDomain is the DNS limit for a full host name (RFC 1035), checked after punycode conversion.
const maxDomain = 253

// Normalize validates s and puts its fields into canonical form: trimmed name, normalised domain
// (NormalizeDomain), timezone (IANA, empty = UTC) and currency (ISO 4217, upper case, empty = EUR).
func (s *Site) Normalize() error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || utf8.RuneCountInString(s.Name) > MaxSiteName {
		return fmt.Errorf("%w: name must be 1 to %d characters", ErrInvalidSite, MaxSiteName)
	}
	normalize := NormalizeDomain
	if s.Kind == KindApp {
		normalize = NormalizeAppID
	}
	d, err := normalize(s.Domain)
	if err != nil {
		return err
	}
	s.Domain = d
	if err := s.normalizeTrackingHost(); err != nil {
		return err
	}
	if s.Timezone = strings.TrimSpace(s.Timezone); s.Timezone == "" {
		s.Timezone = "UTC"
	}
	// time.LoadLocation also accepts "Local" and relative paths; only IANA names are valid.
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "Local" || strings.Contains(s.Timezone, "..") {
		return fmt.Errorf("%w: unknown time zone %q (IANA name, e.g. Europe/Berlin)", ErrInvalidSite, s.Timezone)
	}
	if s.Currency = strings.ToUpper(strings.TrimSpace(s.Currency)); s.Currency == "" {
		s.Currency = "EUR"
	}
	if !ValidCurrency(s.Currency) {
		return fmt.Errorf("%w: unknown currency %q (ISO 4217 code, e.g. EUR)", ErrInvalidSite, s.Currency)
	}
	if s.HeatmapSample == 0 {
		s.HeatmapSample = DefaultHeatmapSample
	}
	if s.HeatmapSample < 1 || s.HeatmapSample > 100 {
		return fmt.Errorf("%w: heatmap_sample must be 1 to 100 (percent of page loads)", ErrInvalidSite)
	}
	return s.normalizeFeatures()
}

// normalizeTrackingHost normalises TrackingHost like a domain and checks that it shares the site domain's
// registrable domain (public suffix + 1 label: analytics.example.com for www.example.com, adnek.shop.co.uk for
// shop.co.uk), so a site can only name a host its owner controls. Empty clears the host and strict mode.
func (s *Site) normalizeTrackingHost() error {
	if strings.TrimSpace(s.TrackingHost) == "" {
		s.TrackingHost, s.TrackingHostStrict = "", false
		return nil
	}
	h, err := NormalizeDomain(s.TrackingHost)
	if err != nil {
		return fmt.Errorf("%w: tracking_host %q is not a host name, e.g. adnek.example.com", ErrInvalidSite, s.TrackingHost)
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return fmt.Errorf("%w: tracking_host must be a host name, not an IP address", ErrInvalidSite)
	}
	reg := RegistrableDomain(s.Domain)
	if reg == "" {
		return fmt.Errorf("%w: a tracking host needs a site domain under a public suffix (e.g. example.com), not %q", ErrInvalidSite, s.Domain)
	}
	if RegistrableDomain(h) != reg {
		return fmt.Errorf("%w: tracking_host must be %s or a subdomain of it (the registrable domain of %s), e.g. adnek.%s", ErrInvalidSite, reg, s.Domain, reg)
	}
	s.TrackingHost = h
	return nil
}

// RegistrableDomain returns the registrable domain of a normalised host name ("example.com" for "www.example.com",
// per the Public Suffix List compiled into golang.org/x/net), or "" for IP addresses, single labels such as
// localhost and public suffixes themselves.
func RegistrableDomain(host string) string {
	if _, err := netip.ParseAddr(host); err == nil || !strings.Contains(host, ".") {
		return ""
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return d
}

// NormalizeDomain turns user input such as "https://Shop.Example.com:8443/path" into the host name
// "shop.example.com": no scheme, port, path, query or trailing dot, lower case, internationalised names in
// punycode ("bücher.de" → "xn--bcher-kva.de"), at most 253 characters.
func NormalizeDomain(in string) (string, error) {
	s := strings.TrimSpace(in)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("%w: %q is not a domain, e.g. example.com", ErrInvalidSite, in)
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if ip, err := netip.ParseAddr(host); err == nil { // sites served by address, e.g. 192.0.2.10
		return ip.Unmap().String(), nil
	}
	// Lookup profile: maps case and width (UTS 46), validates labels and hyphens, converts to ASCII.
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil || ascii == "" || len(ascii) > maxDomain {
		return "", fmt.Errorf("%w: %q is not a valid domain", ErrInvalidSite, in)
	}
	return ascii, nil
}

// NormalizeAppID is NormalizeDomain that also accepts app ids with an underscore (an Android package name such as
// com.example.my_app), which are no DNS names. App sites use it for their domain; allowed hosts use it for every
// site, as a second app id of an app is an allowed host (a "_" host never matches a web page's host).
func NormalizeAppID(in string) (string, error) {
	if lower := strings.ToLower(strings.TrimSpace(in)); len(lower) <= maxDomain && appIDRe.MatchString(lower) && strings.Contains(lower, "_") {
		return lower, nil
	}
	return NormalizeDomain(in)
}
