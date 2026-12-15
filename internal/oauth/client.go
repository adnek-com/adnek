package oauth

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/iam"
)

// CIMD fetch limits (§7.3).
const (
	cimdTimeout  = 5 * time.Second
	cimdMaxBytes = 16 << 10
	cimdMinCache = 5 * time.Minute
	cimdMaxCache = 24 * time.Hour
)

// publicIP is the shared SSRF guard's address check (internal/egress).
func publicIP(ip netip.Addr) bool { return egress.PublicIP(ip) }

// newCIMDClient returns the SSRF-guarded client for client metadata documents (internal/egress): no proxy, no
// redirects, 5 s, every dialed address must pass allow. tlsCfg nil = system roots.
func newCIMDClient(allow func(netip.Addr) bool, tlsCfg *tls.Config) *http.Client {
	return egress.NewClient(cimdTimeout, allow, tlsCfg)
}

// cimdDoc is the part of a client metadata document adnek uses.
type cimdDoc struct {
	ClientID                string          `json:"client_id"`
	ClientName              string          `json:"client_name"`
	ClientURI               string          `json:"client_uri"`
	LogoURI                 string          `json:"logo_uri"`
	RedirectURIs            []string        `json:"redirect_uris"`
	TokenEndpointAuthMethod string          `json:"token_endpoint_auth_method"`
	JWKS                    json.RawMessage `json:"jwks"`
	JWKSURI                 string          `json:"jwks_uri"`
}

// isCIMDClientID reports whether id has the form of a client metadata document URL: https, a host, a path other
// than "/", no userinfo, fragment or dot segments.
func isCIMDClientID(id string) bool {
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" ||
		u.Path == "" || u.Path == "/" {
		return false
	}
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// fetchCIMD fetches and validates the client metadata document at id (§7.3).
func fetchCIMD(ctx context.Context, hc *http.Client, id string, now time.Time) (Client, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil) //nolint:gosec // G704: id passed validCIMDURL and hc is the egress SSRF-guarded client
	if err != nil {
		return Client{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req) //nolint:gosec // G704: hc is the egress SSRF-guarded client (public IPs only, no redirects)
	if err != nil {
		return Client{}, fmt.Errorf("fetch client metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Client{}, fmt.Errorf("fetch client metadata: status %d (redirects are not followed)", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, cimdMaxBytes+1))
	if err != nil {
		return Client{}, fmt.Errorf("fetch client metadata: %w", err)
	}
	if len(body) > cimdMaxBytes {
		return Client{}, errors.New("client metadata document exceeds 16 KB")
	}
	var doc cimdDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return Client{}, fmt.Errorf("client metadata document is not valid JSON: %w", err)
	}
	switch {
	case doc.ClientID != id:
		return Client{}, errors.New("client_id in the metadata document does not equal its URL")
	case strings.TrimSpace(doc.ClientName) == "":
		return Client{}, errors.New("client metadata document has no client_name")
	case len(doc.RedirectURIs) == 0:
		return Client{}, errors.New("client metadata document has no redirect_uris")
	case doc.TokenEndpointAuthMethod != "" && doc.TokenEndpointAuthMethod != "none" && doc.TokenEndpointAuthMethod != "private_key_jwt":
		return Client{}, fmt.Errorf("token_endpoint_auth_method %q is not supported (none or private_key_jwt)", doc.TokenEndpointAuthMethod)
	}
	method := "none"
	if doc.TokenEndpointAuthMethod == "private_key_jwt" { // confidential: authenticates with keys it publishes inline
		// ponytail: inline jwks only; fetching jwks_uri (through the same egress guard) when a client needs it.
		if len(doc.JWKS) == 0 {
			return Client{}, errors.New("private_key_jwt needs the public keys inline in jwks (jwks_uri is not supported)")
		}
		if _, err := iam.ParsePublicJWKS(doc.JWKS); err != nil {
			return Client{}, err
		}
		method = "private_key_jwt"
	}
	for _, ru := range doc.RedirectURIs {
		if !validRedirectURI(ru, true) {
			return Client{}, fmt.Errorf("redirect_uri %q must be https or http on a loopback host", ru)
		}
	}
	exp := now.Add(cacheFor(resp.Header.Get("Cache-Control")))
	return Client{
		ID: id, Registration: RegCIMD, Name: strings.TrimSpace(doc.ClientName), ClientURI: httpsOnly(doc.ClientURI),
		LogoURI: httpsOnly(doc.LogoURI), RedirectURIs: doc.RedirectURIs, AuthMethod: method, Metadata: body,
		MetadataExpiresAt: &exp,
	}, nil
}

// cacheFor returns the cache lifetime of a document from its Cache-Control max-age, clamped to 5 min – 24 h.
func cacheFor(cc string) time.Duration {
	d := cimdMinCache
	for f := range strings.SplitSeq(cc, ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(strings.ToLower(f)), "max-age="); ok {
			if n, err := strconv.Atoi(v); err == nil {
				d = time.Duration(n) * time.Second
			}
		}
	}
	return min(max(d, cimdMinCache), cimdMaxCache)
}

// httpsOnly drops URLs the consent screen must not link to (javascript:, data:, http:).
func httpsOnly(s string) string {
	if u, err := url.Parse(s); err == nil && u.Scheme == "https" && u.Host != "" {
		return s
	}
	return ""
}

// loopbackHost reports whether h is localhost or a loopback IP literal.
func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}

