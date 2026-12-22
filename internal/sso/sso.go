// Package sso is single sign-on per organization: one connection per org, either OpenID Connect
// (Authorization Code + PKCE, state, nonce, ID token checked against the IdP's JWKS) or SAML 2.0 (saml.go: SP-initiated,
// signed assertions only), DNS-verified domains, JIT provisioning with a default role, group → role mapping, the
// "SSO required" policy and how far the IdP is trusted for two-step verification (mfa.go). Sessions it creates are
// ordinary iam sessions with auth_method sso.
package sso

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// Connection types.
const (
	TypeOIDC = "oidc"
	TypeSAML = "saml"
)

// Connection is an org's SSO connection. SecretEnc is the sealed OIDC client secret. For SAML, Issuer is the IdP's
// entityID (from its metadata) and ClientID is empty.
type Connection struct {
	ID             int64
	OrgID          uint32
	Type           string // TypeOIDC or TypeSAML
	Issuer         string
	ClientID       string
	SecretEnc      []byte
	AllowedDomains []string // empty = every verified domain of the org
	JITEnabled     bool
	DefaultRole    authz.OrgRole
	GroupsClaim    string // OIDC claim or SAML attribute that lists the groups
	RoleMapping    []RoleMap
	Enabled        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time

	SAMLMetadataURL string     // "" = uploaded
	SAMLMetadata    string     // IdP metadata XML
	SAMLMetadataAt  *time.Time // last fetch or upload
	EmailAttribute  string     // SAML attribute with the email address ("" = the usual names)
	SignRequests    bool       // sign AuthnRequests with the SP key
	SPKeyEnc        []byte     // sealed PKCS#8 SP signing key
	SPCert          []byte     // its certificate (DER)

	MFATrust  string   // MFAEvidence (default), MFATrust or MFARequire (mfa.go)
	MFAValues []string // extra acr / AuthnContextClassRef values that count as two-step evidence

	IDJAG bool // OIDC: the IdP may issue ID-JAGs for the org's members (idjag.go)
}

// RoleMap maps an IdP group (a value of the groups claim) to an org role; never owner.
type RoleMap struct {
	Group string        `json:"group"`
	Role  authz.OrgRole `json:"role"`
}

// Domain is an email domain an org claims; verified once its DNS TXT record was found.
type Domain struct {
	Domain     string
	Token      string
	VerifiedAt *time.Time
	CreatedAt  time.Time
}

// LoginWrite is what a successful SSO sign-in records, in one transaction.
type LoginWrite struct {
	ConnectionID int64
	OrgID        uint32
	Subject      string
	UserID       int64
	JoinRole     authz.OrgRole // add the membership with this role when missing ("" = must already be a member)
	SetRole      authz.OrgRole // set the role of a member who is not an owner ("" = keep)
}

// Store is the persistence of SSO (internal/storage/postgres). Not-found errors are iam.ErrNotFound, taken
// domains iam.ErrConflict.
type Store interface {
	SSOConnection(ctx context.Context, orgID uint32) (Connection, error)
	SSOConnectionByID(ctx context.Context, id int64) (Connection, error)
	// SaveSSOConnection creates or replaces the org's connection and sets org_policies.sso_enforced.
	SaveSSOConnection(ctx context.Context, c Connection, enforced bool, by int64) (Connection, error)
	DeleteSSOConnection(ctx context.Context, orgID uint32) error // also turns sso_enforced off
	SSOEnforced(ctx context.Context, orgID uint32) (bool, error)
	AnySSOEnabled(ctx context.Context) (bool, error)
	VerifiedDomainOrg(ctx context.Context, domain string) (uint32, error)
	OrgDomains(ctx context.Context, orgID uint32) ([]Domain, error)
	AddOrgDomain(ctx context.Context, orgID uint32, domain, token string) (Domain, error)
	VerifyOrgDomain(ctx context.Context, orgID uint32, domain string) error // iam.ErrConflict: verified by another org
	DeleteOrgDomain(ctx context.Context, orgID uint32, domain string) error
	IdentityUser(ctx context.Context, connectionID int64, subject string) (int64, error)
	// IDJAGConnections are the enabled OIDC connections of any org that accept ID-JAGs from issuer.
	IDJAGConnections(ctx context.Context, issuer string) ([]Connection, error)
	// RecordSSOLogin links the identity, adds or updates the membership as w says and bumps last_login_at.
	// It returns the member's role afterwards and whether the membership was created.
	RecordSSOLogin(ctx context.Context, w LoginWrite) (authz.OrgRole, bool, error)
	// BreakGlassOwners counts the org's active owners who can sign in without SSO (password or passkey).
	BreakGlassOwners(ctx context.Context, orgID uint32) (int, error)
	Membership(ctx context.Context, orgID uint32, userID int64) (authz.Membership, error)
	// UserGrants are the user's memberships (and site grants) in every org.
	UserGrants(ctx context.Context, userID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error)
	UpdateSAMLMetadata(ctx context.Context, connectionID int64, metadata string) error
	// ConsumeSAMLAssertion records an accepted assertion ID until expiresAt; false = already recorded (replay).
	ConsumeSAMLAssertion(ctx context.Context, connectionID int64, assertionID string, expiresAt time.Time) (bool, error)
}

