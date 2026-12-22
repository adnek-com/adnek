package collector

// Mobile and desktop apps (wire protocol v1, docs/tracking/mobile-apps.md): app:// screen URLs, client time of
// queued events, the app context, per-launch visitor ids and exceptions with a scrubbed stack trace.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

const (
	maxAppField  = 32
	maxAppDevice = 64
	maxStack     = 16 << 10
	maxClientAge = 24 * time.Hour // ts older than this is dropped (reason stale)
)

var (
	appPlatforms   = []string{"ios", "android", "web", "macos", "windows", "linux"}
	appDeviceTypes = []string{"mobile", "tablet", "desktop", "tv"}
	appNetworks    = []string{"wifi", "cellular", "ethernet", "other", "offline"}
)

// isAppURL reports whether s is a screen URL app://<app id>/<path> of at most maxURL characters.
func isAppURL(s string) bool {
	if len(s) > maxURL {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "app" && u.Host != ""
}

// validURL checks a page URL: absolute http(s), and on app sites also app://.
func validURL(site sites.Site, s string) error {
	if isHTTPURL(s) || site.Kind == sites.KindApp && isAppURL(s) {
		return nil
	}
	if site.Kind == sites.KindApp {
		return errors.New("url must be an app://<app id>/<screen> or absolute http(s) URL of at most 2048 characters")
	}
	return errors.New("url must be an absolute http(s) URL of at most 2048 characters")
}

// clockSkew is the smallest difference between the client's send time and the server clock that eventTime corrects;
// below it the difference is network latency.
const clockSkew = time.Minute

// eventTime is the time of an event sent with client time ts (Unix ms, 0 = none): now without one. With sent (the
// client clock when the request was sent, Unix ms; 0 or less = none), a device clock that is off by clockSkew or more
// is corrected first: ts + (now - sent), rounded to whole minutes. The corrected time must lie in [now - maxClientAge, now]; a future one is
// clamped to now (a device clock that runs ahead must not lose its events). ok is false for an older one (dropped as
// stale). A clock changed between the event and the upload cannot be detected.
func eventTime(ts, sent int64, now time.Time) (time.Time, bool) {
	if ts == 0 {
		return now, true
	}
	at := time.UnixMilli(ts).UTC()
	if sent > 0 {
		if drift := now.Sub(time.UnixMilli(sent)); drift >= clockSkew || drift <= -clockSkew {
			// Whole minutes: a retry measures a slightly different drift (latency), and ingest finds a resent event only
			// near its first ts (idempotency.go). A clock this far off loses at most 30 s of precision.
			at = at.Add(drift.Round(time.Minute))
		}
	}
	switch {
	case at.After(now):
		return now, true
	case at.Before(now.Add(-maxClientAge)):
		return time.Time{}, false
	}
	return at, true
}

// validateApp checks and cleans the app fields of an event: the app context (app sites only; other sites drop it),
// and the exception and app_update payloads. The app context and exception texts are stored, so they lose control,
// bidi and zero-width characters here; exception texts are scrubbed of personal data (scrub).
func validateApp(site sites.Site, p *payload) error {
	if site.Kind != sites.KindApp {
		p.App = nil
	}
	if a := p.App; a != nil {
		for _, f := range []struct {
			name string
			v    *string
			max  int
		}{{"version", &a.Version, maxAppField}, {"build", &a.Build, maxAppField}, {"os", &a.OS, maxAppField},
			{"os_version", &a.OSVersion, maxAppField}, {"device", &a.Device, maxAppDevice}} { // sdk: event.CleanSDK (collector.go)
			*f.v = strings.TrimSpace(stripInvisible(*f.v, false))
			if utf8.RuneCountInString(*f.v) > f.max {
				return fmt.Errorf("app.%s must be at most %d characters", f.name, f.max)
			}
		}
		if a.Platform != "" && !slices.Contains(appPlatforms, a.Platform) {
			return fmt.Errorf("app.platform must be one of %s", strings.Join(appPlatforms, ", "))
		}
		if a.DeviceType != "" && !slices.Contains(appDeviceTypes, a.DeviceType) {
			return fmt.Errorf("app.device_type must be one of %s", strings.Join(appDeviceTypes, ", "))
		}
		if a.NetworkType != "" && !slices.Contains(appNetworks, a.NetworkType) {
			return fmt.Errorf("app.network_type must be one of %s", strings.Join(appNetworks, ", "))
		}
	}
	if p.Type != event.TypeException {
		p.Stack, p.Release, p.Env, p.Route = "", "", "", "" // release, env and route are stored on exceptions only
		return nil
	}
	// Query strings and fragments of URLs in the texts and of the page URL are never stored (ingest.go).
	p.URL = cutQuery(p.URL)
	p.Name = scrub(stripURLQueries(stripInvisible(p.Name, false)))
	if strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > maxName {
		return fmt.Errorf("name is required for type exception: the exception type (max %d characters)", maxName)
	}
	props := make(map[string]string, len(p.Props)+4)
	for k, v := range p.Props {
		if k != event.PropFingerprint { // set by ingest
			props[k] = v
		}
	}
	if m, ok := props[event.PropMessage]; ok {
		props[event.PropMessage] = clip.Runes(scrub(stripURLQueries(stripInvisible(m, false))), maxPropValue)
	}
	props[event.PropFatal] = "0"
	if f := p.Props[event.PropFatal]; f == "1" || f == "true" {
		props[event.PropFatal] = "1"
	}
	exceptionFields(site, p, props) // source, release, env, route (ingest.go)
	p.Props = props
	// ponytail: a longer stack is cut, not rejected (deep recursion still yields a crash report); its top frames,
	// which the fingerprint reads, come first.
	p.Stack = cutBytes(scrub(stripURLQueries(stripInvisible(p.Stack, true))), maxStack)
	return nil
}

// appVisitorID is the cookieless visitor id of an app event without consent: HMAC-SHA256(salt, siteID || 2 || vid)
// of the SDK's per-launch random id, so the raw id is never stored and ids cannot be linked across days (the 2
// separator keeps the input apart from visitorID's and orgVisitorID's).
func appVisitorID(salt []byte, siteID uint32, vid string) uint64 {
	m := hmac.New(sha256.New, salt)
	m.Write(binary.BigEndian.AppendUint32(nil, siteID))
	m.Write([]byte{2})
	m.Write([]byte(vid))
	return binary.BigEndian.Uint64(m.Sum(nil))
}

// stripInvisible removes control, bidi-override and zero-width characters (invalid UTF-8 too); keepLines keeps
// newlines and tabs (stack traces).
func stripInvisible(s string, keepLines bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case keepLines && (r == '\n' || r == '\t'):
			return r
		case r == utf8.RuneError || unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) ||
			(r >= 0x200B && r <= 0x200F) || r == 0x2060 || r == 0xFEFF:
			return -1
		}
		return r
	}, s)
}

