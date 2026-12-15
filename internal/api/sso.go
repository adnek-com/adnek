package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sso"
)

// Single sign-on per organization: the OIDC or SAML connection, verified domains, the "SSO required"
// policy and how far the IdP is trusted for two-step verification. Reading needs members:manage; every change is
// security:manage (Owner, session, step-up). The browser flow itself (start, callback, SAML ACS and SP metadata) is
// plain redirects in internal/sso.

// SSORoleMap maps an IdP group to an org role.
type SSORoleMap struct {
	Group string `json:"group" minLength:"1" maxLength:"256" doc:"A value of the groups claim or attribute (group name or object id)"`
	Role  string `json:"role" enum:"admin,analyst,viewer,member,billing" doc:"Never owner"`
}

// SSOConnectionBody is the stored connection; the client secret is never returned.
type SSOConnectionBody struct {
	Type            string       `json:"type" enum:"oidc,saml"`
	Issuer          string       `json:"issuer" doc:"OIDC issuer URL; SAML: the IdP's entityID from its metadata"`
	ClientID        string       `json:"client_id" doc:"OIDC only"`
	ClientSecretSet bool         `json:"client_secret_set"`
	AllowedDomains  []string     `json:"allowed_domains" nullable:"false" doc:"Empty = every verified domain of the org"`
	JITEnabled      bool         `json:"jit_enabled" doc:"Create accounts and memberships on first sign-in (verified domains only)"`
	DefaultRole     string       `json:"default_role" enum:"admin,analyst,viewer,member,billing"`
	GroupsClaim     string       `json:"groups_claim" doc:"OIDC claim or SAML attribute that lists the groups"`
	RoleMapping     []SSORoleMap `json:"role_mapping" nullable:"false" doc:"With mappings the role follows the IdP on every sign-in (owners excepted); no match = default_role"`
	Enabled         bool         `json:"enabled"`
	UpdatedAt       time.Time    `json:"updated_at"`

	SAMLMetadataURL string     `json:"saml_metadata_url" doc:"SAML: where the IdP metadata is fetched from (refreshed daily); empty = uploaded"`
	SAMLMetadataAt  *time.Time `json:"saml_metadata_at" doc:"SAML: when the metadata was last fetched or uploaded"`
	SAMLSSOURL      string     `json:"saml_sso_url" doc:"SAML: the IdP's HTTP-Redirect sign-in endpoint (from the metadata)"`
	SAMLCerts       int        `json:"saml_signing_certs" doc:"SAML: signing certificates in the metadata"`
	SAMLCertExpires *time.Time `json:"saml_cert_expires" doc:"SAML: when the first of them expires"`
	EmailAttribute  string     `json:"email_attribute" doc:"SAML: attribute with the email address; empty = the usual names"`
	SignRequests    bool       `json:"sign_requests" doc:"SAML: AuthnRequests are signed (the certificate is in the SP metadata)"`
	MFATrust        string     `json:"mfa_trust" enum:"evidence,trust,require" doc:"evidence: a sign-in counts as two-step when the IdP says so (amr/acr, AuthnContextClassRef); trust: every sign-in counts (the IdP enforces two-step verification); require: sign-ins without that evidence are rejected"`
	MFAValues       []string   `json:"mfa_values" nullable:"false" doc:"Extra acr / AuthnContextClassRef values that count as two-step evidence"`
	IDJAGEnabled    bool       `json:"id_jag_enabled" doc:"OIDC: the identity provider may issue identity assertion grants (ID-JAG) for members, exchanged at /oauth/token for MCP access without a consent screen"`
}

// OrgDomain is an email domain the org claims.
type OrgDomain struct {
	Domain      string     `json:"domain"`
	Verified    bool       `json:"verified"`
	VerifiedAt  *time.Time `json:"verified_at"`
	RecordName  string     `json:"record_name" doc:"DNS TXT record to create"`
	RecordValue string     `json:"record_value"`
}

