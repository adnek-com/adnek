package sso

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/adnek-com/adnek/internal/iam"
)

// SAML 2.0 service provider on crewjam/saml, pinned in go.mod (v0.6.3: SHA-1 refusal, replay cache,
// one-Reference signatures, signed-content-only reading). XML signature handling is where SAML libraries broke
// before (crewjam CVE-2020-27846, CVE-2022-41912; goxmldsig CVE-2020-15216), so a response passes two independent
// gates: parseSAMLResponse checks the document's shape before the library sees it, and the library is run with
// its strict options. SP-initiated only: an IdP-initiated (unsolicited) response has no AuthnRequest to answer, so
// nothing binds it to this browser and it could be replayed into someone else's session (login CSRF); the ACS
// accepts only responses to a request whose ID sits in this browser's sealed state cookie.

const (
	samlPrefix = "/api/v1/auth/sso/saml/"
	// samlCookie carries the sealed login state. SameSite=None: the IdP returns by a cross-site POST, which
	// SameSite=Lax cookies do not accompany. The value is sealed and binds RelayState and the request ID.
	samlCookie = "__Host-adnek_saml"

	nsProtocol  = "urn:oasis:names:tc:SAML:2.0:protocol"
	nsAssertion = "urn:oasis:names:tc:SAML:2.0:assertion"

	maxMetadata = 1 << 20   // IdP metadata (Entra's is ~10 KiB, federation aggregates are refused)
	maxResponse = 512 << 10 // decoded SAMLResponse (large group lists included)
	metadataTTL = 24 * time.Hour
)

// The library's clock skew for NotBefore and IssueInstant is 3 minutes; one is enough for NTP-synced IdPs.
// MaxIssueDelay (90 s after IssueInstant) stays.
func init() { saml.MaxClockSkew = time.Minute }

// samlURL is the SP entityID (= metadata URL) or the ACS URL of an org.
func (s *Service) samlURL(orgID uint32, what string) string {
	return s.cfg.BaseURL + samlPrefix + strconv.FormatUint(uint64(orgID), 10) + "/" + what
}

// SAMLEntityID is the SP entityID of an org's SAML connection; its metadata is served there.
func (s *Service) SAMLEntityID(orgID uint32) string { return s.samlURL(orgID, "metadata") }

// SAMLACSURL is the assertion consumer service URL of an org's SAML connection.
func (s *Service) SAMLACSURL(orgID uint32) string { return s.samlURL(orgID, "acs") }

// IdPInfo is what IdP metadata says, for the settings pane and the metadata test.
type IdPInfo struct {
	EntityID    string
	SSOURL      string    // HTTP-Redirect SingleSignOnService
	Certs       int       // signing certificates
	CertExpires time.Time // earliest NotAfter of the signing certificates
}

// checkHTTPURL accepts an https URL (http with AllowHTTP) without credentials or fragment.
func (s *Service) checkHTTPURL(raw, what string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(raw) > 1024 ||
		(u.Scheme != "https" && (u.Scheme != "http" || !s.cfg.AllowHTTP)) {
		if err == nil && u.Scheme == "http" {
			return "", invalid("the %s must use https (set ADNEK_SSO_PRIVATE_ISSUERS=true for an internal http IdP)", what)
		}
		return "", invalid("enter the %s of your identity provider (https://…)", what)
	}
	return raw, nil
}