var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	ipv4Re  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	// ipv6Re finds candidates (hex groups with at least two colons); isIPv6 decides.
	ipv6Re = regexp.MustCompile(`[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7}`)
	// digitsRe finds runs of 8 or more digits as whole tokens. Its first alternatives match hex addresses (0x…, and
	// the abs/virt operands of Dart's non-symbolic frames and the values of its isolate_dso_base:, vm_dso_base:,
	// isolate_instructions: and vm_instructions: header lines, hex even when all digits) and the decimal image offsets of Apple frames
	// ("Shop + 12345678", the only symbolicatable part of a stripped release build), which scrub keeps: Go's regexp
	// has no lookbehind.
	digitsRe = regexp.MustCompile(`0[xX][0-9a-fA-F]+|\b(?:abs|virt|(?:isolate|vm)_(?:dso_base|instructions):) +[0-9a-fA-F]+|\+ \d+|\b\d{8,}\b`)
)

// scrub replaces personal data that error messages and stack traces tend to carry: e-mail addresses (<email>), IPv4
// and IPv6 addresses (<ip>) and runs of 8 or more digits such as phone, account or card numbers (<num>). Frame
// addresses and qualified names (std::vector<int>::at, Foo::bar) stay intact, so traces still group and symbolicate.
// ponytail: pattern-based; names or free text in messages pass, and so do digits inside identifiers (user12345678).
// Apps should not put user data into exceptions.
func scrub(s string) string {
	s = emailRe.ReplaceAllString(s, "<email>")
	s = ipv4Re.ReplaceAllString(s, "<ip>")
	var b strings.Builder
	last := 0
	for _, m := range ipv6Re.FindAllStringIndex(s, -1) {
		if isIPv6(s, m[0], m[1]) {
			b.WriteString(s[last:m[0]])
			b.WriteString("<ip>")
			last = m[1]
		}
	}
	b.WriteString(s[last:])
	return digitsRe.ReplaceAllStringFunc(b.String(), func(m string) string {
		if strings.Trim(m, "0123456789") == "" {
			return "<num>"
		}
		return m // a hex address
	})
}

// isIPv6 reports whether the candidate s[i:j] is an IPv6 address: not part of an identifier (the :: of Foo::bar), with
// at least two groups and a decimal digit (so ::1 and Bad::Face pass; loopback is not personal), and valid for netip.
func isIPv6(s string, i, j int) bool {
	ident := func(c byte) bool { return c == '_' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z' }
	if i > 0 && ident(s[i-1]) || j < len(s) && ident(s[j]) {
		return false
	}
	m := s[i:j]
	groups := 0
	for g := range strings.SplitSeq(m, ":") {
		if g != "" {
			groups++
		}
	}
	a, err := netip.ParseAddr(m)
	return err == nil && a.Is6() && groups >= 2 && strings.ContainsAny(m, "0123456789")
}

// cutBytes cuts s to at most n bytes without splitting a UTF-8 sequence.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