// Users is the slice of iam.Service SSO needs.
type Users interface {
	User(ctx context.Context, id int64) (iam.User, error)
	UserByEmail(ctx context.Context, email string) (iam.User, error)
	CreateUser(ctx context.Context, in iam.NewUser) (iam.User, error)
	StartSSOSession(ctx context.Context, userID, connectionID int64, aal uint8, authTime time.Time, mfa string, c iam.Client) (iam.NewSession, error)
	AuthenticateSession(ctx context.Context, cookie string) (authz.Principal, iam.Session, error)
	Logout(ctx context.Context, sessionID int64) error
	// WatchAgents notes the suspended agents before a role change by group mapping (agents of a supervisor who loses
	// the agent's role are suspended), so the change is audited per agent.
	WatchAgents(ctx context.Context, userID int64) (iam.AgentChanges, error)
}

// Config configures the Service.
type Config struct {
	BaseURL   string                                                   // ADNEK_BASE_URL; the callback is BaseURL + CallbackPath
	Sealer    *iam.Sealer                                              // ADNEK_SECRET_KEY: client secrets and the login state cookie
	HTTP      *http.Client                                             // requests to the IdP (egress-guarded in production)
	AllowHTTP bool                                                     // http:// issuers (ADNEK_SSO_PRIVATE_ISSUERS, internal IdPs)
	LookupTXT func(ctx context.Context, name string) ([]string, error) // nil = net.DefaultResolver
	Audit     func(ctx context.Context, e audit.Event)                 // nil = no audit
	Client    func(r *http.Request) iam.Client                         // caller address and reduced user agent
}

// Bindings of the values SSO seals (iam.SealedIn): the connection's columns, bound to its org, and the sign-in state.
const (
	clientSecretColumn = "sso_connections.secret_enc"
	spKeyColumn        = "sso_connections.saml_sp_key_enc"
	stateBinding       = "sso_state"
)

// Service implements SSO.
type Service struct {
	store Store
	users Users
	cfg   Config
	now   func() time.Time

	mu        sync.Mutex
	providers map[string]cachedProvider // by issuer
}

// New returns a Service. Sealer and HTTP are required.
func New(store Store, users Users, cfg Config) (*Service, error) {
	if cfg.Sealer == nil || cfg.HTTP == nil {
		return nil, errors.New("sso: needs ADNEK_SECRET_KEY")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Service{store: store, users: users, cfg: cfg, now: time.Now, providers: map[string]cachedProvider{}}, nil
}

// Paths of the browser endpoints (Mount).
const (
	StartPath    = "/api/v1/auth/sso/start"
	CallbackPath = "/api/v1/auth/sso/callback"
)

// CallbackURL is the redirect URI to register at the IdP.
func (s *Service) CallbackURL() string { return s.cfg.BaseURL + CallbackPath }

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", iam.ErrInvalidInput, fmt.Sprintf(format, a...))
}

// Settings is an org's SSO configuration as the settings pane shows it.
type Settings struct {
	Connection *Connection
	Required   bool
	Domains    []Domain
	IdP        *IdPInfo // SAML: what the stored IdP metadata says
}

// Available reports whether any organization has an enabled connection (the login page then offers SSO; this
// says nothing about a particular account or domain).
func (s *Service) Available(ctx context.Context) bool {
	ok, err := s.store.AnySSOEnabled(ctx)
	return err == nil && ok
}

