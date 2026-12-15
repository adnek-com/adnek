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
