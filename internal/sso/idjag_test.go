package sso

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const idjagAudience = "https://adnek.example"

// idjag signs an ID-JAG of the fake IdP (key nil = its own key), with claims overriding the defaults (nil deletes one).
func (f *fakeIdP) idjag(typ string, key *rsa.PrivateKey, claims map[string]any) string {
	now := time.Now()
	c := map[string]any{"iss": f.srv.URL, "sub": "sub-1", "aud": idjagAudience, "client_id": "https://client.example/meta.json",
		"jti": "j-1", "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "resource": idjagAudience + "/mcp",
		"scope": "stats:read visits:read"}
	for k, v := range claims {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	in := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": typ}) + "." + enc(c)
	sum := sha256.Sum256([]byte(in))
	if key == nil {
		key = f.key
	}
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestVerifyIDJAG(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.store.identities["sub-1"] = 7
	h.store.conn.IDJAG = true

	j, err := h.svc.VerifyIDJAG(ctx, h.idp.idjag(IDJAGType, nil, nil), idjagAudience)
	if err != nil {
		t.Fatal(err)
	}
	if j.UserID != 7 || j.OrgID != 1 || j.ConnectionID != h.store.conn.ID || j.ClientID != "https://client.example/meta.json" ||
		j.Scope != "stats:read visits:read" || len(j.Resources) != 1 || j.Resources[0] != idjagAudience+"/mcp" || j.JTI != "j-1" {
		t.Fatalf("id-jag = %+v", j)
	}
	j, err = h.svc.VerifyIDJAG(ctx, h.idp.idjag(IDJAGType, nil, map[string]any{"resource": []string{"a", "b"}, "scope": nil}), idjagAudience)
	if err != nil || len(j.Resources) != 2 || j.Scope != "" {
		t.Fatalf("resource list: %+v, %v", j, err)
	}

	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for name, raw := range map[string]string{
		"typ":              h.idp.idjag("JWT", nil, nil),
		"wrong issuer":     h.idp.idjag(IDJAGType, nil, map[string]any{"iss": "https://evil.example"}),
		"wrong audience":   h.idp.idjag(IDJAGType, nil, map[string]any{"aud": "https://other.example"}),
		"wrong signature":  h.idp.idjag(IDJAGType, other, nil),
		"unknown subject":  h.idp.idjag(IDJAGType, nil, map[string]any{"sub": "nobody"}),
		"expired":          h.idp.idjag(IDJAGType, nil, map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}),
		"exp too far":      h.idp.idjag(IDJAGType, nil, map[string]any{"exp": time.Now().Add(2 * time.Hour).Unix()}),
		"future iat":       h.idp.idjag(IDJAGType, nil, map[string]any{"iat": time.Now().Add(10 * time.Minute).Unix()}),
		"without jti":      h.idp.idjag(IDJAGType, nil, map[string]any{"jti": nil}),
		"without client":   h.idp.idjag(IDJAGType, nil, map[string]any{"client_id": nil}),
		"bad resource":     h.idp.idjag(IDJAGType, nil, map[string]any{"resource": 42}),
		"not a JWT":        "abc.def",
		"unsigned garbage": "e30.e30.e30",
	} {
		if _, err := h.svc.VerifyIDJAG(ctx, raw, idjagAudience); !errors.Is(err, ErrIDJAG) {
			t.Errorf("%s: err = %v, want ErrIDJAG", name, err)
		}
	}

	// The org's setting: off, the issuer is trusted by nobody.
	h.store.conn.IDJAG = false
	if _, err := h.svc.VerifyIDJAG(ctx, h.idp.idjag(IDJAGType, nil, nil), idjagAudience); !errors.Is(err, ErrIDJAG) {
		t.Fatalf("disabled: err = %v", err)
	}
	// A disabled connection does not count either.
	h.store.conn.IDJAG, h.store.conn.Enabled = true, false
	if _, err := h.svc.VerifyIDJAG(ctx, h.idp.idjag(IDJAGType, nil, nil), idjagAudience); !errors.Is(err, ErrIDJAG) {
		t.Fatalf("connection off: err = %v", err)
	}
}

// TestIDJAGTwoStep: the ID-JAG's amr / acr count as two-step verification under the connection's trust setting, as a
// browser sign-in's do; require refuses an ID-JAG without them.
func TestIDJAGTwoStep(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.store.identities["sub-1"] = 7
	h.store.conn.IDJAG = true
	for name, c := range map[string]struct {
		trust  string
		claims map[string]any
		aal    uint8
		mfa    string
		refuse bool
	}{
		"evidence, none":     {MFAEvidence, nil, 1, "", false},
		"evidence, amr list": {MFAEvidence, map[string]any{"amr": []string{"pwd", "otp"}}, 2, "amr:otp", false},
		"evidence, acr":      {MFAEvidence, map[string]any{"acr": "https://refeds.org/profile/mfa"}, 2, "acr:https://refeds.org/profile/mfa", false},
		"trust":              {MFATrust, nil, 2, "", false},
		"require, none":      {MFARequire, map[string]any{"amr": "pwd"}, 0, "", true},
		"require, amr":       {MFARequire, map[string]any{"amr": "mfa"}, 2, "amr:mfa", false},
	} {
		h.store.conn.MFATrust = c.trust
		j, err := h.svc.VerifyIDJAG(ctx, h.idp.idjag(IDJAGType, nil, c.claims), idjagAudience)
		if c.refuse {
			if !errors.Is(err, ErrIDJAG) {
				t.Errorf("%s: err = %v, want ErrIDJAG", name, err)
			}
			continue
		}
		if err != nil || j.AAL != c.aal || j.MFA != c.mfa {
			t.Errorf("%s: aal %d mfa %q, %v; want %d %q", name, j.AAL, j.MFA, err, c.aal, c.mfa)
		}
	}

	// An exchanged ID-JAG is an SSO sign-in of its member.
	h.store.identities = map[string]int64{}
	if err := h.svc.RecordIDJAGSignIn(ctx, IDJAG{OrgID: 1, ConnectionID: h.store.conn.ID, Subject: "sub-9", UserID: 9}); err != nil ||
		h.store.identities["sub-9"] != 9 {
		t.Fatalf("record sign-in: %v %v", err, h.store.identities)
	}
}

func TestSaveIDJAGNeedsOIDC(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	s, err := h.svc.Save(ctx, 1, 1, Input{Issuer: h.idp.srv.URL, ClientID: "adnek", JITEnabled: true, Enabled: true, IDJAG: true})
	if err != nil || !s.Connection.IDJAG {
		t.Fatalf("save oidc with id-jag: %+v, %v", s.Connection, err)
	}
	if _, err := h.svc.Save(ctx, 1, 1, Input{Type: TypeSAML, SAMLMetadataXML: "<x/>", IDJAG: true}); err == nil || !strings.Contains(err.Error(), "OIDC") {
		t.Fatal("SAML with ID-JAG was accepted")
	}
}
