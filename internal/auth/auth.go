// Package auth authenticates HTTP requests: a bearer token, dispatched by prefix (adkp_ and
// adks_ API tokens, legacy adk_, adko_ OAuth access tokens), or the browser session cookie, resolved to an authz.Principal by iam.
// Authorization decisions are authz's; this package only establishes who is calling.
package auth

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// CookieName is the session cookie (§5.5): __Host- prefix, so Secure, Path=/ and no Domain are enforced by browsers.
const CookieName = "__Host-adnek_session"

// Sunset is announced to legacy adk_ tokens (removed in v1.0, §12.2 M6).
// ponytail: fixed date; move it when the v1.0 release date is set.
const Sunset = "Thu, 01 Jul 2027 00:00:00 GMT"

// ErrNoCredential means the request carries neither an Authorization header nor (where accepted) a session cookie.
var ErrNoCredential = errors.New("auth: no credential")

// Verifier resolves credentials; *iam.Service implements it. Unknown, expired and revoked credentials are
// iam.ErrUnauthenticated; other errors mean the lookup failed (500, never 401).
type Verifier interface {
	VerifyToken(ctx context.Context, plaintext string) (authz.Principal, error)
	AuthenticateSession(ctx context.Context, cookie string) (authz.Principal, iam.Session, error)
}

// OAuthVerifier resolves OAuth access tokens (adko_) for a canonical resource; *oauth.Server implements it.
type OAuthVerifier interface {
	VerifyToken(ctx context.Context, plaintext, resource string) (authz.Principal, error)
	MCPResource() string
	APIResource() string
}

// Authenticator authenticates requests.
type Authenticator struct {
	Verifier       Verifier
	OAuth          OAuthVerifier // nil: OAuth is off and adko_ tokens are rejected
	TrustedProxies []netip.Prefix
	badTokens      *iam.Limiter
}

// New returns an Authenticator. trusted are the proxies whose X-Forwarded-For is believed (ADNEK_TRUSTED_PROXIES).
func New(v Verifier, trusted []netip.Prefix) *Authenticator {
	return &Authenticator{Verifier: v, TrustedProxies: trusted, badTokens: iam.NewLimiter("bad_tokens", 100, 5*time.Minute)}
}

// Authenticate resolves r's credential. An Authorization header always wins and the cookie is then ignored (§5.5);
// the cookie is considered only if cookies is true (it is never accepted on /mcp). The returned session is set for
// cookie authentication. Errors: ErrNoCredential, iam.ErrUnauthenticated (401), iam.ErrAgentUnsupervised and
// iam.ErrNetworkNotAllowed (403, both wrap the former), *iam.RateLimitError (too many invalid bearer tokens from this address, 429), others (500).
func (a *Authenticator) Authenticate(r *http.Request, cookies bool) (authz.Principal, *iam.Session, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		addr := a.ClientIP(r)
		ip := iam.IPKey(addr)
		now := time.Now()
		if ra, blocked := a.badTokens.Blocked(ip, now); blocked {
			return authz.Principal{}, nil, &iam.RateLimitError{RetryAfter: ra}
		}
		tok, ok := BearerToken(r)
		if !ok {
			a.badTokens.Add(ip, now)
			return authz.Principal{}, nil, iam.ErrUnauthenticated
		}
		var p authz.Principal
		var err error
		switch {
		case !strings.HasPrefix(tok, iam.PrefixOAuthAccess):
			p, err = a.Verifier.VerifyToken(iam.WithClientIP(r.Context(), addr), tok) // agents' allowed networks
		case a.OAuth == nil:
			err = iam.ErrUnauthenticated
		default: // audience binding (RFC 8707): an /mcp token is rejected at /api/v1 and vice versa
			p, err = a.OAuth.VerifyToken(iam.WithClientIP(r.Context(), addr), tok, a.Resource(r)) // agents' networks
		}
		// A valid token that is suspended or used from outside its networks is no guess.
		if errors.Is(err, iam.ErrUnauthenticated) && !errors.Is(err, iam.ErrAgentUnsupervised) && !errors.Is(err, iam.ErrNetworkNotAllowed) {
			a.badTokens.Add(ip, now)
		}
		return p, nil, err
	}
	if !cookies {
		return authz.Principal{}, nil, ErrNoCredential
	}
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return authz.Principal{}, nil, ErrNoCredential
	}
	p, sess, err := a.Verifier.AuthenticateSession(r.Context(), c.Value)
	if err != nil {
		return authz.Principal{}, nil, err
	}
	return p, &sess, nil
}

// Resource returns the canonical OAuth resource of r's endpoint: /mcp or else /api/v1. Empty without OAuth.
func (a *Authenticator) Resource(r *http.Request) string {
	switch {
	case a.OAuth == nil:
		return ""
	case r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/"):
		return a.OAuth.MCPResource()
	}
	return a.OAuth.APIResource()
}

