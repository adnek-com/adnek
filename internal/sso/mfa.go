package sso

import (
	"slices"
	"strings"
)

// How far a connection trusts the IdP for two-step verification. An SSO session is AAL 2 (it satisfies
// the org's "Require two-step verification") when:
//
//	MFAEvidence  the IdP's signed answer says a second factor was used (default)
//	MFATrust     always: the owner states that the IdP enforces two-step verification for everyone it signs in
//	MFARequire   the IdP's answer says so; a sign-in without that evidence is rejected (code "mfa")
const (
	MFAEvidence = "evidence"
	MFATrust    = "trust"
	MFARequire  = "require"
)

// mfaAMR are OIDC amr values (RFC 8176 and common IdP extensions) that mean a second factor or a key bound to the
// device was used.
var mfaAMR = []string{"mfa", "otp", "hwk", "swk", "fido", "sms", "sc", "fpt", "face", "iris"}

// mfaContexts are acr / AuthnContextClassRef values that mean two-step verification. Owners add their IdP's own
// values per connection (MFAValues).
var mfaContexts = []string{
	"http://schemas.microsoft.com/claims/multipleauthn", // Entra ID, ADFS (also in Entra's authnmethodsreferences attribute)
	"https://refeds.org/profile/mfa",                    // REFEDS MFA profile (Shibboleth, Keycloak, OIDC acr too)
	"urn:oasis:names:tc:SAML:2.0:ac:classes:MobileTwoFactorContract",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:MobileTwoFactorUnregistered",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:TimeSyncToken",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:Smartcard",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:SmartcardPKI",
}

// checkMFA validates the trust mode and the extra evidence values.
func checkMFA(mode string, values []string) (string, []string, error) {
	if mode == "" {
		mode = MFAEvidence
	}
	if mode != MFAEvidence && mode != MFATrust && mode != MFARequire {
		return "", nil, invalid("two-step trust must be evidence, trust or require")
	}
	out := []string{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || slices.Contains(out, v) {
			continue
		}
		if len(v) > 512 || strings.ContainsAny(v, " \t\n") {
			return "", nil, invalid("%q is not an authentication context value", v)
		}
		out = append(out, v)
	}
	if len(out) > 20 {
		return "", nil, invalid("at most 20 authentication context values")
	}
	return mode, out, nil
}

// mfaEvidence returns the first statement of the IdP that proves two-step verification ("" = none): amr values
// (OIDC amr, Entra's SAML authnmethodsreferences) and authentication contexts (OIDC acr, SAML AuthnContextClassRef).
func mfaEvidence(c Connection, kind string, amr, contexts []string) string {
	for _, m := range amr {
		if slices.Contains(mfaAMR, m) || slices.Contains(mfaContexts, m) || slices.Contains(c.MFAValues, m) {
			return "amr:" + m
		}
	}
	for _, a := range contexts {
		if slices.Contains(mfaContexts, a) || slices.Contains(c.MFAValues, a) {
			return kind + ":" + a
		}
	}
	return ""
}

// applyMFA sets the identity's assurance level from its evidence and the connection's trust mode; in require mode a
// sign-in without evidence fails.
func applyMFA(c Connection, id *Identity) error {
	id.AAL = 1
	switch {
	case c.MFATrust == MFATrust, id.MFA != "":
		id.AAL = 2
	case c.MFATrust == MFARequire:
		return fail("mfa", nil)
	}
	return nil
}
