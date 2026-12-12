//go:build integration

package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sso"
)

// TestSSOStore covers migration 00030: connections, the verified-domain uniqueness, identity linking with JIT and
// group roles, the per-user SSO policy UserGrants loads (owners exempt) and the session's SSO org.
func TestSSOStore(t *testing.T) {
	ctx, _, db := setup(t)
	orgA, err := db.CreateOrg(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	orgB, _ := db.CreateOrg(ctx, "B")
	owner, err := db.CreateUser(ctx, iam.User{Email: "owner@corp.example", Status: "active", Locale: "en", PasswordHash: "$argon2id$x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddMembership(ctx, orgA.ID, owner.ID, authz.Membership{Role: authz.RoleOwner}, 0); err != nil {
		t.Fatal(err)
	}
	if n, err := db.BreakGlassOwners(ctx, orgA.ID); err != nil || n != 1 {
		t.Fatalf("break-glass owners = %d %v", n, err)
	}

	c, err := db.SaveSSOConnection(ctx, sso.Connection{OrgID: orgA.ID, Issuer: "https://idp.example", ClientID: "adnek", SecretEnc: []byte{1},
		AllowedDomains: []string{"corp.example"}, JITEnabled: true, DefaultRole: authz.RoleViewer, GroupsClaim: "groups",
		RoleMapping: []sso.RoleMap{{Group: "admins", Role: authz.RoleAdmin}}, Enabled: true}, false, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.SSOConnection(ctx, orgA.ID)
	if err != nil || got.ID != c.ID || len(got.RoleMapping) != 1 || got.RoleMapping[0].Role != authz.RoleAdmin || !got.Enabled {
		t.Fatalf("connection = %+v %v", got, err)
	}
	if _, err := db.SSOConnection(ctx, orgB.ID); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("org B connection: %v", err)
	}

	// Both orgs may claim a domain; only one can verify it.
	for _, o := range []uint32{orgA.ID, orgB.ID} {
		if _, err := db.AddOrgDomain(ctx, o, "corp.example", "tok"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.VerifyOrgDomain(ctx, orgA.ID, "corp.example"); err != nil {
		t.Fatal(err)
	}
	if err := db.VerifyOrgDomain(ctx, orgB.ID, "corp.example"); !errors.Is(err, iam.ErrConflict) {
		t.Errorf("second verification: %v, want conflict", err)
	}
	if o, err := db.VerifiedDomainOrg(ctx, "corp.example"); err != nil || o != orgA.ID {
		t.Errorf("verified domain org = %d %v", o, err)
	}

	// JIT join, then a group mapping change; owners are never changed.
	ana, _ := db.CreateUser(ctx, iam.User{Email: "ana@corp.example", Status: "active", Locale: "en"})
	role, joined, err := db.RecordSSOLogin(ctx, sso.LoginWrite{ConnectionID: c.ID, OrgID: orgA.ID, Subject: "s-ana", UserID: ana.ID, JoinRole: authz.RoleViewer})
	if err != nil || !joined || role != authz.RoleViewer {
		t.Fatalf("JIT = %s %v %v", role, joined, err)
	}
	if role, joined, _ = db.RecordSSOLogin(ctx, sso.LoginWrite{ConnectionID: c.ID, OrgID: orgA.ID, Subject: "s-ana", UserID: ana.ID, SetRole: authz.RoleAdmin}); joined || role != authz.RoleAdmin {
		t.Errorf("mapped = %s %v", role, joined)
	}
	if role, _, _ = db.RecordSSOLogin(ctx, sso.LoginWrite{ConnectionID: c.ID, OrgID: orgA.ID, Subject: "s-owner", UserID: owner.ID, SetRole: authz.RoleViewer}); role != authz.RoleOwner {
		t.Errorf("owner became %s", role)
	}
	if uid, err := db.IdentityUser(ctx, c.ID, "s-ana"); err != nil || uid != ana.ID {
		t.Errorf("identity = %d %v", uid, err)
	}

	// SSO required reaches ana's grants (domain verified, not an owner), not the owner's.
	if _, pols, _ := db.UserGrants(ctx, ana.ID); pols[orgA.ID].SSORequired {
		t.Error("not enforced yet")
	}
	if _, err := db.SaveSSOConnection(ctx, got, true, owner.ID); err != nil {
		t.Fatal(err)
	}
	_, pols, err := db.UserGrants(ctx, ana.ID)
	if p := pols[orgA.ID]; err != nil || !p.SSORequired || p.SSOTokenReauthDays != 7 || time.Since(p.SSOLastLogin) > time.Minute {
		t.Errorf("ana policy = %+v %v", p, err)
	}
	if _, pols, _ := db.UserGrants(ctx, owner.ID); pols[orgA.ID].SSORequired {
		t.Error("owners are break-glass")
	}

	// A session remembers its connection and the connection's org.
	s, err := db.CreateSession(ctx, iam.Session{TokenHash: []byte("h-sso"), UserID: ana.ID, AuthMethod: "sso", AAL: 1,
		AuthTime: time.Now(), ExpiresAt: time.Now().Add(time.Hour), SSOConnectionID: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.SessionByHash(ctx, s.TokenHash); err != nil || got.SSOConnectionID != c.ID || got.SSOOrgID != orgA.ID {
		t.Errorf("session = %+v %v", got, err)
	}

	// Deleting the connection turns enforcement off and unlinks the session.
	if err := db.DeleteSSOConnection(ctx, orgA.ID); err != nil {
		t.Fatal(err)
	}
	if on, _ := db.SSOEnforced(ctx, orgA.ID); on {
		t.Error("still enforced")
	}
	if got, _ := db.SessionByHash(ctx, s.TokenHash); got.SSOOrgID != 0 {
		t.Errorf("session after delete = %+v", got)
	}
	if err := db.DeleteOrgDomain(ctx, orgB.ID, "corp.example"); err != nil {
		t.Error(err)
	}
}

// TestSAMLStore covers migrations 00036 and 00037: a SAML connection (no client ID), the assertion replay table,
// two-step trust and the session's IdP evidence.
func TestSAMLStore(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "S")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := db.CreateUser(ctx, iam.User{Email: "sam@corp.example", Status: "active", Locale: "en"})
	now := time.Now().UTC().Truncate(time.Second)
	c, err := db.SaveSSOConnection(ctx, sso.Connection{OrgID: org.ID, Type: sso.TypeSAML, Issuer: "https://idp.example/saml",
		SAMLMetadata: "<md/>", SAMLMetadataURL: "https://idp.example/md", SAMLMetadataAt: &now, EmailAttribute: "mail",
		SignRequests: true, SPKeyEnc: []byte{1}, SPCert: []byte{2}, DefaultRole: authz.RoleViewer, GroupsClaim: "groups",
		MFATrust: sso.MFARequire, MFAValues: []string{"urn:corp:mfa"}}, false, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.SSOConnectionByID(ctx, c.ID)
	if err != nil || got.Type != sso.TypeSAML || got.ClientID != "" || got.SAMLMetadata != "<md/>" || got.EmailAttribute != "mail" ||
		!got.SignRequests || got.MFATrust != sso.MFARequire || len(got.MFAValues) != 1 || got.SAMLMetadataAt == nil {
		t.Fatalf("saml connection = %+v %v", got, err)
	}
	if err := db.UpdateSAMLMetadata(ctx, c.ID, "<md2/>"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.SSOConnection(ctx, org.ID); got.SAMLMetadata != "<md2/>" {
		t.Errorf("metadata after refresh = %q", got.SAMLMetadata)
	}
	// A SAML connection needs metadata (CHECK).
	got.SAMLMetadata = ""
	if _, err := db.SaveSSOConnection(ctx, got, false, u.ID); err == nil {
		t.Error("SAML connection without metadata saved")
	}

	// Replay: an assertion ID is accepted once per connection.
	exp := time.Now().Add(5 * time.Minute)
	for i, want := range []bool{true, false} {
		if ok, err := db.ConsumeSAMLAssertion(ctx, c.ID, "id-1", exp); err != nil || ok != want {
			t.Errorf("consume #%d = %v %v", i, ok, err)
		}
	}
	if ok, _ := db.ConsumeSAMLAssertion(ctx, c.ID, "id-2", exp); !ok {
		t.Error("another assertion refused")
	}

	s, err := db.CreateSession(ctx, iam.Session{TokenHash: []byte("h-saml"), UserID: u.ID, AuthMethod: "sso", AAL: 2,
		AuthTime: time.Now(), ExpiresAt: time.Now().Add(time.Hour), SSOConnectionID: c.ID, IDPMFA: "authn_context:urn:corp:mfa"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.SessionByHash(ctx, s.TokenHash); err != nil || got.IDPMFA != "authn_context:urn:corp:mfa" || got.SSOOrgID != org.ID {
		t.Errorf("session = %+v %v", got, err)
	}
	if list, err := db.ListSessions(ctx, u.ID); err != nil || len(list) != 1 || list[0].IDPMFA == "" {
		t.Errorf("sessions = %+v %v", list, err)
	}
}
