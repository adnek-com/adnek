package sso

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// Enterprise-Managed Authorization (MCP extension, draft-ietf-oauth-identity-assertion-authz-grant): an org whose
// OIDC connection has IDJAG on trusts its identity provider to issue Identity Assertion JWT Authorization Grants. A
// client exchanges the member's ID token for an ID-JAG at the IdP (RFC 8693) and presents it at adnek's token endpoint
// (RFC 7523 jwt-bearer); internal/oauth issues the access token after VerifyIDJAG has checked it.

// IDJAGType is the typ header every ID-JAG carries.
const IDJAGType = "oauth-id-jag+jwt"

// MaxIDJAGLifetime bounds how far in the future an ID-JAG may expire: IdPs issue them for minutes (spec §9.2).
const MaxIDJAGLifetime = time.Hour

// ErrIDJAG wraps every reason an ID-JAG is refused (the token endpoint answers invalid_grant). Other errors are failures
// of the store or the IdP's discovery (server_error).
var ErrIDJAG = errors.New("invalid ID-JAG")

// IDJAG is a verified ID-JAG: whose member it is, in which org through which connection, for which client.
type IDJAG struct {
	OrgID        uint32
	ConnectionID int64
	UserID       int64
	Subject      string
	ClientID     string
	Resources    []string // the resource claim; nil = not stated
	Scope        string   // the scope claim, space-separated; "" = not stated
	JTI          string
	Expiry       time.Time
	// AAL is 2 when the IdP's word counts as two-step verification under the connection's two-step trust (amr / acr
	// evidence, or MFATrust), exactly as for a browser sign-in; it counts in OrgID only. MFA is the evidence ("" = none).
	AAL uint8
	MFA string
}

// idjagClaims are the claims adnek reads beyond what go-oidc verifies (iss, aud, exp, signature).
type idjagClaims struct {
	ClientID string          `json:"client_id"`
	JTI      string          `json:"jti"`
	IAT      json.Number     `json:"iat"`
	Resource json.RawMessage `json:"resource"`
	Scope    string          `json:"scope"`
	ACR      string          `json:"acr"`
	AMR      any             `json:"amr"`
}