// BearerToken extracts the token from an "Authorization: Bearer <token>" header.
func BearerToken(r *http.Request) (string, bool) {
	scheme, tok, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok = strings.TrimSpace(tok)
	return tok, tok != ""
}

// Deprecate marks a response to a legacy adk_ token (§12.2 M3).
func Deprecate(h http.Header) {
	h.Set("Deprecation", "true")
	h.Set("Sunset", Sunset)
}

// IsLegacyBearer reports whether r carries a legacy adk_ token (checked by prefix only, e.g. in front of /mcp).
func IsLegacyBearer(r *http.Request) bool {
	tok, ok := BearerToken(r)
	return ok && strings.HasPrefix(tok, iam.PrefixLegacy) // "adk_": adkp_/adks_ differ in the fourth character
}

// SessionCookie returns the Set-Cookie for a new session (§5.5): Secure, HttpOnly, SameSite=Lax, Path=/, no Domain.
func SessionCookie(value string, expires time.Time) http.Cookie {
	return http.Cookie{Name: CookieName, Value: value, Path: "/", Expires: expires, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

// ClearSessionCookie returns the Set-Cookie that deletes the session cookie.
func ClearSessionCookie() http.Cookie {
	return http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

// ClientIP returns RemoteAddr, or, when RemoteAddr is a trusted proxy, the right-most X-Forwarded-For hop that is
// not itself trusted. Used for rate limits, the device list (/24, /48) and the audit log; never logged.
func (a *Authenticator) ClientIP(r *http.Request) netip.Addr { return ClientIP(r, a.TrustedProxies) }

// warnUntrustedProxy logs once per process that a proxy in front is not trusted (EDGE-4).
var warnUntrustedProxy sync.Once

// ClientIP is Authenticator.ClientIP without an Authenticator.
func ClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip := ap.Addr().Unmap()
	if !isTrusted(ip, trusted) {
		if len(trusted) == 0 && (ip.IsPrivate() || ip.IsLoopback()) && r.Header.Get("X-Forwarded-For") != "" {
			warnUntrustedProxy.Do(func() {
				slog.Warn("a proxy forwards X-Forwarded-For but ADNEK_TRUSTED_PROXIES is empty: every client shares the " +
					"proxy's address, so one client's failures rate-limit everyone; set it to the proxy's network")
			})
		}
		return ip
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		h, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return ip // malformed hop: stop at the last address we could verify
		}
		ip = h.Unmap()
		if !isTrusted(ip, trusted) {
			return ip
		}
	}
	return ip
}

// RequestHost is the host name the client asked for: lower case, without port and trailing dot. X-Forwarded-Host is
// used only when the direct peer is a trusted proxy, and then its last value (the one that proxy wrote; earlier ones
// may have come from the client through a proxy that appends or passes the header on); otherwise the Host header.
func RequestHost(r *http.Request, trusted []netip.Prefix) string {
	h := r.Host
	if xfh := r.Header.Values("X-Forwarded-Host"); len(xfh) > 0 {
		if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil && isTrusted(ap.Addr().Unmap(), trusted) {
			last := xfh[len(xfh)-1]
			if v := strings.TrimSpace(last[strings.LastIndex(last, ",")+1:]); v != "" {
				h = v
			}
		}
	}
	h = strings.TrimSpace(h)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
}

func isTrusted(ip netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// UAFamily reduces a user agent to "browser / OS" family names (AGENTS.md: never store full user agents).
// ponytail: substring heuristic for the device list and audit; use uap-go (internal/enrich) if precision matters.
func UAFamily(ua string) string {
	pick := func(pairs [][2]string) string {
		for _, p := range pairs {
			if strings.Contains(ua, p[0]) {
				return p[1]
			}
		}
		return "Other"
	}
	browser := pick([][2]string{{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"},
		{"Safari/", "Safari"}, {"curl/", "curl"}, {"Go-http-client", "Go"}, {"python", "Python"}})
	os := pick([][2]string{{"Windows", "Windows"}, {"iPhone", "iOS"}, {"iPad", "iOS"}, {"Mac OS X", "macOS"},
		{"Android", "Android"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"}})
	return browser + " / " + os
}

// Client describes r for iam (rate limits, device list): client IP and the reduced user agent.
func (a *Authenticator) Client(r *http.Request) iam.Client {
	return iam.Client{IP: a.ClientIP(r), UserAgent: UAFamily(r.UserAgent())}
}

type sessionKey struct{}

// WithSession returns a context carrying the authenticated session (cookie authentication).
func WithSession(ctx context.Context, s *iam.Session) context.Context {
	return context.WithValue(ctx, sessionKey{}, s)
}

// SessionFrom returns the session stored by WithSession.
func SessionFrom(ctx context.Context) (*iam.Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(*iam.Session)
	return s, ok && s != nil
}
