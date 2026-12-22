// Package oauth is adnek's minimal OAuth 2.1 authorization server for MCP clients and third-party apps:
// RFC 8414 and RFC 9728 metadata, /oauth/authorize with Client ID Metadata Documents (primary) and
// Dynamic Client Registration (compatibility), PKCE S256 only, the consent decision API for the web consent
// screen, /oauth/token (authorization_code, refresh_token with rotation and reuse detection, client_credentials for
// agents' OAuth clients in agent.go, jwt-bearer with identity assertion grants in idjag.go), /oauth/revoke and
// /oauth/register. Tokens are opaque (adko_ access 1 h, adkr_ refresh), stored as SHA-256 and bound to one
// resource ({base}/mcp or {base}/api/v1); agents' access tokens are signed instead (15 min, /mcp only). VerifyToken
// is the resource-server side.
//
// Wiring (internal/app, once ADNEK_BASE_URL is set; without it OAuth stays off, §7.1):
//
//	srv, err := oauth.New(oauth.Config{BaseURL: cfg.BaseURL, DCR: cfg.OAuthDCR}, oauth.Deps{
//		Store:    pg,                     // *postgres.DB implements oauth.Store
//		Session:  sessionPrincipal,       // cookie → authz.Principal via auth.Authenticator.Authenticate(r, true)
//		ClientIP: authn.ClientIP,         // trusted-proxy aware
//		Audit:    auditWriter,            // *audit.Writer
//	})
//	srv.Mount(mux)                        // well-known metadata + /oauth/* (exact paths; the SPA keeps "/")
//	go srv.RunCleanup(ctx)                // daily: expired codes/tokens, unused DCR clients
//
// In internal/auth, dispatch bearer tokens with prefix adko_ to srv.VerifyToken(ctx, tok, srv.MCPResource())
// on /mcp (srv.APIResource() on /api/v1), and answer 401/403 with srv.UnauthorizedChallenge /
// srv.InsufficientScopeChallenge. The SPA route ConsentPath (default /oauth/consent) renders the consent screen
// from GET /oauth/authorize/details?<authorize query> and posts POST /oauth/authorize/decision.
package oauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Lifetimes (§6.1, §7.4, §7.5).
const (
	AccessTTL    = time.Hour
	CodeTTL      = 60 * time.Second
	MaxGrantAge  = 30 * 24 * time.Hour // absolute end of a refresh chain (MCP concept §12.8)
	DCRUnusedTTL = 30 * 24 * time.Hour
)

// Token prefixes (§6.2).
const (
	PrefixAccess  = iam.PrefixOAuthAccess
	PrefixRefresh = iam.PrefixOAuthRefresh
)

// Client registrations (oauth_clients.registration).
const (
	RegCIMD = "cimd"
	RegDCR  = "dcr"
)

// ErrUsed is returned by Store.RedeemOAuthCode and Store.RotateOAuthRefresh when the code or refresh token was used
// concurrently (the caller then treats it as a replay).
var ErrUsed = errors.New("oauth: already used")

// Client is an OAuth client (oauth_clients).
type Client struct {
	ID                string
	Registration      string // cimd | dcr | preregistered
	Name              string
	ClientURI         string
	LogoURI           string
	RedirectURIs      []string
	AuthMethod        string // none (public clients only in P1)
	Metadata          []byte // JSON as received
	MetadataExpiresAt *time.Time
	CreatedAt         time.Time
	DisabledAt        *time.Time
}

// Code is a single-use authorization code (oauth_codes).
type Code struct {
	Hash          []byte
	ClientID      string
	UserID        int64
	OrgID         uint32
	RedirectURI   string
	CodeChallenge string
	Resource      string
	Scopes        []authz.Permission
	SiteIDs       []uint32
	RefreshDays   int
	ExpiresAt     time.Time
	UsedAt        *time.Time
	GrantID       int64              // 0 = not redeemed yet
	Restrictions  authz.Restrictions // the consent's choice (toolsets), copied to the grant
	// AALFromIdP: the consenting SSO session's two-step verification came from this org's identity provider; copied to
	// the grant (Grant.AALFromIdP).
	AALFromIdP bool
}

