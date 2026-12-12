package sso

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// fakeSAMLIdP signs real assertions with a key generated per test; its metadata names the certificate.
type fakeSAMLIdP struct {
	key      *rsa.PrivateKey
	cert     *x509.Certificate
	entityID string
	ssoURL   string
}

func newCert(t testing.TB, key *rsa.PrivateKey) *x509.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake idp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

func newFakeSAMLIdP(t testing.TB) *fakeSAMLIdP {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSAMLIdP{key: k, cert: newCert(t, k), entityID: "https://idp.example/saml", ssoURL: "https://idp.example/sso"}
}

func (f *fakeSAMLIdP) metadata() string {
	return `<?xml version="1.0"?>
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" xmlns:ds="http://www.w3.org/2000/09/xmldsig#" entityID="` + f.entityID + `">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol" WantAuthnRequestsSigned="false">
    <md:KeyDescriptor use="signing"><ds:KeyInfo><ds:X509Data><ds:X509Certificate>` +
		base64.StdEncoding.EncodeToString(f.cert.Raw) + `</ds:X509Certificate></ds:X509Data></ds:KeyInfo></md:KeyDescriptor>
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="` + f.ssoURL + `"/>
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="` + f.ssoURL + `"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>`
}

// respOpts shape one response of the fake IdP.
type respOpts struct {
	assertion      func(*saml.Assertion) // change the assertion before signing
	response       func(*saml.Response)  // change the response before signing
	unsignedAssert bool
	signResponse   bool
	sha1           bool
	signer         *rsa.PrivateKey      // nil = the IdP's key
	after          func(*etree.Element) // change the signed document (wrapping, tampering)
}

func (f *fakeSAMLIdP) sign(t testing.TB, el *etree.Element, o respOpts) *etree.Element {
	t.Helper()
	key := f.key
	if o.signer != nil {
		key = o.signer
	}
	ctx, err := dsig.NewSigningContext(key, [][]byte{f.cert.Raw})
	if err != nil {
		t.Fatal(err)
	}
	ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	if o.sha1 {
		if err := ctx.SetSignatureMethod(dsig.RSASHA1SignatureMethod); err != nil {
			t.Fatal(err)
		}
	}
	signed, err := ctx.SignEnveloped(el)
	if err != nil {
		t.Fatal(err)
	}
	return signed.Child[len(signed.Child)-1].(*etree.Element)
}

func newID() string { return "id-" + randomString()[:20] }

// assertion is a valid login assertion for the request.
func (f *fakeSAMLIdP) assertion(svc *Service, requestID string) *saml.Assertion {
	now := time.Now()
	attr := func(name string, vals ...string) saml.Attribute {
		a := saml.Attribute{Name: name, NameFormat: "urn:oasis:names:tc:SAML:2.0:attrname-format:uri"}
		for _, v := range vals {
			a.Values = append(a.Values, saml.AttributeValue{Type: "xs:string", Value: v})
		}
		return a
	}
	return &saml.Assertion{ID: newID(), IssueInstant: now, Version: "2.0", Issuer: saml.Issuer{Value: f.entityID},
		Subject: &saml.Subject{NameID: &saml.NameID{Format: string(saml.PersistentNameIDFormat), Value: "nameid-ada"},
			SubjectConfirmations: []saml.SubjectConfirmation{{Method: "urn:oasis:names:tc:SAML:2.0:cm:bearer",
				SubjectConfirmationData: &saml.SubjectConfirmationData{InResponseTo: requestID, NotOnOrAfter: now.Add(5 * time.Minute),
					Recipient: svc.SAMLACSURL(1)}}}},
		Conditions: &saml.Conditions{NotBefore: now.Add(-30 * time.Second), NotOnOrAfter: now.Add(5 * time.Minute),
			AudienceRestrictions: []saml.AudienceRestriction{{Audience: saml.Audience{Value: svc.SAMLEntityID(1)}}}},
		AuthnStatements: []saml.AuthnStatement{{AuthnInstant: now, SessionIndex: "s1", AuthnContext: saml.AuthnContext{
			AuthnContextClassRef: &saml.AuthnContextClassRef{Value: "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport"}}}},
		AttributeStatements: []saml.AttributeStatement{{Attributes: []saml.Attribute{
			attr("http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", "Ada@Corp.example"),
			attr("http://schemas.microsoft.com/identity/claims/displayname", "Ada"),
			attr("groups", "analysts", "staff"),
		}}},
	}
}