// parseIdPMetadata reads IdP metadata: an EntityDescriptor, or an EntitiesDescriptor with exactly one IdP. It needs
// an entityID, an HTTP-Redirect sign-in endpoint and at least one signing certificate.
func (s *Service) parseIdPMetadata(raw []byte) (*saml.EntityDescriptor, IdPInfo, error) {
	var info IdPInfo
	if len(raw) == 0 || len(raw) > maxMetadata || bytes.Contains(raw, []byte("<!DOCTYPE")) {
		return nil, info, invalid("the identity provider metadata must be an XML file up to 1 MiB without a DTD")
	}
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(raw, &root); err != nil {
		return nil, info, invalid("the identity provider metadata is not valid XML")
	}
	var ed *saml.EntityDescriptor
	switch root.XMLName.Local {
	case "EntityDescriptor":
		ed = &saml.EntityDescriptor{}
		if err := xml.Unmarshal(raw, ed); err != nil {
			return nil, info, invalid("the identity provider metadata could not be read: %v", err)
		}
	case "EntitiesDescriptor":
		var all saml.EntitiesDescriptor
		if err := xml.Unmarshal(raw, &all); err != nil {
			return nil, info, invalid("the identity provider metadata could not be read: %v", err)
		}
		for i := range all.EntityDescriptors {
			if len(all.EntityDescriptors[i].IDPSSODescriptors) > 0 {
				if ed != nil {
					return nil, info, invalid("the metadata describes several identity providers; use the metadata of yours alone")
				}
				ed = &all.EntityDescriptors[i]
			}
		}
	}
	if ed == nil || len(ed.IDPSSODescriptors) == 0 || ed.EntityID == "" {
		return nil, info, invalid("this is not identity provider metadata (no IDPSSODescriptor with an entityID)")
	}
	info.EntityID = ed.EntityID
	for _, d := range ed.IDPSSODescriptors {
		for _, e := range d.SingleSignOnServices {
			if e.Binding == saml.HTTPRedirectBinding && info.SSOURL == "" {
				info.SSOURL = e.Location
			}
		}
		for _, k := range d.KeyDescriptors {
			if k.Use == "encryption" {
				continue
			}
			for _, c := range k.KeyInfo.X509Data.X509Certificates {
				der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(c.Data), ""))
				if err != nil {
					continue
				}
				cert, err := x509.ParseCertificate(der)
				if err != nil {
					continue
				}
				info.Certs++
				if info.CertExpires.IsZero() || cert.NotAfter.Before(info.CertExpires) {
					info.CertExpires = cert.NotAfter
				}
			}
		}
	}
	if info.SSOURL == "" {
		return nil, info, invalid("the identity provider offers no HTTP-Redirect sign-in endpoint")
	}
	if _, err := s.checkHTTPURL(info.SSOURL, "sign-in endpoint in the metadata"); err != nil {
		return nil, info, err
	}
	if info.Certs == 0 {
		return nil, info, invalid("the identity provider metadata has no signing certificate")
	}
	return ed, info, nil
}

// fetchMetadata downloads IdP metadata through the egress-guarded client.
func (s *Service) fetchMetadata(ctx context.Context, rawURL string, timeout time.Duration) ([]byte, error) {
	u, err := s.checkHTTPURL(rawURL, "metadata URL")
	if err != nil {
		return nil, err
	}
	fctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, invalid("enter the metadata URL of your identity provider")
	}
	resp, err := s.cfg.HTTP.Do(req)
	if err != nil {
		return nil, invalid("the metadata could not be fetched: %s", idpError(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadata+1))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, invalid("the metadata could not be fetched (HTTP %d)", resp.StatusCode)
	}
	return b, nil
}

// TestSAML reads IdP metadata from a URL or an upload without saving anything.
func (s *Service) TestSAML(ctx context.Context, metadataURL, metadataXML string) (IdPInfo, error) {
	raw := []byte(metadataXML)
	if metadataXML == "" {
		var err error
		if raw, err = s.fetchMetadata(ctx, metadataURL, 10*time.Second); err != nil {
			return IdPInfo{}, err
		}
	}
	_, info, err := s.parseIdPMetadata(raw)
	return info, err
}

// prepareSAML fills a SAML connection from the input: metadata (upload, fetch, or the stored copy), the email
// attribute and, when request signing is turned on the first time, a new SP key pair.
func (s *Service) prepareSAML(ctx context.Context, c *Connection, old Connection, in Input) error {
	c.SAMLMetadataURL = strings.TrimSpace(in.SAMLMetadataURL)
	raw := []byte(strings.TrimSpace(in.SAMLMetadataXML))
	now := s.now()
	switch {
	case len(raw) > 0:
		c.SAMLMetadataURL = "" // an upload replaces the URL
	case c.SAMLMetadataURL != "" && (old.Type != TypeSAML || c.SAMLMetadataURL != old.SAMLMetadataURL):
		var err error
		if raw, err = s.fetchMetadata(ctx, c.SAMLMetadataURL, 10*time.Second); err != nil {
			return err
		}
	case old.Type == TypeSAML && c.SAMLMetadataURL == old.SAMLMetadataURL:
		raw = []byte(old.SAMLMetadata)
		if old.SAMLMetadataAt != nil {
			now = *old.SAMLMetadataAt
		}
	default:
		return invalid("enter the metadata URL of your identity provider or upload its metadata file")
	}
	ed, _, err := s.parseIdPMetadata(raw)
	if err != nil {
		return err
	}
	c.Issuer, c.SAMLMetadata, c.SAMLMetadataAt = ed.EntityID, string(raw), &now
	c.EmailAttribute = strings.TrimSpace(in.EmailAttribute)
	if len(c.EmailAttribute) > 256 || strings.ContainsAny(c.EmailAttribute, " \t\n") {
		return invalid("the email attribute must be an attribute name without spaces")
	}
	c.SignRequests, c.SPKeyEnc, c.SPCert = in.SignRequests, old.SPKeyEnc, old.SPCert
	if c.SignRequests && c.SPKeyEnc == nil {
		return s.newSPKey(c)
	}
	return nil
}