// Grant is a user's consent for one client, org and resource (oauth_grants).
type Grant struct {
	ID           int64
	OrgID        uint32
	UserID       int64
	ClientID     string
	Resource     string
	Scopes       []authz.Permission
	SiteIDs      []uint32
	RefreshDays  int
	CreatedAt    time.Time
	LastUsedAt   *time.Time
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	Restrictions authz.Restrictions // MCP restrictions (concept §6.3)
	// AALFromIdP: an ID-JAG grant whose identity provider vouched for two-step verification (sso.IDJAG.AAL); the grant
	// counts as AAL 2 in its org (grantAAL).
	AALFromIdP bool
}

// Token kinds (oauth_tokens.kind).
const (
	KindAccess  = "access"
	KindRefresh = "refresh"
)

// Token is an issued access or refresh token (oauth_tokens).
type Token struct {
	Hash      []byte
	GrantID   int64
	Kind      string
	ExpiresAt time.Time
	UsedAt    *time.Time
	// Scopes narrow an access token issued by a refresh that asked for fewer (nil = the grant's). Reading a token
	// returns them as its Grant's Scopes.
	Scopes []authz.Permission
}

// UserGrant is an active grant as listed under Account → Connected apps (§10). *postgres.DB lists and revokes
// them (ListUserOAuthGrants, RevokeUserOAuthGrant) for the /api/v1/me/oauth-grants endpoints.
type UserGrant struct {
	ID           int64
	OrgID        uint32
	OrgName      string
	ClientID     string
	ClientName   string
	Registration string // cimd | dcr
	LogoURI      string
	Resource     string
	Scopes       []authz.Permission
	SiteIDs      []uint32 // nil = all sites
	CreatedAt    time.Time
	LastUsedAt   *time.Time
	ExpiresAt    time.Time
	Restrictions authz.Restrictions
	// Org-wide lists (Settings › AI access): who granted it.
	UserID    int64
	UserEmail string
	UserName  string
}

// Org is what the consent screen needs per org: name and the client trust policy (§4.9 org_policies).
type Org struct {
	ID              uint32
	Name            string
	ClientAllowlist bool     // mcp_client_policy = 'allowlist'
	AllowedHosts    []string // mcp_client_allowlist
}

// Store is the persistence of the authorization server. *postgres.DB implements it. Not found is
// iam.ErrNotFound.
type Store interface {
	OAuthClient(ctx context.Context, id string) (Client, error)
	SaveCIMDClient(ctx context.Context, c Client) error    // insert or refresh the cache
	CreateOAuthClient(ctx context.Context, c Client) error // DCR
	CreateOAuthCode(ctx context.Context, c Code) error
	OAuthCode(ctx context.Context, hash []byte) (Code, error)
	// RedeemOAuthCode marks the code used, creates g and stores access and refresh for it, in one transaction.
	// ErrUsed if the code was used meanwhile.
	RedeemOAuthCode(ctx context.Context, codeHash []byte, g Grant, access, refresh Token) (Grant, error)
	// IssueOAuthGrant creates g with its only token access in one transaction (identity assertion grants).
	// iam.ErrNotFound when the membership is gone.
	IssueOAuthGrant(ctx context.Context, g Grant, access Token) (Grant, error)
	OAuthToken(ctx context.Context, hash []byte) (Token, Grant, error)
	OAuthGrant(ctx context.Context, orgID uint32, id int64) (Grant, error) // of org, any state
	// RotateOAuthRefresh marks oldHash used and stores the new pair, in one transaction. ErrUsed if it was used meanwhile.
	RotateOAuthRefresh(ctx context.Context, oldHash []byte, access, refresh Token) error
	RevokeOAuthGrant(ctx context.Context, id int64) error
	TouchOAuthGrant(ctx context.Context, id int64) error // last_used_at, at most once per minute
	// DeleteExpiredOAuth deletes expired codes and tokens and DCR clients unused since dcrCutoff without live grants.
	DeleteExpiredOAuth(ctx context.Context, now, dcrCutoff time.Time) error
	OAuthOrgs(ctx context.Context, ids []uint32) ([]Org, error)

	// Shared with iam.Store.
	UserByID(ctx context.Context, id int64) (iam.User, error)
	UserGrants(ctx context.Context, userID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error)
	SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error)
}