// SSOSettings is the org's single sign-on configuration.
type SSOSettings struct {
	CallbackURL   string             `json:"callback_url" doc:"OIDC redirect URI to register at the identity provider"`
	SAMLEntityID  string             `json:"saml_entity_id" doc:"SAML SP entityID (also the SP metadata URL)"`
	SAMLACSURL    string             `json:"saml_acs_url" doc:"SAML assertion consumer service URL (HTTP-POST)"`
	Connection    *SSOConnectionBody `json:"connection" doc:"null = not configured"`
	Required      bool               `json:"required" doc:"Members with an email in a verified domain must sign in with SSO (owners excepted)"`
	Domains       []OrgDomain        `json:"domains" nullable:"false"`
	IDJAGAudience string             `json:"id_jag_audience" doc:"The audience (adnek's issuer identifier) to configure at the identity provider for ID-JAGs"`
}

// Request and response bodies.
type (
	SSOSettingsOutput struct{ Body SSOSettings }
	SSOInput          struct {
		OrgID uint32 `path:"org_id" doc:"Organization id"`
		Body  struct {
			Type            string       `json:"type,omitempty" enum:"oidc,saml" doc:"Default oidc"`
			Issuer          string       `json:"issuer,omitempty" maxLength:"512" doc:"OIDC issuer URL; /.well-known/openid-configuration is read from it"`
			ClientID        string       `json:"client_id,omitempty" maxLength:"255" doc:"OIDC"`
			ClientSecret    string       `json:"client_secret,omitempty" maxLength:"4096" doc:"OIDC: required the first time; empty keeps the stored secret"`
			SAMLMetadataURL string       `json:"saml_metadata_url,omitempty" maxLength:"1024" doc:"SAML: IdP metadata URL (fetched through the egress guard, refreshed daily)"`
			SAMLMetadataXML string       `json:"saml_metadata_xml,omitempty" maxLength:"1048576" doc:"SAML: uploaded IdP metadata; with neither, the stored metadata stays"`
			EmailAttribute  string       `json:"email_attribute,omitempty" maxLength:"256" doc:"SAML: attribute with the email address; empty = the usual names"`
			SignRequests    bool         `json:"sign_requests,omitempty" doc:"SAML: sign AuthnRequests (a key pair is created the first time)"`
			AllowedDomains  []string     `json:"allowed_domains,omitempty" maxItems:"50"`
			JITEnabled      bool         `json:"jit_enabled"`
			DefaultRole     string       `json:"default_role" enum:"admin,analyst,viewer,member,billing"`
			GroupsClaim     string       `json:"groups_claim,omitempty" maxLength:"200" doc:"Default groups"`
			RoleMapping     []SSORoleMap `json:"role_mapping,omitempty" maxItems:"100"`
			Enabled         bool         `json:"enabled"`
			Required        bool         `json:"required" doc:"Needs enabled, a verified domain and an owner with a password or passkey"`
			MFATrust        string       `json:"mfa_trust,omitempty" enum:"evidence,trust,require" doc:"Default evidence"`
			MFAValues       []string     `json:"mfa_values,omitempty" maxItems:"20"`
			IDJAGEnabled    bool         `json:"id_jag_enabled,omitempty" doc:"OIDC: accept identity assertion grants (ID-JAG, Enterprise-Managed Authorization) from the identity provider"`
		}
	}
	SSOTestInput struct {
		OrgID uint32 `path:"org_id" doc:"Organization id"`
		Body  struct {
			Type            string `json:"type,omitempty" enum:"oidc,saml" doc:"Default oidc"`
			Issuer          string `json:"issuer,omitempty" maxLength:"512" doc:"OIDC"`
			SAMLMetadataURL string `json:"saml_metadata_url,omitempty" maxLength:"1024" doc:"SAML: test this metadata URL …"`
			SAMLMetadataXML string `json:"saml_metadata_xml,omitempty" maxLength:"1048576" doc:"SAML: … or this metadata"`
		}
	}
	SSOTestOutput struct {
		Body struct {
			OK                    bool       `json:"ok"`
			Issuer                string     `json:"issuer" doc:"OIDC issuer; SAML: the IdP entityID"`
			AuthorizationEndpoint string     `json:"authorization_endpoint,omitempty" doc:"OIDC; SAML: the HTTP-Redirect sign-in endpoint"`
			TokenEndpoint         string     `json:"token_endpoint,omitempty"`
			Keys                  int        `json:"keys" doc:"Signing keys at jwks_uri; SAML: signing certificates in the metadata"`
			CertExpires           *time.Time `json:"cert_expires,omitempty" doc:"SAML: when the first signing certificate expires"`
			GroupsScope           bool       `json:"groups_scope" doc:"The IdP offers a groups scope (requested when groups map to roles)"`
			Error                 string     `json:"error,omitempty"`
		}
	}
	DomainInput struct {
		OrgID uint32 `path:"org_id" doc:"Organization id"`
		Body  struct {
			Domain string `json:"domain" minLength:"3" maxLength:"253" doc:"e.g. example.com"`
		}
	}
	DomainPathInput struct {
		OrgID  uint32 `path:"org_id" doc:"Organization id"`
		Domain string `path:"domain" maxLength:"253"`
	}
	DomainOutput struct{ Body OrgDomain }
)

