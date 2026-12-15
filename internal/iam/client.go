package iam

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/go-jose/go-jose/v4"

	"github.com/adnek-com/adnek/internal/authz"
)

// Agents' OAuth clients (MCP concept §5, P4; the MCP extension "OAuth Client Credentials"): a headless agent gets
// short-lived access tokens from /oauth/token with grant_type client_credentials instead of holding a long-lived adks_
// token. Its client is an api_tokens row of the agent's service account, so it has exactly a token's scopes, sites,
// restrictions, expiry and revocation, and resolves to the same principal (supervision, allowed networks, write mode).
// It authenticates with private_key_jwt against the public keys it registered (ClientJWKS) or with a client secret
// (Hash is its SHA-256); the row itself is never a bearer token.

// PrefixClientID starts the client_id of an agent's OAuth client. Client IDs are not secret.
const PrefixClientID = "adkc_"

// ClientAlgs are the JWS algorithms a client assertion may be signed with (the registered keys' types decide which).
var ClientAlgs = []jose.SignatureAlgorithm{jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.EdDSA}

const maxClientKeys = 10

// ParsePublicJWKS parses a JWK Set of 1-10 public signing keys: RSA of at least 2048 bits, EC P-256 or P-384, or
// Ed25519, with an alg (if set) from ClientAlgs. Private key material is rejected, so a pasted private key is never
// stored.
func ParsePublicJWKS(raw []byte) (jose.JSONWebKeySet, error) {
	var set jose.JSONWebKeySet
	bad := func(format string, a ...any) (jose.JSONWebKeySet, error) {
		return jose.JSONWebKeySet{}, fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, a...))
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return bad("jwks: not a JWK Set (%v)", err)
	}
	if len(set.Keys) == 0 || len(set.Keys) > maxClientKeys {
		return bad("jwks: needs 1-%d keys", maxClientKeys)
	}
	for i, k := range set.Keys {
		if !k.Valid() || !k.IsPublic() {
			return bad("jwks: key %d is not a valid public key (never paste a private key)", i)
		}
		if k.Use != "" && k.Use != "sig" {
			return bad("jwks: key %d is not a signing key (use %q)", i, k.Use)
		}
		if k.Algorithm != "" && !slices.Contains(ClientAlgs, jose.SignatureAlgorithm(k.Algorithm)) {
			return bad("jwks: key %d: algorithm %s is not supported", i, k.Algorithm)
		}
		switch pk := k.Key.(type) {
		case *rsa.PublicKey:
			if pk.N.BitLen() < 2048 {
				return bad("jwks: key %d: RSA keys need at least 2048 bits", i)
			}
		case *ecdsa.PublicKey:
			if n := pk.Curve.Params().Name; n != "P-256" && n != "P-384" {
				return bad("jwks: key %d: curve %s is not supported (P-256 or P-384)", i, n)
			}
		case ed25519.PublicKey:
		default:
			return bad("jwks: key %d: this key type is not supported", i)
		}
	}
	return set, nil
}

// newClientSecret returns a client secret: 256 random bits. It is not in the token format, so it can never be presented
// as a bearer token.
func newClientSecret() string { return rand.Text() + rand.Text() }

// createAgentClient stores t as the OAuth client of an agent: a new client_id, and either the public keys jwks
// (private_key_jwt) or a client secret, returned once.
func (s *Service) createAgentClient(ctx context.Context, t Token, jwks []byte) (string, Token, error) {
	secret, keys, err := clientCredential(jwks)
	if err != nil {
		return "", Token{}, err
	}
	t.OAuthClientID = PrefixClientID + rand.Text()
	t.Hash, t.Last4, t.ClientJWKS = HashToken(secret), t.OAuthClientID[len(t.OAuthClientID)-4:], keys
	t, err = s.store.CreateToken(ctx, t)
	if err != nil {
		return "", Token{}, err
	}
	if keys != nil {
		secret = ""
	}
	return secret, t, nil
}

// clientCredential returns a new secret, and the normalised public keys of jwks if given (the secret is then a random
// value nobody holds).
func clientCredential(jwks []byte) (string, []byte, error) {
	secret := newClientSecret()
	if jwks == nil {
		return secret, nil, nil
	}
	set, err := ParsePublicJWKS(jwks)
	if err != nil {
		return "", nil, err
	}
	keys, err := json.Marshal(set)
	return secret, keys, err
}

// RotateAgentClient gives the OAuth client t (found among a service account's tokens by the caller) a new client secret,
// returned once, or with jwks new public keys; the client_id stays. Access tokens issued before stop working, as for a
// revoked client. Only by an actor whose role is at least the account's (as for creating one).
func (s *Service) RotateAgentClient(ctx context.Context, actor authz.Principal, t Token, jwks []byte) (string, Token, error) {
	if t.OAuthClientID == "" || t.ServiceAccountID == 0 {
		return "", Token{}, fmt.Errorf("%w: not an OAuth client", ErrInvalidInput)
	}
	sa, err := s.store.ServiceAccountByID(ctx, t.OrgID, t.ServiceAccountID)
	if err != nil {
		return "", Token{}, err
	}
	if !canAssign(actor, t.OrgID, sa.Role) {
		return "", Token{}, ErrForbidden
	}
	secret, keys, err := clientCredential(jwks)
	if err != nil {
		return "", Token{}, err
	}
	if err := s.store.RotateClientCredential(ctx, t.OrgID, t.ID, HashToken(secret), keys); err != nil {
		return "", Token{}, err
	}
	t.Hash, t.ClientJWKS = HashToken(secret), keys
	if keys != nil {
		secret = ""
	}
	return secret, t, nil
}

// AgentClient returns the OAuth client clientID of an agent in any state (the token endpoint authenticates it; the
// caller checks revocation and expiry through AgentClientPrincipal). ErrNotFound for unknown ids.
func (s *Service) AgentClient(ctx context.Context, clientID string) (Token, error) {
	t, err := s.store.TokenByClientID(ctx, clientID)
	if err != nil {
		return Token{}, err
	}
	if t.OAuthClientID != clientID || !t.Agent {
		return Token{}, ErrNotFound
	}
	return t, nil
}

// AgentClientPrincipal is the principal of the agent's OAuth client id of org, exactly as VerifyToken resolves the
// agent's adks_ tokens: revoked, expired or orphaned clients are ErrUnauthenticated, a suspended agent
// ErrAgentUnsupervised, a request from outside its allowed networks (WithClientIP) ErrNetworkNotAllowed. Cred.ClientID
// is the client_id (audit). It also returns the client as stored now, so a caller can tell a rotated credential.
func (s *Service) AgentClientPrincipal(ctx context.Context, orgID uint32, id int64) (authz.Principal, Token, error) {
	t, err := s.store.TokenByID(ctx, orgID, id)
	if errors.Is(err, ErrNotFound) {
		return authz.Principal{}, Token{}, ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, Token{}, err
	}
	if t.OAuthClientID == "" || !t.Agent || t.OrgID != orgID {
		return authz.Principal{}, Token{}, ErrUnauthenticated
	}
	if t.AllowedCIDRs != nil && !inPrefixes(t.AllowedCIDRs, clientIPFrom(ctx)) {
		return authz.Principal{}, Token{}, ErrNetworkNotAllowed
	}
	p, err := s.tokenPrincipal(ctx, t, PrefixService)
	if err != nil {
		return p, Token{}, err // a suspended agent's identity (tokenPrincipal), else zero
	}
	p.Cred.ClientID = t.OAuthClientID
	return p, t, nil
}