// Auditor receives OAuth audit events (*audit.Writer implements it). Nil discards.
type Auditor interface {
	Write(ctx context.Context, e audit.Event)
}

// Config configures the authorization server.
type Config struct {
	// BaseURL is ADNEK_BASE_URL and the issuer, e.g. https://analytics.example.com (no trailing slash).
	// HTTPS is required; http is accepted on loopback hosts for development.
	BaseURL string
	// DCR enables /oauth/register (ADNEK_OAUTH_DCR, default on until 2027-07, §7.3).
	DCR bool
	// ResourceName is shown by clients (PRM resource_name). Default "adnek Analytics".
	ResourceName string
	// ConsentPath is the SPA route of the consent screen. Default "/oauth/consent".
	ConsentPath string
	// TokenKey signs agents' client-credentials access tokens (agent.go), derived from ADNEK_SECRET_KEY so every replica
	// accepts them. Without it (or without Deps.Agents) client_credentials is not offered.
	TokenKey []byte
}

// Deps are the collaborators of the server.
type Deps struct {
	Store Store
	// Session returns the browser-session principal of r (cookie). Any error means "not logged in" (401).
	// Principals with another credential type are rejected: consent is session only (§3.4).
	Session func(r *http.Request) (authz.Principal, error)
	// ClientIP returns the client address (rate limits, audit). Default: RemoteAddr.
	ClientIP func(r *http.Request) netip.Addr
	Audit    Auditor
	Log      *slog.Logger
	// CIMDClient fetches client metadata documents. nil (always in production) = the SSRF-guarded client.
	// Tests set it to reach an httptest TLS server on loopback.
	CIMDClient *http.Client
	// Agents resolves agents' OAuth clients for client_credentials (*iam.Service). nil: the grant is not offered.
	Agents Agents
	// IDJAG verifies identity assertion grants for jwt-bearer (*sso.Service). nil: the grant is not offered.
	IDJAG IDJAGVerifier
}

// Server is the authorization server.
type Server struct {
	cfg        Config
	d          Deps
	issuer     string
	mcp, api   string // canonical resource URIs
	cimd       *http.Client
	dcrLimiter *iam.Limiter
	// cimdLimiter bounds uncached metadata document fetches per client address.
	// Shared across replicas through Valkey when configured, like every iam.Limiter.
	cimdLimiter *iam.Limiter
	// jtiSeen remembers client assertion and ID-JAG ids for MaxAssertionTTL (replay); shared through Valkey like every
	// iam.Limiter.
	jtiSeen *iam.Limiter
	// clientAuthAudit bounds the audit entries of failed client authentication on the jwt-bearer path per address.
	clientAuthAudit *iam.Limiter
	now             func() time.Time
}