// validRedirectURI reports whether raw is an acceptable redirect URI (§7.3): https with a host, or http on a
// loopback host if loopback is allowed; never a fragment, userinfo or a custom scheme.
func validRedirectURI(raw string, loopback bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.User != nil || u.Opaque != "" || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return loopback && loopbackHost(u.Hostname())
	}
	return false
}

// matchRedirect returns the registered redirect URI got matches: exact string match, or, for http loopback URIs,
// equal scheme, host, path and query with any port (OAuth 2.1 §8.4.2).
func matchRedirect(registered []string, got string) bool {
	if slices.Contains(registered, got) {
		return true
	}
	g, err := url.Parse(got)
	if err != nil || g.Scheme != "http" || !loopbackHost(g.Hostname()) || g.User != nil || g.Fragment != "" {
		return false
	}
	for _, reg := range registered {
		r, err := url.Parse(reg)
		if err == nil && r.Scheme == "http" && r.Hostname() == g.Hostname() && r.Path == g.Path && r.RawQuery == g.RawQuery {
			return true
		}
	}
	return false
}

// errInvalidClient wraps every reason a client_id is rejected; other errors from client are store failures.
var errInvalidClient = errors.New("invalid client")

// rateLimitedError: the client address fetched too many metadata documents (cimdFetchLimit); answer 429.
type rateLimitedError struct{ retryAfter time.Duration }

func (e *rateLimitedError) Error() string { return "too many client metadata fetches" }

// Per client address: uncached metadata document fetches per window, so /oauth/authorize cannot be used to make
// adnek fetch URLs in bulk. Cache hits are free; a person connecting a few clients stays far below it.
const (
	cimdFetchLimit  = 20
	cimdFetchWindow = 10 * time.Minute
)

// client resolves client_id: a cached or freshly fetched metadata document for URL ids, else a registered client.
func (s *Server) client(r *http.Request, id string) (Client, error) {
	ctx := r.Context()
	if id == "" {
		return Client{}, fmt.Errorf("%w: client_id is missing", errInvalidClient)
	}
	c, err := s.d.Store.OAuthClient(ctx, id)
	if err != nil && !errors.Is(err, iam.ErrNotFound) {
		return Client{}, err
	}
	if err == nil && c.DisabledAt != nil {
		return Client{}, fmt.Errorf("%w: client is disabled", errInvalidClient)
	}
	if !isCIMDClientID(id) {
		if err != nil {
			return Client{}, fmt.Errorf("%w: unknown client_id", errInvalidClient)
		}
		return c, nil
	}
	if err == nil && c.Registration == RegCIMD && c.MetadataExpiresAt != nil && s.now().Before(*c.MetadataExpiresAt) {
		return c, nil
	}
	key, now := iam.IPKey(s.d.ClientIP(r)), s.now()
	if ra, blocked := s.cimdLimiter.Blocked(key, now); blocked {
		return Client{}, &rateLimitedError{ra}
	}
	s.cimdLimiter.Add(key, now)
	c, err = fetchCIMD(ctx, s.cimd, id, now)
	if err != nil {
		return Client{}, fmt.Errorf("%w: %w", errInvalidClient, err)
	}
	if err := s.d.Store.SaveCIMDClient(ctx, c); err != nil {
		return Client{}, err
	}
	return c, nil
}