// Get returns the org's SSO settings.
func (s *Service) Get(ctx context.Context, orgID uint32) (Settings, error) {
	var out Settings
	c, err := s.store.SSOConnection(ctx, orgID)
	switch {
	case err == nil:
		out.Connection = &c
		if c.Type == TypeSAML {
			if _, info, err := s.parseIdPMetadata([]byte(c.SAMLMetadata)); err == nil {
				out.IdP = &info
			}
		}
	case !errors.Is(err, iam.ErrNotFound):
		return out, err
	}
	if out.Required, err = s.store.SSOEnforced(ctx, orgID); err != nil {
		return out, err
	}
	out.Domains, err = s.store.OrgDomains(ctx, orgID)
	return out, err
}

// Input is a connection as an owner saves it.
type Input struct {
	Type           string // TypeOIDC ("" too) or TypeSAML
	Issuer         string // OIDC
	ClientID       string // OIDC
	ClientSecret   string // OIDC; "" keeps the stored secret
	AllowedDomains []string
	JITEnabled     bool
	DefaultRole    authz.OrgRole
	GroupsClaim    string
	RoleMapping    []RoleMap
	Enabled        bool
	Required       bool // org_policies.sso_enforced

	SAMLMetadataURL string // SAML: fetch the IdP metadata from here (refreshed daily) …
	SAMLMetadataXML string // … or this upload; both empty keep the stored metadata
	EmailAttribute  string // SAML
	SignRequests    bool   // SAML

	MFATrust  string // "" = MFAEvidence
	MFAValues []string

	IDJAG bool // OIDC only: accept ID-JAGs from the IdP (Enterprise-Managed Authorization, idjag.go)
}

func assignable(r authz.OrgRole) bool { return r.Valid() && r != authz.RoleOwner }

// Save validates and stores the org's connection and the "SSO required" switch (security:manage, checked by the
// caller). Requiring SSO needs an enabled connection, a verified domain and an owner who can sign in without SSO.
func (s *Service) Save(ctx context.Context, actorID int64, orgID uint32, in Input) (Settings, error) {
	c := Connection{OrgID: orgID, Type: in.Type, JITEnabled: in.JITEnabled, DefaultRole: in.DefaultRole,
		GroupsClaim: strings.TrimSpace(in.GroupsClaim), Enabled: in.Enabled, IDJAG: in.IDJAG}
	if c.Type == "" {
		c.Type = TypeOIDC
	}
	if c.IDJAG && c.Type != TypeOIDC {
		return Settings{}, invalid("identity assertion grants (ID-JAG) need an OIDC connection")
	}
	var err error
	if c.MFATrust, c.MFAValues, err = checkMFA(in.MFATrust, in.MFAValues); err != nil {
		return Settings{}, err
	}
	old, err := s.store.SSOConnection(ctx, orgID)
	if err != nil && !errors.Is(err, iam.ErrNotFound) {
		return Settings{}, err
	}
	switch c.Type {
	case TypeOIDC:
		err = s.prepareOIDC(&c, old, in)
	case TypeSAML:
		err = s.prepareSAML(ctx, &c, old, in)
	default:
		err = invalid("the connection type must be oidc or saml")
	}
	if err != nil {
		return Settings{}, err
	}
	if c.DefaultRole == "" {
		c.DefaultRole = authz.RoleViewer
	}
	if !assignable(c.DefaultRole) {
		return Settings{}, invalid("the default role must be admin, analyst, viewer, member or billing")
	}
	if c.GroupsClaim == "" {
		c.GroupsClaim = "groups"
	}
	if len(c.GroupsClaim) > 200 || strings.ContainsAny(c.GroupsClaim, " \t\n") {
		return Settings{}, invalid("the groups claim must be a claim name without spaces")
	}
	for _, d := range in.AllowedDomains {
		d, err := normalizeDomain(d)
		if err != nil {
			return Settings{}, err
		}
		if !slices.Contains(c.AllowedDomains, d) {
			c.AllowedDomains = append(c.AllowedDomains, d)
		}
	}
	if len(c.AllowedDomains) > 50 || len(in.RoleMapping) > 100 {
		return Settings{}, invalid("at most 50 domains and 100 group mappings")
	}
	c.AllowedDomains = nonNil(c.AllowedDomains)
	c.RoleMapping = []RoleMap{}
	for _, m := range in.RoleMapping {
		m.Group = strings.TrimSpace(m.Group)
		if m.Group == "" || len(m.Group) > 256 {
			return Settings{}, invalid("every group mapping needs a group name")
		}
		if !assignable(m.Role) {
			return Settings{}, invalid("group %q: groups can map to admin, analyst, viewer, member or billing, never owner", m.Group)
		}
		c.RoleMapping = append(c.RoleMapping, m)
	}
	if in.Required {
		if err := s.canRequire(ctx, orgID, c.Enabled); err != nil {
			return Settings{}, err
		}
	}
	if _, err := s.store.SaveSSOConnection(ctx, c, in.Required, actorID); err != nil {
		return Settings{}, err
	}
	s.forget(old.Issuer)
	return s.Get(ctx, orgID)
}