func orgDomain(d sso.Domain) OrgDomain {
	name, value := sso.TXTRecord(d)
	return OrgDomain{Domain: d.Domain, Verified: d.VerifiedAt != nil, VerifiedAt: d.VerifiedAt, RecordName: name, RecordValue: value}
}

func (h *handlers) ssoSettings(orgID uint32, s sso.Settings) SSOSettings {
	out := SSOSettings{CallbackURL: h.o.SSO.CallbackURL(), SAMLEntityID: h.o.SSO.SAMLEntityID(orgID), SAMLACSURL: h.o.SSO.SAMLACSURL(orgID),
		Required: s.Required, Domains: []OrgDomain{}, IDJAGAudience: strings.TrimRight(h.o.BaseURL, "/")}
	for _, d := range s.Domains {
		out.Domains = append(out.Domains, orgDomain(d))
	}
	if c := s.Connection; c != nil {
		b := &SSOConnectionBody{Issuer: c.Issuer, ClientID: c.ClientID, ClientSecretSet: len(c.SecretEnc) > 0,
			AllowedDomains: c.AllowedDomains, JITEnabled: c.JITEnabled, DefaultRole: string(c.DefaultRole), GroupsClaim: c.GroupsClaim,
			RoleMapping: []SSORoleMap{}, Enabled: c.Enabled, UpdatedAt: c.UpdatedAt, Type: c.Type, SAMLMetadataURL: c.SAMLMetadataURL,
			SAMLMetadataAt: c.SAMLMetadataAt, EmailAttribute: c.EmailAttribute, SignRequests: c.SignRequests, MFATrust: c.MFATrust,
			MFAValues: c.MFAValues, IDJAGEnabled: c.IDJAG}
		if s.IdP != nil {
			b.SAMLSSOURL, b.SAMLCerts, b.SAMLCertExpires = s.IdP.SSOURL, s.IdP.Certs, &s.IdP.CertExpires
		}
		for _, m := range c.RoleMapping {
			b.RoleMapping = append(b.RoleMapping, SSORoleMap{Group: m.Group, Role: string(m.Role)})
		}
		out.Connection = b
	}
	return out
}

// mfaTrustOf is the two-step trust of a connection ("" = none configured).
func mfaTrustOf(c *sso.Connection) string {
	if c == nil {
		return ""
	}
	return c.MFATrust
}

// needSSO answers 503 when SSO is not wired (no ADNEK_SECRET_KEY).
func (h *handlers) needSSO() error {
	if h.o.SSO == nil {
		return huma.Error503ServiceUnavailable("single sign-on needs ADNEK_SECRET_KEY (client secrets are stored encrypted)")
	}
	return nil
}

// ssoOp authorizes perm on the org and checks that SSO is available.
func (h *handlers) ssoOp(ctx context.Context, perm authz.Permission, orgID uint32) (authz.Principal, error) {
	p, err := h.require(ctx, perm, authz.Org(orgID))
	if err != nil {
		return p, err
	}
	return p, h.needSSO()
}

func domainError(ctx context.Context, err error) error {
	if errors.Is(err, iam.ErrConflict) {
		return problem(http.StatusConflict, "conflict", "this domain is already added, or verified by another organization")
	}
	return iamError(ctx, err)
}