// newSPKey creates the SP signing key (RSA-2048, what Entra ID, ADFS, Okta and Keycloak all verify) and a
// self-signed certificate valid for 10 years; IdPs use it only as a key container.
func (s *Service) newSPKey(c *Connection) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	now := s.now()
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "adnek SAML SP " + s.SAMLEntityID(c.OrgID)},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	if c.SPCert, err = x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key); err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	c.SPKeyEnc, err = s.cfg.Sealer.Seal(der, iam.SealedIn(spKeyColumn, int64(c.OrgID)))
	return err
}

// replayCache is the library's AssertionReplayCache on the saml_assertions table.
type replayCache struct {
	ctx   context.Context //nolint:containedctx // the library's interface has no context; one cache per request
	store Store
	conn  int64
}

func (r replayCache) Consume(id string, expiresAt time.Time) error {
	ok, err := r.store.ConsumeSAMLAssertion(r.ctx, r.conn, id, expiresAt)
	if err != nil {
		return err
	}
	if !ok {
		return saml.ErrAssertionReplayed
	}
	return nil
}

// serviceProvider configures crewjam/saml for one connection and one request. md may be nil (SP metadata only).
func (s *Service) serviceProvider(ctx context.Context, c Connection, md *saml.EntityDescriptor) (*saml.ServiceProvider, error) {
	entity, err := url.Parse(s.SAMLEntityID(c.OrgID))
	if err != nil {
		return nil, err
	}
	acs, err := url.Parse(s.SAMLACSURL(c.OrgID))
	if err != nil {
		return nil, err
	}
	sp := &saml.ServiceProvider{
		EntityID: entity.String(), MetadataURL: *entity, AcsURL: *acs, IDPMetadata: md,
		// The IdP's configured NameID format; spelled out because Keycloak rejects a request without one.
		AuthnNameIDFormat: saml.UnspecifiedNameIDFormat, SendUnspecifiedNameIDFormat: true,
		AssertionConsumerServiceBindings: []string{saml.HTTPPostBinding},
		MetadataOmitValidUntil:           true, // IdPs that honour validUntil would drop the SP after two days
		RejectSHA1Signatures:             true,
		RejectUnknownConditions:          true, // saml-core §2.5.1.1: an Indeterminate assertion MUST be rejected
		AllowIDPInitiated:                false,
		Clock:                            dsig.NewFakeClockAt(s.now()), // this request's instant (tests set s.now)
		ReplayCache:                      replayCache{ctx: ctx, store: s.store, conn: c.ID},
	}
	if c.SignRequests && c.SPKeyEnc != nil {
		der, err := s.cfg.Sealer.Open(c.SPKeyEnc, iam.SealedIn(spKeyColumn, int64(c.OrgID)))
		if err != nil {
			return nil, fmt.Errorf("sso: SP key: %w", err)
		}
		key, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			return nil, fmt.Errorf("sso: SP key: %w", err)
		}
		if sp.Certificate, err = x509.ParseCertificate(c.SPCert); err != nil {
			return nil, fmt.Errorf("sso: SP certificate: %w", err)
		}
		sp.Key, _ = key.(crypto.Signer)
		sp.SignatureMethod = dsig.RSASHA256SignatureMethod
	}
	return sp, nil
}