// prepareOIDC checks issuer and client ID and seals a new client secret (or keeps the stored one).
func (s *Service) prepareOIDC(c *Connection, old Connection, in Input) error {
	var err error
	if c.Issuer, err = s.checkIssuer(in.Issuer); err != nil {
		return err
	}
	if c.ClientID = strings.TrimSpace(in.ClientID); c.ClientID == "" || len(c.ClientID) > 255 {
		return invalid("enter the client ID from your identity provider")
	}
	c.SecretEnc = old.SecretEnc
	if in.ClientSecret != "" {
		if len(in.ClientSecret) > 4096 {
			return invalid("the client secret is too long")
		}
		if c.SecretEnc, err = s.cfg.Sealer.Seal([]byte(in.ClientSecret), iam.SealedIn(clientSecretColumn, int64(c.OrgID))); err != nil {
			return err
		}
	}
	if c.SecretEnc == nil {
		return invalid("enter the client secret from your identity provider")
	}
	return nil
}

func (s *Service) canRequire(ctx context.Context, orgID uint32, enabled bool) error {
	if !enabled {
		return invalid("turn the connection on before you require single sign-on")
	}
	ds, err := s.store.OrgDomains(ctx, orgID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(ds, func(d Domain) bool { return d.VerifiedAt != nil }) {
		return invalid("verify a domain first: single sign-on is required only for members with an email address in a verified domain")
	}
	n, err := s.store.BreakGlassOwners(ctx, orgID)
	if err != nil {
		return err
	}
	if n == 0 {
		return invalid("at least one owner needs a password or passkey to sign in if the identity provider is down")
	}
	return nil
}

// Delete removes the org's connection; requiring SSO is turned off with it.
func (s *Service) Delete(ctx context.Context, orgID uint32) error {
	c, err := s.store.SSOConnection(ctx, orgID)
	if err != nil {
		return err
	}
	s.forget(c.Issuer)
	return s.store.DeleteSSOConnection(ctx, orgID)
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// checkIssuer accepts an https issuer URL (http only with AllowHTTP) without query or fragment.
func (s *Service) checkIssuer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil ||
		(u.Scheme != "https" && (u.Scheme != "http" || !s.cfg.AllowHTTP)) || len(raw) > 512 {
		if err == nil && u.Scheme == "http" {
			return "", invalid("the issuer URL must use https (set ADNEK_SSO_PRIVATE_ISSUERS=true for an internal http IdP)")
		}
		return "", invalid("enter the issuer URL of your identity provider, e.g. https://login.microsoftonline.com/<tenant-id>/v2.0")
	}
	return raw, nil
}

// normalizeDomain lower-cases and checks an email domain (punycode for IDNs).
func normalizeDomain(d string) (string, error) {
	d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
	labels := strings.Split(d, ".")
	if len(d) > 253 || len(labels) < 2 {
		return "", invalid("%q is not a domain like example.com", d)
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", invalid("%q is not a domain like example.com", d)
		}
		for _, c := range l {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", invalid("%q is not a domain like example.com (use punycode for international domains)", d)
			}
		}
	}
	return d, nil
}

// emailDomain returns the domain part of a normalized address.
func emailDomain(email string) string {
	_, d, _ := strings.Cut(email, "@")
	return d
}