// response builds a SAMLResponse (XML) answering requestID.
func (f *fakeSAMLIdP) response(t testing.TB, svc *Service, requestID string, o respOpts) []byte {
	t.Helper()
	a := f.assertion(svc, requestID)
	if o.assertion != nil {
		o.assertion(a)
	}
	if !o.unsignedAssert {
		a.Signature = f.sign(t, a.Element(), o)
	}
	r := &saml.Response{ID: newID(), InResponseTo: requestID, Version: "2.0", IssueInstant: time.Now(), Destination: svc.SAMLACSURL(1),
		Issuer: &saml.Issuer{Value: f.entityID}, Status: saml.Status{StatusCode: saml.StatusCode{Value: saml.StatusSuccess}}, Assertion: a}
	if o.response != nil {
		o.response(r)
	}
	if o.signResponse {
		r.Signature = f.sign(t, r.Element(), o)
	}
	el := r.Element()
	if o.after != nil {
		o.after(el)
	}
	doc := etree.NewDocument()
	doc.SetRoot(el)
	b, err := doc.WriteToBytes()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newSAMLHarness(t *testing.T, mut func(*Input)) (*harness, *fakeSAMLIdP) {
	t.Helper()
	h := newHarness(t)
	f := newFakeSAMLIdP(t)
	in := Input{Type: TypeSAML, SAMLMetadataXML: f.metadata(), JITEnabled: true, DefaultRole: authz.RoleViewer, Enabled: true}
	if mut != nil {
		mut(&in)
	}
	if _, err := h.svc.Save(context.Background(), 1, 1, in); err != nil {
		t.Fatal(err)
	}
	return h, f
}

// samlStart runs the start endpoint and reads the AuthnRequest as the IdP would.
func (h *harness) samlStart(t *testing.T, path string, cookies ...*http.Cookie) (saml.AuthnRequest, url.Values, *http.Cookie) {
	t.Helper()
	res := h.get(path, cookies...)
	st := cookie(res, samlCookie)
	loc, err := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusFound || st == nil || err != nil || !strings.HasPrefix(loc.String(), "https://idp.example/sso?") {
		t.Fatalf("start = %d %v", res.StatusCode, res.Header)
	}
	if st.SameSite != http.SameSiteNoneMode || !st.Secure || !st.HttpOnly {
		t.Errorf("state cookie %+v", st)
	}
	raw, err := base64.StdEncoding.DecodeString(loc.Query().Get("SAMLRequest"))
	if err != nil {
		t.Fatal(err)
	}
	inflated, err := io.ReadAll(flate.NewReader(bytes.NewReader(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var req saml.AuthnRequest
	if err := xml.Unmarshal(inflated, &req); err != nil {
		t.Fatal(err)
	}
	if req.AssertionConsumerServiceURL != h.svc.SAMLACSURL(1) || req.Issuer.Value != h.svc.SAMLEntityID(1) ||
		req.ProtocolBinding != saml.HTTPPostBinding || loc.Query().Get("RelayState") == "" {
		t.Errorf("AuthnRequest %+v, query %v", req, loc.Query())
	}
	return req, loc.Query(), st
}

func (h *harness) acs(form url.Values, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest(http.MethodPost, samlPrefix+"1/acs", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	h.svc.Mount(mux)
	mux.ServeHTTP(w, r)
	return w.Result()
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// samlLogin runs start → fake IdP → ACS.
func (h *harness) samlLogin(t *testing.T, f *fakeSAMLIdP, o respOpts) *http.Response {
	t.Helper()
	req, q, st := h.samlStart(t, StartPath+"?email=ada@corp.example&return_to=/sites/1")
	return h.acs(url.Values{"SAMLResponse": {b64(f.response(t, h.svc, req.ID, o))}, "RelayState": {q.Get("RelayState")}}, st)
}

func TestSAMLLogin(t *testing.T) {
	h, f := newSAMLHarness(t, func(in *Input) {
		in.GroupsClaim = "groups"
		in.RoleMapping = []RoleMap{{Group: "analysts", Role: authz.RoleAnalyst}}
	})
	res := h.samlLogin(t, f, respOpts{})
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusFound || loc != "/sites/1" {
		t.Fatalf("acs = %d %q", res.StatusCode, loc)
	}
	sc := cookie(res, sessionCookie)
	if sc == nil {
		t.Fatal("no session")
	}
	s := h.users.sessions[sc.Value]
	if s.AuthMethod != "sso" || s.AAL != 1 || s.IDPMFA != "" {
		t.Errorf("session %+v (password at the IdP → AAL 1)", s)
	}
	if u := h.users.users[s.UserID]; u.Email != "ada@corp.example" || u.Name != "Ada" {
		t.Errorf("JIT user %+v", u)
	}
	if h.store.members[s.UserID] != authz.RoleAnalyst || h.store.identities["nameid-ada"] != s.UserID {
		t.Errorf("role %q, identities %v", h.store.members[s.UserID], h.store.identities)
	}

	// Step-up: ForceAuthn, and the new session replaces the old one.
	req, q, st := h.samlStart(t, StartPath+"?reauth=1&return_to=/x", sc)
	if req.ForceAuthn == nil || !*req.ForceAuthn {
		t.Errorf("reauth must force a fresh IdP sign-in: %+v", req.ForceAuthn)
	}
	res = h.acs(url.Values{"SAMLResponse": {b64(f.response(t, h.svc, req.ID, respOpts{}))}, "RelayState": {q.Get("RelayState")}}, st, sc)
	if res.Header.Get("Location") != "/x" || len(h.users.revoked) != 1 || len(h.users.users) != 1 {
		t.Errorf("step-up = %q, revoked %v", res.Header.Get("Location"), h.users.revoked)
	}
}

// TestSAMLRejects: every check of a response, each failing alone on an otherwise valid sign-in.
func TestSAMLRejects(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	evil := func(svc *Service) *etree.Element { // an attacker's unsigned assertion for eve
		a := (&fakeSAMLIdP{entityID: "https://idp.example/saml"}).assertion(svc, "")
		a.Subject.NameID.Value = "eve"
		return a.Element()
	}
	var svc *Service
	for name, tc := range map[string]struct {
		o    respOpts
		want string
	}{
		"unsigned assertion, signed response": {respOpts{unsignedAssert: true, signResponse: true}, "token"},
		"nothing signed":                      {respOpts{unsignedAssert: true}, "token"},
		"SHA-1 signature":                     {respOpts{sha1: true}, "token"},
		"forged signature":                    {respOpts{signer: other}, "token"},
		"tampered after signing": {respOpts{after: func(r *etree.Element) {
			for _, v := range r.FindElements(".//AttributeValue") {
				if v.Text() == "Ada@Corp.example" {
					v.SetText("eve@corp.example")
				}
			}
		}}, "token"},
		"wrong audience": {respOpts{assertion: func(a *saml.Assertion) {
			a.Conditions.AudienceRestrictions[0].Audience.Value = "https://other-sp.example"
		}}, "token"},
		"no audience":       {respOpts{assertion: func(a *saml.Assertion) { a.Conditions.AudienceRestrictions = nil }}, "token"},
		"wrong destination": {respOpts{response: func(r *saml.Response) { r.Destination = "https://adnek.example/elsewhere" }}, "token"},
		"no destination":    {respOpts{response: func(r *saml.Response) { r.Destination = "" }}, "token"},
		"wrong recipient": {respOpts{assertion: func(a *saml.Assertion) {
			a.Subject.SubjectConfirmations[0].SubjectConfirmationData.Recipient = "https://adnek.example/x"
		}}, "token"},
		"wrong InResponseTo": {respOpts{assertion: func(a *saml.Assertion) {
			a.Subject.SubjectConfirmations[0].SubjectConfirmationData.InResponseTo = "id-other"
		}, response: func(r *saml.Response) { r.InResponseTo = "id-other" }}, "token"},
		"unsolicited (IdP-initiated)": {respOpts{assertion: func(a *saml.Assertion) {
			a.Subject.SubjectConfirmations[0].SubjectConfirmationData.InResponseTo = ""
		}, response: func(r *saml.Response) { r.InResponseTo = "" }}, "token"},
		"expired": {respOpts{assertion: func(a *saml.Assertion) {
			a.Conditions.NotOnOrAfter = time.Now().Add(-2 * time.Minute)
		}}, "token"},
		"confirmation expired": {respOpts{assertion: func(a *saml.Assertion) {
			a.Subject.SubjectConfirmations[0].SubjectConfirmationData.NotOnOrAfter = time.Now().Add(-2 * time.Minute)
		}}, "token"},
		"issued long ago": {respOpts{assertion: func(a *saml.Assertion) { a.IssueInstant = time.Now().Add(-10 * time.Minute) }}, "token"},
		"not yet valid (beyond the 1 min skew)": {respOpts{assertion: func(a *saml.Assertion) {
			a.Conditions.NotBefore = time.Now().Add(2 * time.Minute)
		}}, "token"},
		"wrong issuer": {respOpts{assertion: func(a *saml.Assertion) { a.Issuer.Value = "https://evil.example" }}, "token"},
		"wrapping: evil assertion before the signed one": {respOpts{after: func(r *etree.Element) {
			r.InsertChildAt(2, evil(svc))
		}}, "token"},
		"wrapping: signed assertion hidden in the evil one": {respOpts{after: func(r *etree.Element) {
			signed := r.SelectElement("Assertion")
			r.RemoveChild(signed)
			e := evil(svc)
			adv := e.CreateElement("saml:Advice")
			adv.AddChild(signed)
			r.AddChild(e)
		}}, "token"},
		"wrapping: evil assertion in Extensions of a signed response": {respOpts{signResponse: true, after: func(r *etree.Element) {
			ext := etree.NewElement("samlp:Extensions")
			ext.AddChild(evil(svc))
			r.InsertChildAt(1, ext)
		}}, "token"},
		"two signed assertions": {respOpts{after: func(r *etree.Element) {
			r.AddChild(r.SelectElement("Assertion").Copy())
		}}, "token"},
		"encrypted assertion": {respOpts{after: func(r *etree.Element) {
			r.RemoveChild(r.SelectElement("Assertion"))
			r.CreateElement("saml:EncryptedAssertion")
		}}, "token"},
		"IdP error status": {respOpts{response: func(r *saml.Response) {
			r.Status.StatusCode.Value = "urn:oasis:names:tc:SAML:2.0:status:Responder"
		}}, "idp"},
		"transient NameID": {respOpts{assertion: func(a *saml.Assertion) {
			a.Subject.NameID.Format = string(saml.TransientNameIDFormat)
		}}, "config"},
		"no email": {respOpts{assertion: func(a *saml.Assertion) { a.AttributeStatements[0].Attributes[0].Name = "x" }}, "email_unverified"},
		"email outside the verified domains": {respOpts{assertion: func(a *saml.Assertion) {
			a.AttributeStatements[0].Attributes[0].Values[0].Value = "eve@elsewhere.example"
		}}, "domain"},
	} {
		t.Run(name, func(t *testing.T) {
			h, f := newSAMLHarness(t, nil)
			svc = h.svc
			res := h.samlLogin(t, f, tc.o)
			if loc := res.Header.Get("Location"); loc != "/login?sso_error="+tc.want || cookie(res, sessionCookie) != nil {
				t.Fatalf("acs = %q, want sso_error=%s and no session", loc, tc.want)
			}
			if last := h.events[len(h.events)-1]; last.Action != "sso.login" || last.OrgID != 1 || last.Details["reason"] != tc.want {
				t.Errorf("audit %+v", last)
			}
		})
	}
}

func TestSAMLStateAndReplay(t *testing.T) {
	h, f := newSAMLHarness(t, nil)
	req, q, st := h.samlStart(t, StartPath+"?email=ada@corp.example")
	form := url.Values{"SAMLResponse": {b64(f.response(t, h.svc, req.ID, respOpts{}))}, "RelayState": {q.Get("RelayState")}}

	// Relay state bound to the login attempt; no state cookie (IdP-initiated, other browser) = refused.
	bad := url.Values{"SAMLResponse": form["SAMLResponse"], "RelayState": {"other"}}
	for name, res := range map[string]*http.Response{"relay state": h.acs(bad, st), "no cookie": h.acs(form)} {
		if loc := res.Header.Get("Location"); loc != "/login?sso_error=state" {
			t.Errorf("%s: %q", name, loc)
		}
	}
	if res := h.acs(form, st); res.Header.Get("Location") != "/" {
		t.Fatalf("first use = %q", res.Header.Get("Location"))
	}
	// The same response again, even with the captured state cookie, is a replay.
	if res := h.acs(form, st); res.Header.Get("Location") != "/login?sso_error=token" {
		t.Errorf("replay = %q", res.Header.Get("Location"))
	}
	if len(h.store.assertions) != 1 {
		t.Errorf("replay table %v", h.store.assertions)
	}
	// A state cookie of one org's connection does not work at another org's ACS.
	req, q, st = h.samlStart(t, StartPath+"?email=ada@corp.example")
	form = url.Values{"SAMLResponse": {b64(f.response(t, h.svc, req.ID, respOpts{}))}, "RelayState": {q.Get("RelayState")}}
	r := httptest.NewRequest(http.MethodPost, samlPrefix+"2/acs", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(st)
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	h.svc.Mount(mux)
	mux.ServeHTTP(w, r)
	if loc := w.Result().Header.Get("Location"); loc != "/login?sso_error=unavailable" {
		t.Errorf("other org's ACS = %q", loc)
	}
}

func TestSAMLMetadataAndSigning(t *testing.T) {
	h, _ := newSAMLHarness(t, nil)
	md := func() string {
		res := h.get(samlPrefix + "1/metadata")
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/samlmetadata+xml" {
			t.Fatalf("metadata = %d", res.StatusCode)
		}
		return string(b)
	}
	m := md()
	if !strings.Contains(m, `entityID="https://adnek.example/api/v1/auth/sso/saml/1/metadata"`) ||
		!strings.Contains(m, `Location="https://adnek.example/api/v1/auth/sso/saml/1/acs"`) || strings.Contains(m, "KeyDescriptor") ||
		strings.Contains(m, "HTTP-Artifact") || strings.Contains(m, "validUntil") {
		t.Errorf("metadata without signing:\n%s", m)
	}
	if res := h.get(samlPrefix + "2/metadata"); res.StatusCode != http.StatusNotFound {
		t.Errorf("metadata of an org without SAML = %d", res.StatusCode)
	}
	// Signing on: a key pair is made once, its certificate is published for signing only, requests carry a signature.
	f := newFakeSAMLIdP(t)
	in := Input{Type: TypeSAML, SAMLMetadataXML: f.metadata(), SignRequests: true, DefaultRole: authz.RoleViewer, Enabled: true}
	if _, err := h.svc.Save(context.Background(), 1, 1, in); err != nil {
		t.Fatal(err)
	}
	key := h.store.conn.SPKeyEnc
	in.SAMLMetadataXML = ""
	if _, err := h.svc.Save(context.Background(), 1, 1, in); err != nil || !bytes.Equal(h.store.conn.SPKeyEnc, key) {
		t.Fatalf("resave: %v, key kept %v", err, bytes.Equal(h.store.conn.SPKeyEnc, key))
	}
	m = md()
	if !strings.Contains(m, `use="signing"`) || strings.Contains(m, `use="encryption"`) || !strings.Contains(m, `AuthnRequestsSigned="true"`) {
		t.Errorf("metadata with signing:\n%s", m)
	}
	res := h.get(StartPath + "?email=ada@corp.example")
	loc, _ := url.Parse(res.Header.Get("Location"))
	if loc.Query().Get("SigAlg") != dsig.RSASHA256SignatureMethod || loc.Query().Get("Signature") == "" {
		t.Errorf("signed request %v", loc.Query())
	}
}

func TestSAMLSaveAndTest(t *testing.T) {
	h, f := newSAMLHarness(t, nil)
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/md" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, f.metadata())
	}))
	defer srv.Close()
	info, err := h.svc.TestSAML(ctx, srv.URL+"/md", "")
	if err != nil || info.EntityID != f.entityID || info.SSOURL != f.ssoURL || info.Certs != 1 || info.CertExpires.IsZero() {
		t.Fatalf("test = %+v %v", info, err)
	}
	if _, err := h.svc.TestSAML(ctx, srv.URL+"/missing", ""); !errors.Is(err, iam.ErrInvalidInput) {
		t.Errorf("404 metadata: %v", err)
	}
	s, err := h.svc.Save(ctx, 1, 1, Input{Type: TypeSAML, SAMLMetadataURL: srv.URL + "/md", DefaultRole: authz.RoleViewer})
	if err != nil || s.Connection.Issuer != f.entityID || s.IdP == nil || s.IdP.Certs != 1 || s.Connection.MFATrust != MFAEvidence {
		t.Fatalf("save by URL: %v %+v", err, s)
	}
	for name, in := range map[string]Input{
		"no metadata":        {Type: TypeSAML, SAMLMetadataURL: "", SAMLMetadataXML: ""},
		"not metadata":       {Type: TypeSAML, SAMLMetadataXML: "<x/>"},
		"DTD":                {Type: TypeSAML, SAMLMetadataXML: `<!DOCTYPE x [<!ENTITY a "b">]>` + f.metadata()},
		"no signing cert":    {Type: TypeSAML, SAMLMetadataXML: strings.Replace(f.metadata(), `use="signing"`, `use="encryption"`, 1)},
		"no redirect":        {Type: TypeSAML, SAMLMetadataXML: strings.Replace(f.metadata(), "HTTP-Redirect", "HTTP-Artifact", 1)},
		"email attr spaces":  {Type: TypeSAML, SAMLMetadataXML: f.metadata(), EmailAttribute: "e mail"},
		"bad trust mode":     {Type: TypeSAML, SAMLMetadataXML: f.metadata(), MFATrust: "always"},
		"unknown type":       {Type: "ldap"},
		"metadata over http": {Type: TypeSAML, SAMLMetadataURL: "ftp://idp.example/md"},
	} {
		in.DefaultRole = authz.RoleViewer
		if name == "no metadata" {
			h.store.conn.Type = TypeOIDC // nothing stored to keep
		}
		if _, err := h.svc.Save(ctx, 1, 1, in); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSAMLMetadataRefresh(t *testing.T) {
	h, f := newSAMLHarness(t, nil)
	served := f.metadata()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, served) }))
	defer srv.Close()
	if _, err := h.svc.Save(context.Background(), 1, 1, Input{Type: TypeSAML, SAMLMetadataURL: srv.URL, DefaultRole: authz.RoleViewer,
		Enabled: true, JITEnabled: true}); err != nil {
		t.Fatal(err)
	}
	// The IdP rolls its key over; after a day the stored metadata is refreshed and the new key works.
	rolled := newFakeSAMLIdP(t)
	served = rolled.metadata()
	old := time.Now().Add(-25 * time.Hour)
	h.store.conn.SAMLMetadataAt = &old
	if res := h.samlLogin(t, rolled, respOpts{}); res.Header.Get("Location") != "/sites/1" {
		t.Fatalf("after rollover = %q", res.Header.Get("Location"))
	}
	// Metadata naming another entityID is not taken over.
	served = strings.Replace(served, rolled.entityID, "https://evil.example", 1)
	h.store.conn.SAMLMetadataAt = &old
	if res := h.samlLogin(t, rolled, respOpts{}); res.Header.Get("Location") != "/sites/1" || strings.Contains(h.store.conn.SAMLMetadata, "evil") {
		t.Errorf("entityID change taken over: %q", res.Header.Get("Location"))
	}
}

func TestSSOMFATrust(t *testing.T) {
	mfaClass := func(a *saml.Assertion) {
		a.AuthnStatements[0].AuthnContext.AuthnContextClassRef.Value = "http://schemas.microsoft.com/claims/multipleauthn"
	}
	entraAMR := func(a *saml.Assertion) {
		a.AttributeStatements[0].Attributes = append(a.AttributeStatements[0].Attributes, saml.Attribute{Name: authnMethodsAttribute,
			Values: []saml.AttributeValue{{Value: "http://schemas.microsoft.com/ws/2008/06/identity/authenticationmethod/password"},
				{Value: "http://schemas.microsoft.com/claims/multipleauthn"}}})
	}
	custom := func(a *saml.Assertion) {
		a.AuthnStatements[0].AuthnContext.AuthnContextClassRef.Value = "https://idp.example/loa/high"
	}
	for name, tc := range map[string]struct {
		mode, value string
		assertion   func(*saml.Assertion)
		aal         uint8
		mfa         string
		fail        bool
	}{
		"evidence, password only":     {mode: MFAEvidence, aal: 1},
		"evidence, MFA context":       {mode: MFAEvidence, assertion: mfaClass, aal: 2, mfa: "authn_context:http://schemas.microsoft.com/claims/multipleauthn"},
		"evidence, Entra amr":         {mode: MFAEvidence, assertion: entraAMR, aal: 2, mfa: "amr:http://schemas.microsoft.com/claims/multipleauthn"},
		"evidence, configured value":  {mode: MFAEvidence, value: "https://idp.example/loa/high", assertion: custom, aal: 2, mfa: "authn_context:https://idp.example/loa/high"},
		"evidence, unconfigured":      {mode: MFAEvidence, assertion: custom, aal: 1},
		"trust, no evidence":          {mode: MFATrust, aal: 2},
		"require, no evidence":        {mode: MFARequire, fail: true},
		"require, evidence":           {mode: MFARequire, assertion: mfaClass, aal: 2, mfa: "authn_context:http://schemas.microsoft.com/claims/multipleauthn"},
		"require, configured value":   {mode: MFARequire, value: "https://idp.example/loa/high", assertion: custom, aal: 2, mfa: "authn_context:https://idp.example/loa/high"},
		"require, unconfigured value": {mode: MFARequire, assertion: custom, fail: true},
	} {
		t.Run("saml "+name, func(t *testing.T) {
			h, f := newSAMLHarness(t, func(in *Input) {
				in.MFATrust = tc.mode
				if tc.value != "" {
					in.MFAValues = []string{tc.value}
				}
			})
			res := h.samlLogin(t, f, respOpts{assertion: tc.assertion})
			if tc.fail {
				if loc := res.Header.Get("Location"); loc != "/login?sso_error=mfa" || cookie(res, sessionCookie) != nil {
					t.Fatalf("acs = %q, want sso_error=mfa", loc)
				}
				return
			}
			sc := cookie(res, sessionCookie)
			if sc == nil {
				t.Fatalf("acs = %q", res.Header.Get("Location"))
			}
			if s := h.users.sessions[sc.Value]; s.AAL != tc.aal || s.IDPMFA != tc.mfa {
				t.Errorf("session AAL %d mfa %q, want %d %q", s.AAL, s.IDPMFA, tc.aal, tc.mfa)
			}
			last := h.events[len(h.events)-1]
			if last.Action != "sso.login" || last.Details["mfa_trust"] != tc.mode {
				t.Errorf("audit %+v", last)
			}
		})
	}
	// OIDC: amr and acr evidence, require mode.
	for name, tc := range map[string]struct {
		mode   string
		values []string
		claims map[string]any
		want   string // "" = signed in
		aal    uint8
	}{
		"amr pwd":                {mode: MFAEvidence, claims: map[string]any{"amr": []string{"pwd"}}, aal: 1},
		"amr pwd, require":       {mode: MFARequire, claims: map[string]any{"amr": []string{"pwd"}}, want: "mfa"},
		"no amr, trust":          {mode: MFATrust, claims: map[string]any{"amr": nil}, aal: 2},
		"acr configured":         {mode: MFARequire, values: []string{"urn:corp:mfa"}, claims: map[string]any{"amr": nil, "acr": "urn:corp:mfa"}, aal: 2},
		"acr refeds":             {mode: MFAEvidence, claims: map[string]any{"amr": nil, "acr": "https://refeds.org/profile/mfa"}, aal: 2},
		"acr other, require":     {mode: MFARequire, claims: map[string]any{"amr": nil, "acr": "1"}, want: "mfa"},
		"amr fido (passkey IdP)": {mode: MFARequire, claims: map[string]any{"amr": []string{"fido"}}, aal: 2},
	} {
		t.Run("oidc "+name, func(t *testing.T) {
			h := newHarness(t)
			if _, err := h.svc.Save(context.Background(), 1, 1, Input{Issuer: h.idp.srv.URL, ClientID: "adnek", JITEnabled: true,
				DefaultRole: authz.RoleViewer, Enabled: true, MFATrust: tc.mode, MFAValues: tc.values}); err != nil {
				t.Fatal(err)
			}
			h.idp.claims = tc.claims
			res := h.login(t, StartPath+"?email=ada@corp.example", nil)
			if tc.want != "" {
				if loc := res.Header.Get("Location"); loc != "/login?sso_error="+tc.want {
					t.Fatalf("callback = %q", loc)
				}
				return
			}
			sc := cookie(res, sessionCookie)
			if sc == nil || h.users.sessions[sc.Value].AAL != tc.aal {
				t.Fatalf("callback = %q, session %+v", res.Header.Get("Location"), sc)
			}
		})
	}
}

// FuzzParseSAMLResponse feeds mutated responses to the parsing entry point: it must never panic, and whatever it
// accepts must still say what the IdP signed (the subject and email of the seed).
func FuzzParseSAMLResponse(f *testing.F) {
	h := newHarness(f)
	idp := newFakeSAMLIdP(f)
	if _, err := h.svc.Save(context.Background(), 1, 1, Input{Type: TypeSAML, SAMLMetadataXML: idp.metadata(), DefaultRole: authz.RoleViewer}); err != nil {
		f.Fatal(err)
	}
	const reqID = "id-fuzz-request"
	for _, o := range []respOpts{{}, {signResponse: true}, {unsignedAssert: true, signResponse: true}, {sha1: true}} {
		f.Add(idp.response(f, h.svc, reqID, o))
	}
	ed, _, err := h.svc.parseIdPMetadata([]byte(idp.metadata()))
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		sp, err := h.svc.serviceProvider(context.Background(), *h.store.conn, ed)
		if err != nil {
			t.Fatal(err)
		}
		sp.ReplayCache = nil // accepting the same seed twice is fine here
		a, err := parseSAMLResponse(sp, raw, reqID)
		if err != nil {
			return
		}
		id, err := assertionIdentity(*h.store.conn, a)
		if err == nil && (id.Subject != "nameid-ada" || id.Email != "ada@corp.example") {
			t.Fatalf("accepted a response saying %q / %q", id.Subject, id.Email)
		}
	})
}

func TestFuzzSeedsAccepted(t *testing.T) {
	h, idp := newSAMLHarness(t, nil)
	ed, _, _ := h.svc.parseIdPMetadata([]byte(h.store.conn.SAMLMetadata))
	for i, o := range []respOpts{{}, {signResponse: true}} {
		sp, _ := h.svc.serviceProvider(context.Background(), *h.store.conn, ed)
		if _, err := parseSAMLResponse(sp, idp.response(t, h.svc, "id-r", o), "id-r"); err != nil {
			t.Errorf("seed %d: %v", i, err)
		}
	}
}
