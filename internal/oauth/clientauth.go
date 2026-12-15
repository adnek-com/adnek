package oauth

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/adnek-com/adnek/internal/iam"
)

// Client authentication at the token endpoint beyond public clients: private_key_jwt (RFC 7523 §2.2, the MCP client
// credentials extension's recommended method) for agents' OAuth clients and for Client ID Metadata Document clients
// that publish their keys, and a client secret (client_secret_basic or client_secret_post) for agents' OAuth clients.

// AssertionType is the client_assertion_type of private_key_jwt.
const AssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

// MaxAssertionTTL bounds how far ahead a client assertion may expire; its jti is remembered that long (replay).
const MaxAssertionTTL = time.Hour

// errAssertion wraps every reason a client assertion is refused (invalid_client).
var errAssertion = errors.New("invalid client assertion")

// assertionClaims are the claims of a client assertion (RFC 7523 §3).
type assertionClaims struct {
	Iss string          `json:"iss"`
	Sub string          `json:"sub"`
	Aud json.RawMessage `json:"aud"`
	Exp *float64        `json:"exp"`
	Nbf *float64        `json:"nbf"`
	Iat *float64        `json:"iat"`
	JTI string          `json:"jti"`
}

// assertionSubject returns the unverified sub of f's client assertion ("" if none or unreadable): which client claims
// to send it, so its keys can be looked up.
func assertionSubject(f url.Values) string {
	if f.Get("client_assertion_type") != AssertionType {
		return ""
	}
	sig, err := jose.ParseSignedCompact(f.Get("client_assertion"), iam.ClientAlgs)
	if err != nil {
		return ""
	}
	var c assertionClaims
	if json.Unmarshal(sig.UnsafePayloadWithoutVerification(), &c) != nil {
		return ""
	}
	return c.Sub
}

// verifyAssertion checks f's client assertion for clientID against keys: a supported signature by one of them (by kid
// when the header names one), iss = sub = clientID, aud = this server's issuer identifier (the MCP extension and
// RFC 7523bis: not the token endpoint), exp in the future and at most MaxAssertionTTL ahead, nbf and iat not in the
// future (one minute of clock skew), and a jti not seen before for this client.
func (s *Server) verifyAssertion(f url.Values, clientID string, keys jose.JSONWebKeySet) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", errAssertion, fmt.Sprintf(format, a...))
	}
	if f.Get("client_assertion_type") != AssertionType || f.Get("client_assertion") == "" {
		return bad("client_assertion_type must be %s with a client_assertion", AssertionType)
	}
	raw := f.Get("client_assertion")
	if len(raw) > 16<<10 {
		return bad("too large")
	}
	sig, err := jose.ParseSignedCompact(raw, iam.ClientAlgs)
	if err != nil || len(sig.Signatures) != 1 {
		return bad("not a JWS signed with a supported algorithm")
	}
	cands := keys.Keys
	if kid := sig.Signatures[0].Header.KeyID; kid != "" {
		cands = keys.Key(kid)
	}
	var payload []byte
	for _, k := range cands {
		if k.Algorithm != "" && k.Algorithm != sig.Signatures[0].Header.Algorithm {
			continue
		}
		if payload, err = sig.Verify(k.Key); err == nil {
			break
		}
	}
	if payload == nil {
		return bad("the signature matches none of the client's registered keys")
	}
	var c assertionClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return bad("claims are not JSON")
	}
	now := s.now()
	var aud []string
	if json.Unmarshal(c.Aud, &aud) != nil {
		var one string
		_ = json.Unmarshal(c.Aud, &one)
		aud = []string{one}
	}
	skew := now.Add(time.Minute)
	switch {
	case c.Iss != clientID || c.Sub != clientID:
		return bad("iss and sub must be the client_id")
	case !slices.Contains(aud, s.issuer):
		return bad("aud must be the issuer identifier %s", s.issuer)
	case c.Exp == nil || !now.Before(unix(*c.Exp)):
		return bad("expired or without exp")
	case unix(*c.Exp).After(now.Add(MaxAssertionTTL)):
		return bad("exp is more than %s ahead", MaxAssertionTTL)
	case c.Nbf != nil && unix(*c.Nbf).After(skew), c.Iat != nil && unix(*c.Iat).After(skew):
		return bad("not valid yet")
	case c.JTI == "" || len(c.JTI) > 256:
		return bad("jti is required")
	}
	// ponytail: replay memory is per process unless Valkey is configured (iam.Limiter shares it across replicas then).
	if s.jtiSeen.Add(clientID+"\x00"+c.JTI, now) > 1 {
		return bad("jti was already used")
	}
	return nil
}