// idpMetadata parses the stored metadata; metadata from a URL is refreshed once a day (IdP key rollover). A failed
// refresh keeps the stored copy; refreshed metadata must name the same entityID.
// ponytail: refreshed on sign-in (≤ 5 s when the metadata host is down), a background job if that ever shows.
func (s *Service) idpMetadata(ctx context.Context, c Connection) (*saml.EntityDescriptor, error) {
	raw := []byte(c.SAMLMetadata)
	if c.SAMLMetadataURL != "" && (c.SAMLMetadataAt == nil || s.now().Sub(*c.SAMLMetadataAt) > metadataTTL) {
		fresh, err := s.fetchMetadata(ctx, c.SAMLMetadataURL, 5*time.Second)
		if err == nil {
			var ed *saml.EntityDescriptor
			if ed, _, err = s.parseIdPMetadata(fresh); err == nil && ed.EntityID != c.Issuer {
				err = fmt.Errorf("the refreshed metadata names entityID %q", ed.EntityID)
			}
		}
		if err == nil {
			err = s.store.UpdateSAMLMetadata(ctx, c.ID, string(fresh))
		}
		if err != nil {
			slog.WarnContext(ctx, "saml metadata refresh failed; using the stored copy", "org", c.OrgID, "err", err)
		} else {
			raw = fresh
		}
	}
	ed, _, err := s.parseIdPMetadata(raw)
	return ed, err
}

// sealState encrypts a login state for its cookie.
func (s *Service) sealState(st loginState) (string, error) {
	b, _ := json.Marshal(st) // plain struct
	sealed, err := s.cfg.Sealer.Seal(b, stateBinding)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// beginSAML builds the HTTP-Redirect AuthnRequest (ForceAuthn for step-up and tests) and the sealed state; the
// RelayState is a random value the ACS compares with the state, so a response is bound to this login attempt.
func (s *Service) beginSAML(ctx context.Context, c Connection, mode, returnTo string, user int64) (string, string, error) {
	md, err := s.idpMetadata(ctx, c)
	if err != nil {
		return "", "", err
	}
	sp, err := s.serviceProvider(ctx, c, md)
	if err != nil {
		return "", "", err
	}
	if mode == modeReauth || mode == modeTest {
		force := true
		sp.ForceAuthn = &force
	}
	req, err := sp.MakeAuthenticationRequest(sp.GetSSOBindingLocation(saml.HTTPRedirectBinding), saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	st := loginState{Conn: c.ID, State: randomString(), Request: req.ID, Return: returnTo, Mode: mode, User: user, Exp: s.now().Add(stateTTL).Unix()}
	u, err := req.Redirect(st.State, sp)
	if err != nil {
		return "", "", err
	}
	sealed, err := s.sealState(st)
	return u.String(), sealed, err
}

func setSAMLState(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: samlCookie, Value: value, Path: "/", MaxAge: maxAge, Secure: true, HttpOnly: true, //nolint:gosec // G124: SameSite=None is required, the IdP posts the response cross-site (Secure, HttpOnly set)
		SameSite: http.SameSiteNoneMode})
}