// domainVerified reports whether domain is verified by org.
func (s *Service) domainVerified(ctx context.Context, domain string, org uint32) (bool, error) {
	o, err := s.store.VerifiedDomainOrg(ctx, domain)
	if errors.Is(err, iam.ErrNotFound) {
		return false, nil
	}
	return err == nil && o == org, err
}

func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// TXT record of domain verification.
const challengePrefix = "_adnek-challenge."

// TXTRecord returns the name and value of the DNS TXT record that proves control of d.
func TXTRecord(d Domain) (name, value string) {
	return challengePrefix + d.Domain, "adnek-verification=" + d.Token
}

// AddDomain claims a domain for the org; it stays unverified until VerifyDomain finds the TXT record.
func (s *Service) AddDomain(ctx context.Context, orgID uint32, domain string) (Domain, error) {
	d, err := normalizeDomain(domain)
	if err != nil {
		return Domain{}, err
	}
	if other, err := s.store.VerifiedDomainOrg(ctx, d); err == nil && other != orgID {
		return Domain{}, fmt.Errorf("%w: domain verified by another organization", iam.ErrConflict)
	}
	return s.store.AddOrgDomain(ctx, orgID, d, randomString()[:32])
}

// VerifyDomain looks up the domain's TXT record and marks it verified when the token is there.
func (s *Service) VerifyDomain(ctx context.Context, orgID uint32, domain string) (Domain, error) {
	ds, err := s.store.OrgDomains(ctx, orgID)
	if err != nil {
		return Domain{}, err
	}
	i := slices.IndexFunc(ds, func(d Domain) bool { return d.Domain == domain })
	if i < 0 {
		return Domain{}, iam.ErrNotFound
	}
	d := ds[i]
	if d.VerifiedAt != nil {
		return d, nil
	}
	name, want := TXTRecord(d)
	lookup := s.cfg.LookupTXT
	if lookup == nil {
		lookup = defaultLookupTXT
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	recs, err := lookup(lctx, name)
	if err != nil || !slices.Contains(recs, want) {
		return d, invalid("no TXT record %s with the value %s found yet; DNS changes can take a few minutes", name, want)
	}
	if err := s.store.VerifyOrgDomain(ctx, orgID, d.Domain); err != nil {
		return d, err
	}
	now := s.now()
	d.VerifiedAt = &now
	return d, nil
}

// DeleteDomain removes a domain; the last verified domain stays while SSO is required.
func (s *Service) DeleteDomain(ctx context.Context, orgID uint32, domain string) error {
	ds, err := s.store.OrgDomains(ctx, orgID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(ds, func(d Domain) bool { return d.Domain == domain })
	if i < 0 {
		return iam.ErrNotFound
	}
	if ds[i].VerifiedAt != nil {
		verified := 0
		for _, d := range ds {
			if d.VerifiedAt != nil {
				verified++
			}
		}
		req, err := s.store.SSOEnforced(ctx, orgID)
		if err != nil {
			return err
		}
		if req && verified == 1 {
			return invalid("turn off “Require single sign-on” before you remove the last verified domain")
		}
	}
	return s.store.DeleteOrgDomain(ctx, orgID, domain)
}

// connectionForEmail finds the enabled connection of the org that verified email's domain (home realm discovery).
func (s *Service) connectionForEmail(ctx context.Context, email string) (Connection, error) {
	e, err := iam.NormalizeEmail(email)
	if err != nil {
		return Connection{}, iam.ErrNotFound
	}
	org, err := s.store.VerifiedDomainOrg(ctx, emailDomain(e))
	if err != nil {
		return Connection{}, err
	}
	c, err := s.store.SSOConnection(ctx, org)
	if err != nil {
		return Connection{}, err
	}
	if !c.Enabled {
		return Connection{}, iam.ErrNotFound
	}
	return c, nil
}

func (s *Service) audit(ctx context.Context, r *http.Request, e audit.Event) {
	if s.cfg.Audit == nil {
		return
	}
	if s.cfg.Client != nil && r != nil {
		c := s.cfg.Client(r)
		e.IP, e.UserAgent = c.IP, c.UserAgent
	}
	if e.ActorType == "" {
		e.ActorType = audit.ActorAnonymous
	}
	s.cfg.Audit(ctx, e)
}