func registerSSO(api huma.API, h *handlers) {
	tags := []string{"sso"}
	manage := string(authz.SecurityManage)

	huma.Register(api, op(huma.Operation{
		OperationID: "getSSO", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/sso",
		Summary: "Get the organization's single sign-on settings", Tags: tags,
		Description: "The OIDC connection (without the client secret), the SSO-required policy, the domains and the callback URL.",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *OrgInput) (*SSOSettingsOutput, error) {
		if _, err := h.ssoOp(ctx, authz.MembersManage, in.OrgID); err != nil {
			return nil, err
		}
		s, err := h.o.SSO.Get(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		return &SSOSettingsOutput{Body: h.ssoSettings(in.OrgID, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateSSO", Method: http.MethodPut, Path: "/api/v1/orgs/{org_id}/sso",
		Summary: "Configure single sign-on", Tags: tags,
		Description: "Owner only, session only, step-up. Creates or replaces the org's OIDC or SAML connection. The OIDC client secret " +
			"and the SAML SP key are stored encrypted and never returned. SAML metadata comes from saml_metadata_url (fetched through " +
			"the egress guard) or saml_metadata_xml. required (members with an email in a verified domain must use SSO; owners stay able to " +
			"sign in with a password or passkey) needs an enabled connection, a verified domain and an owner with a password or passkey.",
	}, manage, true), func(ctx context.Context, in *SSOInput) (*SSOSettingsOutput, error) {
		p, err := h.ssoOp(ctx, authz.SecurityManage, in.OrgID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		si := sso.Input{Type: b.Type, Issuer: b.Issuer, ClientID: b.ClientID, ClientSecret: b.ClientSecret, AllowedDomains: b.AllowedDomains,
			JITEnabled: b.JITEnabled, DefaultRole: authz.OrgRole(b.DefaultRole), GroupsClaim: b.GroupsClaim, Enabled: b.Enabled, Required: b.Required,
			SAMLMetadataURL: b.SAMLMetadataURL, SAMLMetadataXML: b.SAMLMetadataXML, EmailAttribute: b.EmailAttribute,
			SignRequests: b.SignRequests, MFATrust: b.MFATrust, MFAValues: b.MFAValues, IDJAG: b.IDJAGEnabled}
		before, err := h.o.SSO.Get(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		for _, m := range b.RoleMapping {
			si.RoleMapping = append(si.RoleMapping, sso.RoleMap{Group: m.Group, Role: authz.OrgRole(m.Role)})
		}
		s, err := h.o.SSO.Save(ctx, p.UserID, in.OrgID, si)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		c := s.Connection
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "sso.connection_saved", TargetType: "sso_connection", Details: map[string]any{
			"type": c.Type, "issuer": c.Issuer, "client_id": b.ClientID, "secret_changed": b.ClientSecret != "", "enabled": b.Enabled, "required": b.Required,
			"jit_enabled": b.JITEnabled, "default_role": b.DefaultRole, "allowed_domains": b.AllowedDomains, "role_mappings": len(b.RoleMapping),
			"saml_metadata_url": c.SAMLMetadataURL, "metadata_uploaded": b.SAMLMetadataXML != "", "sign_requests": c.SignRequests,
			"mfa_trust": c.MFATrust, "mfa_values": c.MFAValues}})
		// Letting the IdP grant MCP access without a consent screen: its own entry.
		if old := before.Connection != nil && before.Connection.IDJAG; old != c.IDJAG {
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "sso.id_jag_changed", TargetType: "sso_connection",
				Details: map[string]any{"from": old, "to": c.IDJAG, "issuer": c.Issuer}})
		}
		// Trusting the IdP for two-step verification changes who passes the org's MFA requirement: its own entry.
		if old := mfaTrustOf(before.Connection); old != c.MFATrust {
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "sso.mfa_trust_changed", TargetType: "sso_connection",
				Details: map[string]any{"from": old, "to": c.MFATrust}})
		}
		return &SSOSettingsOutput{Body: h.ssoSettings(in.OrgID, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteSSO", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/sso", DefaultStatus: http.StatusNoContent,
		Summary: "Remove single sign-on", Tags: tags,
		Description: "Owner only, session only, step-up. Turns SSO-required off; linked identities are removed, users and memberships stay.",
	}, manage, true), func(ctx context.Context, in *OrgInput) (*struct{}, error) {
		if _, err := h.ssoOp(ctx, authz.SecurityManage, in.OrgID); err != nil {
			return nil, err
		}
		if err := h.o.SSO.Delete(ctx, in.OrgID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "sso.connection_deleted", TargetType: "sso_connection"})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "testSSO", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/sso/test",
		Summary: "Test an identity provider's discovery or metadata", Tags: tags,
		Description: "Owner only, session only, step-up. OIDC: reads the issuer's /.well-known/openid-configuration and its signing keys; " +
			"SAML: reads the metadata (URL or upload): entityID, sign-in endpoint, signing certificates (nothing is saved). Client id and secret are checked by a test sign-in: GET /api/v1/auth/sso/start?test=1&org={org_id}.",
	}, manage, true), func(ctx context.Context, in *SSOTestInput) (*SSOTestOutput, error) {
		if _, err := h.ssoOp(ctx, authz.SecurityManage, in.OrgID); err != nil {
			return nil, err
		}
		out := &SSOTestOutput{}
		b := &out.Body
		var (
			r   sso.TestResult
			err error
		)
		if in.Body.Type == sso.TypeSAML {
			info, err := h.o.SSO.TestSAML(ctx, in.Body.SAMLMetadataURL, in.Body.SAMLMetadataXML)
			r = sso.TestResult{OK: err == nil, Issuer: info.EntityID, AuthorizationEndpoint: info.SSOURL, Keys: info.Certs}
			if err != nil {
				r.Error = strings.TrimPrefix(err.Error(), iam.ErrInvalidInput.Error()+": ")
			} else {
				b.CertExpires = &info.CertExpires
			}
		} else if r, err = h.o.SSO.Test(ctx, in.Body.Issuer); err != nil {
			return nil, iamError(ctx, err)
		}
		b.OK, b.Issuer, b.AuthorizationEndpoint, b.TokenEndpoint, b.Keys, b.GroupsScope, b.Error =
			r.OK, r.Issuer, r.AuthorizationEndpoint, r.TokenEndpoint, r.Keys, r.GroupsScope, r.Error
		e := audit.Event{OrgID: in.OrgID, Action: "sso.connection_tested", TargetType: "sso_connection", Details: map[string]any{"issuer": r.Issuer}}
		if !r.OK {
			e.Outcome, e.Details["error"] = audit.Failure, r.Error
		}
		h.audit(ctx, e)
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "addOrgDomain", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/domains", DefaultStatus: http.StatusCreated,
		Summary: "Add an email domain", Tags: tags,
		Description: "Owner only, session only, step-up. The domain stays unverified until its DNS TXT record (record_name = record_value) " +
			"is found by verifyOrgDomain. Only verified domains enable sign-up by SSO (JIT), account linking and SSO-required.",
	}, manage, true), func(ctx context.Context, in *DomainInput) (*DomainOutput, error) {
		if _, err := h.ssoOp(ctx, authz.SecurityManage, in.OrgID); err != nil {
			return nil, err
		}
		d, err := h.o.SSO.AddDomain(ctx, in.OrgID, in.Body.Domain)
		if err != nil {
			return nil, domainError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "domain.added", TargetType: "domain", TargetID: d.Domain})
		return &DomainOutput{Body: orgDomain(d)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "verifyOrgDomain", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/domains/{domain}/verify",
		Summary: "Verify an email domain by its DNS TXT record", Tags: tags,
		Description: "Owner only, session only, step-up. 422 with the expected record while it is not found.",
	}, manage, true), func(ctx context.Context, in *DomainPathInput) (*DomainOutput, error) {
		if _, err := h.ssoOp(ctx, authz.SecurityManage, in.OrgID); err != nil {
			return nil, err
		}
		d, err := h.o.SSO.VerifyDomain(ctx, in.OrgID, in.Domain)
		if err != nil {
			if !errors.Is(err, iam.ErrNotFound) {
				h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "domain.verified", Outcome: audit.Failure, TargetType: "domain", TargetID: in.Domain})
			}
			return nil, domainError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "domain.verified", TargetType: "domain", TargetID: d.Domain})
		return &DomainOutput{Body: orgDomain(d)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteOrgDomain", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/domains/{domain}", DefaultStatus: http.StatusNoContent,
		Summary: "Remove an email domain", Tags: tags,
		Description: "Owner only, session only, step-up. The last verified domain cannot be removed while SSO is required.",
	}, manage, true), func(ctx context.Context, in *DomainPathInput) (*struct{}, error) {
		if _, err := h.ssoOp(ctx, authz.SecurityManage, in.OrgID); err != nil {
			return nil, err
		}
		if err := h.o.SSO.DeleteDomain(ctx, in.OrgID, in.Domain); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "domain.removed", TargetType: "domain", TargetID: in.Domain})
		return nil, nil
	})
}