// New validates cfg and returns a server.
func New(cfg Config, d Deps) (*Server, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Host == "" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.HasSuffix(cfg.BaseURL, "/") || (u.Scheme != "https" && !(u.Scheme == "http" && loopbackHost(u.Hostname()))) {
		return nil, fmt.Errorf("oauth: base url %q must be https://host without path or trailing slash (http only on loopback)", cfg.BaseURL)
	}
	if cfg.ResourceName == "" {
		cfg.ResourceName = "adnek Analytics"
	}
	if cfg.ConsentPath == "" {
		cfg.ConsentPath = "/oauth/consent"
	}
	if d.ClientIP == nil {
		d.ClientIP = remoteIP
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	cimd := d.CIMDClient
	if cimd == nil {
		cimd = newCIMDClient(publicIP, nil)
	}
	return &Server{
		cfg: cfg, d: d, issuer: cfg.BaseURL, mcp: cfg.BaseURL + "/mcp", api: cfg.BaseURL + "/api/v1",
		cimd: cimd, dcrLimiter: iam.NewLimiter("dcr_ip", 10, time.Hour), cimdLimiter: iam.NewLimiter("cimd_fetch", cimdFetchLimit, cimdFetchWindow),
		jtiSeen: iam.NewLimiter("client_assertion_jti", 1, MaxAssertionTTL), clientAuthAudit: iam.NewLimiter("id_jag_client_auth_audit", 0, time.Minute),
		now: time.Now,
	}, nil
}

// MCPResource is the canonical URI of the MCP endpoint ({base}/mcp).
func (s *Server) MCPResource() string { return s.mcp }

// APIResource is the canonical URI of the REST API ({base}/api/v1).
func (s *Server) APIResource() string { return s.api }

// Mount registers the metadata documents and the /oauth endpoints on mux (method-qualified exact paths).
//
// Metadata, token, revocation and registration are open to browser-based public clients on any origin
// (publicCORS); authorize and the consent API are not (cookie session, top-level navigation).
func (s *Server) Mount(mux *http.ServeMux) {
	public := func(method, path string, h http.Handler) {
		h = publicCORS(method, h)
		mux.Handle(method+" "+path, h)
		mux.Handle("OPTIONS "+path, h)
	}
	public("GET", "/.well-known/oauth-authorization-server", http.HandlerFunc(s.handleASMetadata))
	for path, res := range map[string]string{
		"/.well-known/oauth-protected-resource":              s.mcp, // root: describes /mcp (§7.2)
		"/.well-known/oauth-protected-resource/mcp":          s.mcp,
		"/.well-known/oauth-protected-resource/mcp/readonly": s.MCPReadOnlyResource(),
		"/.well-known/oauth-protected-resource/api/v1":       s.api,
	} {
		public("GET", path, s.prmHandler(res))
	}
	mux.HandleFunc("GET /oauth/authorize", s.handleAuthorize)
	mux.HandleFunc("GET /oauth/authorize/details", s.handleDetails)
	mux.Handle("POST /oauth/authorize/decision", http.NewCrossOriginProtection().Handler(http.HandlerFunc(s.handleDecision)))
	public("POST", "/oauth/token", http.HandlerFunc(s.handleToken))
	public("POST", "/oauth/revoke", http.HandlerFunc(s.handleRevoke))
	if s.cfg.DCR {
		public("POST", "/oauth/register", http.HandlerFunc(s.handleRegister))
	}
}

// publicCORS lets scripts on any origin call h (OAuth 2.1 browser-based public clients, MCP clients in a browser)
// and answers the preflight itself. "*" without credentials is safe here: these endpoints read no cookies and
// authenticate by PKCE verifier, refresh token or nothing. WWW-Authenticate and Retry-After are readable by the
// script (invalid_client challenges, 429).
func publicCORS(method string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Access-Control-Allow-Origin", "*")
		hd.Set("Access-Control-Expose-Headers", "WWW-Authenticate, Retry-After")
		if r.Method != http.MethodOptions {
			h.ServeHTTP(w, r)
			return
		}
		hd.Set("Access-Control-Allow-Methods", method+", OPTIONS")
		hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version")
		hd.Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
	})
}

// RunCleanup deletes expired codes and tokens and unused DCR clients once right away, then daily, until ctx ends.
// Safe on several pods at once (plain DELETEs).
func (s *Server) RunCleanup(ctx context.Context) {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Cleanup(ctx); err != nil && ctx.Err() == nil {
				s.d.Log.Warn("oauth cleanup failed", "err", err)
			}
			t.Reset(24 * time.Hour)
		}
	}
}

// Cleanup runs one cleanup pass (see RunCleanup).
func (s *Server) Cleanup(ctx context.Context) error {
	now := s.now()
	return s.d.Store.DeleteExpiredOAuth(ctx, now, now.Add(-DCRUnusedTTL))
}

func (s *Server) audit(ctx context.Context, r *http.Request, e audit.Event) {
	if s.d.Audit == nil {
		return
	}
	if e.ActorType == "" {
		e.ActorType = audit.ActorUser
	}
	if e.ActorID == 0 && e.ActorType == audit.ActorUser {
		e.ActorType = audit.ActorAnonymous
	}
	e.CredentialType = string(authz.CredOAuth)
	if r != nil {
		e.IP = s.d.ClientIP(r)
	}
	s.d.Audit.Write(ctx, e)
}

func remoteIP(r *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}