func unix(f float64) time.Time { return time.Unix(int64(f), 0) }

// clientKeys returns the public keys a Client ID Metadata Document client published (its jwks member) for
// private_key_jwt.
func clientKeys(c Client) (jose.JSONWebKeySet, error) {
	var doc struct {
		JWKS json.RawMessage `json:"jwks"`
	}
	if err := json.Unmarshal(c.Metadata, &doc); err != nil || len(doc.JWKS) == 0 {
		return jose.JSONWebKeySet{}, errors.New("the client metadata has no jwks")
	}
	return iam.ParsePublicJWKS(doc.JWKS)
}

// authenticate authenticates registered client c for the token endpoint: public clients by their client_id alone,
// private_key_jwt clients by their client assertion.
func (s *Server) authenticate(f url.Values, c Client) error {
	switch c.AuthMethod {
	case "none":
		if f.Has("client_assertion") {
			return fmt.Errorf("%w: this client is registered as a public client", errAssertion)
		}
		return nil
	case "private_key_jwt":
		keys, err := clientKeys(c)
		if err != nil {
			return fmt.Errorf("%w: %w", errAssertion, err)
		}
		return s.verifyAssertion(f, c.ID, keys)
	}
	return fmt.Errorf("%w: unsupported client authentication method", errAssertion)
}

// invalidClient answers 401 invalid_client, with a Basic challenge when the client tried Basic authentication.
func invalidClient(w http.ResponseWriter, r *http.Request, desc string) {
	if _, _, basic := r.BasicAuth(); basic { // RFC 6749 §5.2: a 401 to an Authorization header carries a challenge
		w.Header().Set("WWW-Authenticate", `Basic realm="adnek"`)
	}
	tokenError(w, "invalid_client", desc)
}

// clientIDOf returns the client_id a token request names: the client_id parameter, the Basic user or the client
// assertion's sub (they must agree).
func clientIDOf(r *http.Request) (string, bool) {
	ids := []string{r.PostForm.Get("client_id")}
	if u, _, ok := r.BasicAuth(); ok {
		ids = append(ids, u)
	}
	ids = append(ids, assertionSubject(r.PostForm))
	id := ""
	for _, v := range ids {
		switch {
		case v == "":
		case id == "":
			id = v
		case v != id:
			return "", false
		}
	}
	return id, id != ""
}

// agentClient authenticates an agent's OAuth client (iam client.go): private_key_jwt when it registered keys, else
// its client secret by HTTP Basic (client_secret_basic) or in the body (client_secret_post). Every failure answers
// invalid_client and returns false.
func (s *Server) agentClient(w http.ResponseWriter, r *http.Request) (iam.Token, bool) {
	id, ok := clientIDOf(r)
	if !ok || !strings.HasPrefix(id, iam.PrefixClientID) {
		invalidClient(w, r, "client_credentials needs the OAuth client of an agent (client_id adkc_…)")
		return iam.Token{}, false
	}
	t, err := s.d.Agents.AgentClient(r.Context(), id)
	if errors.Is(err, iam.ErrNotFound) {
		invalidClient(w, r, "unknown client")
		return iam.Token{}, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return iam.Token{}, false
	}
	f := r.PostForm
	if t.ClientJWKS != nil {
		keys, err := iam.ParsePublicJWKS(t.ClientJWKS)
		if err == nil {
			err = s.verifyAssertion(f, id, keys)
		}
		if err != nil {
			invalidClient(w, r, err.Error())
			return iam.Token{}, false
		}
		return t, true
	}
	if f.Has("client_assertion") {
		invalidClient(w, r, "this client authenticates with its client secret")
		return iam.Token{}, false
	}
	secret := f.Get("client_secret")
	if _, p, basic := r.BasicAuth(); basic {
		if secret != "" {
			invalidClient(w, r, "send the client secret once: Basic authentication or client_secret, not both")
			return iam.Token{}, false
		}
		if secret, err = url.QueryUnescape(p); err != nil { // RFC 6749 §2.3.1: form-urlencoded before Basic encoding
			secret = p
		}
	}
	if secret == "" || subtle.ConstantTimeCompare([]byte(iam.HashToken(secret)), []byte(t.Hash)) != 1 {
		invalidClient(w, r, "invalid client secret")
		return iam.Token{}, false
	}
	return t, true
}