// handleSAMLMetadata serves the SP metadata of an org's SAML connection (entityID, ACS, the signing certificate
// when requests are signed; no encryption key: assertions must not be encrypted, TLS protects them in transit).
func (s *Service) handleSAMLMetadata(w http.ResponseWriter, r *http.Request) {
	org, err := strconv.ParseUint(r.PathValue("org"), 10, 32)
	var c Connection
	if err == nil {
		c, err = s.store.SSOConnection(r.Context(), uint32(org))
	}
	if err != nil || c.Type != TypeSAML {
		http.NotFound(w, r)
		return
	}
	sp, err := s.serviceProvider(r.Context(), c, nil)
	if err != nil {
		slog.ErrorContext(r.Context(), "saml metadata", "err", err)
		http.Error(w, "SP metadata unavailable", http.StatusInternalServerError)
		return
	}
	md := sp.Metadata()
	for i := range md.SPSSODescriptors {
		keys := md.SPSSODescriptors[i].KeyDescriptors[:0]
		for _, k := range md.SPSSODescriptors[i].KeyDescriptors {
			if k.Use != "encryption" {
				keys = append(keys, k)
			}
		}
		md.SPSSODescriptors[i].KeyDescriptors = keys
	}
	b, err := xml.MarshalIndent(md, "", "  ")
	if err != nil {
		http.Error(w, "SP metadata unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = w.Write(append([]byte(xml.Header), b...))
}

// handleACS is the assertion consumer service: the IdP's auto-submitted form with SAMLResponse and RelayState.
func (s *Service) handleACS(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	setSAMLState(w, "", -1)
	r.Body = http.MaxBytesReader(w, r.Body, maxResponse*4/3+4096)
	ck, err := r.Cookie(samlCookie)
	if err != nil || r.ParseForm() != nil {
		http.Redirect(w, r, loginError("state"), http.StatusSeeOther)
		return
	}
	st, ok := s.openState(ck.Value, r.PostForm.Get("RelayState"))
	if !ok || st.Request == "" {
		http.Redirect(w, r, loginError("state"), http.StatusSeeOther)
		return
	}
	c, err := s.store.SSOConnectionByID(ctx, st.Conn)
	if err != nil || c.Type != TypeSAML || r.PathValue("org") != strconv.FormatUint(uint64(c.OrgID), 10) || (!c.Enabled && st.Mode != modeTest) {
		http.Redirect(w, r, loginError("unavailable"), http.StatusSeeOther)
		return
	}
	id, err := s.samlIdentity(ctx, c, st.Request, r.PostForm.Get("SAMLResponse"))
	s.complete(w, r, c, st, id, err)
}

// samlIdentity verifies a SAMLResponse (base64, HTTP-POST binding) for the request requestID.
func (s *Service) samlIdentity(ctx context.Context, c Connection, requestID, encoded string) (Identity, error) {
	md, err := s.idpMetadata(ctx, c)
	if err != nil {
		return Identity{}, fail("config", err)
	}
	sp, err := s.serviceProvider(ctx, c, md)
	if err != nil {
		return Identity{}, fail("config", err)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return Identity{}, fail("token", errors.New("SAMLResponse is not base64"))
	}
	a, err := parseSAMLResponse(sp, raw, requestID)
	if err != nil {
		var status saml.ErrBadStatus
		if errors.As(err, &status) {
			return Identity{}, fail("idp", err)
		}
		return Identity{}, fail("token", err)
	}
	return assertionIdentity(c, a)
}

// parseSAMLResponse verifies a decoded SAMLResponse answering requestID. Before crewjam/saml sees it, the document
// must have exactly the shape of a login response: a samlp:Response root whose Destination is the ACS URL, exactly
// one element named Assertion or EncryptedAssertion anywhere in it (signature wrapping hides a second one), that
// one a plain saml:Assertion directly under the root, with one ID attribute and its own enveloped signature
// referencing that ID; the Response may be signed too, but never instead. The library then verifies the
// signatures against the IdP metadata (SHA-1 refused), Issuer, InResponseTo, Recipient, Audience, the
// NotBefore/NotOnOrAfter window and replay, and the assertion it returns must be the one checked here.
func parseSAMLResponse(sp *saml.ServiceProvider, raw []byte, requestID string) (*saml.Assertion, error) {
	if len(raw) > maxResponse || bytes.Contains(raw, []byte("<!DOCTYPE")) {
		return nil, errors.New("response too large or with a DTD")
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(raw); err != nil {
		return nil, fmt.Errorf("malformed XML: %w", err)
	}
	root := doc.Root()
	if root == nil || root.Tag != "Response" || root.NamespaceURI() != nsProtocol {
		return nil, errors.New("not a samlp:Response")
	}
	if root.SelectAttrValue("Destination", "") != sp.AcsURL.String() {
		return nil, errors.New("the response Destination is not this ACS URL")
	}
	if code := root.FindElement("./Status/StatusCode"); code != nil && code.SelectAttrValue("Value", "") != saml.StatusSuccess {
		return nil, saml.ErrBadStatus{Status: code.SelectAttrValue("Value", "")} // e.g. the user cancelled at the IdP
	}
	var assertions []*etree.Element
	var walk func(*etree.Element)
	walk = func(e *etree.Element) {
		for _, ch := range e.ChildElements() {
			if ch.Tag == "Assertion" || ch.Tag == "EncryptedAssertion" {
				assertions = append(assertions, ch)
			}
			walk(ch)
		}
	}
	walk(root)
	if len(assertions) != 1 {
		return nil, fmt.Errorf("exactly one assertion required, found %d", len(assertions))
	}
	a := assertions[0]
	if a.Tag != "Assertion" || a.NamespaceURI() != nsAssertion || a.Parent() != root {
		return nil, errors.New("the assertion must be a plain saml:Assertion directly in the Response (encrypted assertions are not supported)")
	}
	id, ids := "", 0
	for _, at := range a.Attr {
		if at.Key == "ID" {
			id, ids = at.Value, ids+1
			if at.Space != "" {
				ids++
			}
		}
	}
	if ids != 1 || id == "" {
		return nil, errors.New("the assertion needs exactly one ID attribute")
	}
	sigs, refOK := 0, false
	for _, ch := range a.ChildElements() {
		if ch.Tag == "Signature" {
			sigs++
			refs := ch.FindElements("./SignedInfo/Reference")
			refOK = ch.NamespaceURI() == dsig.Namespace && len(refs) == 1 && refs[0].SelectAttrValue("URI", "") == "#"+id
		}
	}
	if sigs != 1 || !refOK {
		return nil, errors.New("the assertion itself must be signed (a signed Response alone is not accepted)")
	}
	got, err := sp.ParseXMLResponse(raw, []string{requestID}, sp.AcsURL)
	if err != nil {
		var ire *saml.InvalidResponseError
		if errors.As(err, &ire) && ire.PrivateErr != nil {
			err = ire.PrivateErr // the public message is a constant "Authentication failed"
		}
		return nil, err
	}
	if got.ID != id {
		return nil, errors.New("the verified assertion is not the one in the response")
	}
	return got, nil
}

// Attribute names IdPs use for the email address when the connection names none.
var emailAttributes = []string{
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", // Entra ID, ADFS
	"urn:oid:0.9.2342.19200300.100.1.3",                                  // mail (Shibboleth, Keycloak LDAP)
	"email", "mail", "emailAddress", "Email",
}

var nameAttributes = []string{
	"http://schemas.microsoft.com/identity/claims/displayname", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name",
	"urn:oid:2.16.840.1.113730.3.1.241", "displayName", "name",
}

// authnMethodsAttribute is Entra ID's SAML equivalent of the amr claim.
const authnMethodsAttribute = "http://schemas.microsoft.com/claims/authnmethodsreferences"

// assertionIdentity reads subject, email, name, groups, authentication time and two-step evidence from a verified
// assertion. The subject is the NameID, which must be stable (persistent, email or unspecified, not transient).
func assertionIdentity(c Connection, a *saml.Assertion) (Identity, error) {
	if a.Subject == nil || a.Subject.NameID == nil || strings.TrimSpace(a.Subject.NameID.Value) == "" {
		return Identity{}, fail("token", errors.New("the assertion has no NameID"))
	}
	if a.Subject.NameID.Format == string(saml.TransientNameIDFormat) {
		return Identity{}, fail("config", errors.New("the identity provider sends a transient NameID; configure a persistent NameID (or the email address)"))
	}
	attrs := map[string][]string{}
	for _, st := range a.AttributeStatements {
		for _, at := range st.Attributes {
			for _, v := range at.Values {
				for _, k := range []string{at.Name, at.FriendlyName} {
					if k != "" {
						attrs[k] = append(attrs[k], strings.TrimSpace(v.Value))
					}
				}
			}
		}
	}
	first := func(names ...string) string {
		for _, n := range names {
			for _, v := range attrs[n] {
				if v != "" {
					return v
				}
			}
		}
		return ""
	}
	id := Identity{Subject: a.Subject.NameID.Value, Name: first(nameAttributes...), Groups: attrs[c.GroupsClaim]}
	email := first(emailAttributes...)
	if c.EmailAttribute != "" {
		email = first(c.EmailAttribute)
	}
	if email == "" && a.Subject.NameID.Format == string(saml.EmailAddressNameIDFormat) {
		email = a.Subject.NameID.Value
	}
	e, err := iam.NormalizeEmail(email)
	if err != nil {
		return id, fail("email_unverified", errors.New("the assertion has no email attribute"))
	}
	id.Email = e
	var contexts []string
	for _, st := range a.AuthnStatements {
		if id.AuthTime.IsZero() || st.AuthnInstant.After(id.AuthTime) {
			id.AuthTime = st.AuthnInstant
		}
		if ref := st.AuthnContext.AuthnContextClassRef; ref != nil {
			contexts = append(contexts, strings.TrimSpace(ref.Value))
		}
	}
	id.MFA = mfaEvidence(c, "authn_context", attrs[authnMethodsAttribute], contexts)
	return id, nil
}