// VerifyIDJAG checks an ID-JAG for audience (adnek's issuer identifier): the typ header, an issuer that an enabled OIDC
// connection with IDJAG trusts, the signature against that IdP's JWKS (from its discovery document), aud, exp (at most
// MaxIDJAGLifetime ahead), and the required sub, client_id, jti and iat; then maps the subject to the member it is linked
// to (user_identities, created by the member's SSO sign-ins) and sets AAL from the amr / acr claims under the
// connection's two-step trust (applyMFA, as a browser sign-in: MFARequire refuses an ID-JAG without the evidence). No
// account is ever created from an ID-JAG. Membership, the user's status and the org's MCP policy are the caller's to
// check; RecordIDJAGSignIn counts an exchanged ID-JAG as an SSO sign-in.
// ponytail: jti is not tracked (the spec allows re-presenting an ID-JAG until it expires); track it if an IdP or org
// needs single use.
func (s *Service) VerifyIDJAG(ctx context.Context, raw, audience string) (IDJAG, error) {
	bad := func(format string, a ...any) (IDJAG, error) {
		return IDJAG{}, fmt.Errorf("%w: %s", ErrIDJAG, fmt.Sprintf(format, a...))
	}
	parts := strings.Split(raw, ".")
	if len(raw) > 16<<10 || len(parts) != 3 {
		return bad("not a signed JWT")
	}
	var hdr struct {
		Typ string `json:"typ"`
	}
	var unverified struct {
		Iss string `json:"iss"`
	}
	if decodeSegment(parts[0], &hdr) != nil || decodeSegment(parts[1], &unverified) != nil {
		return bad("not a signed JWT")
	}
	if !strings.EqualFold(hdr.Typ, IDJAGType) {
		return bad("typ must be %s", IDJAGType)
	}
	conns, err := s.store.IDJAGConnections(ctx, unverified.Iss)
	if err != nil {
		return IDJAG{}, err
	}
	if len(conns) == 0 {
		return bad("the issuer is not trusted for identity assertion grants")
	}
	p, err := s.provider(ctx, unverified.Iss)
	if err != nil {
		return IDJAG{}, fmt.Errorf("sso: id-jag issuer discovery: %w", err)
	}
	idt, err := p.VerifierContext(s.idpContext(ctx), &oidc.Config{ClientID: audience, Now: s.now,
		SupportedSigningAlgs: []string{oidc.RS256, oidc.RS384, oidc.RS512, oidc.ES256, oidc.ES384, oidc.PS256}}).Verify(ctx, raw)
	if err != nil {
		return bad("%v", err) // signature, issuer, audience or expiry
	}
	var c idjagClaims
	if err := idt.Claims(&c); err != nil {
		return bad("claims: %v", err)
	}
	iat, _ := c.IAT.Int64()
	switch {
	case idt.Subject == "" || c.ClientID == "" || c.JTI == "" || iat == 0:
		return bad("sub, client_id, jti and iat are required")
	case idt.Expiry.After(s.now().Add(MaxIDJAGLifetime)):
		return bad("expires more than %s ahead", MaxIDJAGLifetime)
	case time.Unix(iat, 0).After(s.now().Add(time.Minute)):
		return bad("issued in the future")
	}
	out := IDJAG{Subject: idt.Subject, ClientID: c.ClientID, Scope: c.Scope, JTI: c.JTI, Expiry: idt.Expiry}
	if len(c.Resource) > 0 && string(c.Resource) != "null" { // a string or an array of strings
		var one string
		if json.Unmarshal(c.Resource, &one) == nil {
			out.Resources = []string{one}
		} else if json.Unmarshal(c.Resource, &out.Resources) != nil {
			return bad("resource must be a string or an array of strings")
		}
	}
	// ponytail: several orgs trusting one issuer (a shared IdP such as Google) each link their own subjects; a subject
	// linked in two of them is ambiguous and refused. The ID-JAG's tenant claims could tell them apart.
	var match Connection
	for _, conn := range conns {
		uid, err := s.store.IdentityUser(authz.WithTenant(ctx, conn.OrgID), conn.ID, idt.Subject)
		if errors.Is(err, iam.ErrNotFound) {
			continue
		}
		if err != nil {
			return IDJAG{}, err
		}
		if out.UserID != 0 {
			return bad("the subject is linked in more than one organization")
		}
		out.UserID, out.OrgID, out.ConnectionID, match = uid, conn.OrgID, conn.ID, conn
	}
	if out.UserID == 0 {
		return bad("no member is linked to this subject (they sign in with single sign-on once first)")
	}
	id := Identity{MFA: mfaEvidence(match, "acr", stringList(c.AMR), []string{c.ACR})}
	if applyMFA(match, &id) != nil {
		return bad("the organization requires two-step verification at the identity provider and the ID-JAG does not assert it (amr or acr)")
	}
	out.AAL, out.MFA = id.AAL, id.MFA
	return out, nil
}

// RecordIDJAGSignIn counts an exchanged ID-JAG as its member's single sign-on to the org, as a browser sign-in does
// (user_identities.last_login_at): an org that requires SSO keeps accepting the member's MCP tokens while its IdP keeps
// vouching for them (authz.OrgPolicy.SSOLastLogin). iam.ErrNotFound: no longer a member.
func (s *Service) RecordIDJAGSignIn(ctx context.Context, j IDJAG) error {
	_, _, err := s.store.RecordSSOLogin(authz.WithTenant(ctx, j.OrgID),
		LoginWrite{ConnectionID: j.ConnectionID, OrgID: j.OrgID, Subject: j.Subject, UserID: j.UserID})
	return err
}

func decodeSegment(seg string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
