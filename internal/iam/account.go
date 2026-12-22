package iam

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/adnek-com/adnek/internal/sites"
)

// One-time link purposes (auth_links.purpose) and lifetimes (§5.4, §5.9).
const (
	LinkSetup         = "setup"          // instance setup wizard while no user exists
	LinkAccountSetup  = "account_setup"  // first credentials of a user created by the CLI (the operator vouches)
	LinkPasswordReset = "password_reset" // reset of an existing password
	LinkEmailVerify   = "email_verify"

	SetupLinkTTL        = 24 * time.Hour // re-printed at every start while no user exists; replaces earlier ones
	AccountSetupLinkTTL = 24 * time.Hour
	PasswordResetTTL    = 30 * time.Minute
	EmailVerifyTTL      = 24 * time.Hour
	// RecentTokenWindow: a password reset or recovery-code login revokes PATs and OAuth grants created this recently (§5.4).
	RecentTokenWindow = 24 * time.Hour
)

func (s *Service) newLink(ctx context.Context, purpose string, userID int64, ttl time.Duration) (string, error) {
	tok := randomToken()
	if err := s.store.CreateLink(ctx, sha(tok), purpose, userID, s.now().Add(ttl)); err != nil {
		return "", err
	}
	return tok, nil
}

func (s *Service) useLink(ctx context.Context, token string, purposes ...string) (string, int64, error) {
	if token == "" {
		return "", 0, ErrLinkInvalid
	}
	p, uid, err := s.store.UseLink(ctx, sha(token), purposes...)
	if errors.Is(err, ErrNotFound) {
		return "", 0, ErrLinkInvalid
	}
	return p, uid, err
}

// User returns a user by id.
func (s *Service) User(ctx context.Context, id int64) (User, error) { return s.store.UserByID(ctx, id) }

// UserByEmail returns a user by (normalised) email.
func (s *Service) UserByEmail(ctx context.Context, email string) (User, error) {
	e, err := NormalizeEmail(email)
	if err != nil {
		return User{}, ErrNotFound
	}
	return s.store.UserByEmail(ctx, e)
}

// SetupRequired reports whether no user exists yet (first start or a token-only install, §5.9).
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	n, err := s.store.CountUsers(ctx)
	return n == 0, err
}

// OrgsExist reports whether any org exists (a token-only install being upgraded: setup creates no org, §5.9).
func (s *Service) OrgsExist(ctx context.Context) (bool, error) {
	n, err := s.store.CountOrgs(ctx)
	return n > 0, err
}

// SetupToken returns a new one-time setup token while no user exists, else "".
func (s *Service) SetupToken(ctx context.Context) (string, error) {
	need, err := s.SetupRequired(ctx)
	if err != nil || !need {
		return "", err
	}
	return s.newLink(ctx, LinkSetup, 0, SetupLinkTTL)
}

// Bootstrap is the first admin (§5.9). Password "" creates a user without credentials (CLI: a setup link follows).
// OrgName (default "Default") and the optional site are created only when no org exists; on an install with orgs
// (upgrade from token-only) the user becomes owner of every org.
type Bootstrap struct {
	Email, Name, Password                         string
	OrgName, SiteName, Domain, Timezone, Currency string
	Preset                                        string // the first website's preset (sites.Presets); "" = blog
}

// BootstrapAdmin creates the first user: verified (the operator vouches), instance admin, owner of the existing
// orgs or of a new one. ErrConflict once any user exists.
func (s *Service) BootstrapAdmin(ctx context.Context, in Bootstrap) (BootstrapResult, error) {
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return BootstrapResult{}, err
	}
	now := s.now()
	u := User{Email: email, Name: strings.TrimSpace(in.Name), Status: "active", EmailVerifiedAt: &now, IsInstanceAdmin: true}
	if in.Password != "" {
		if err := ValidatePassword(in.Password); err != nil {
			return BootstrapResult{}, err
		}
		if u.PasswordHash, err = HashPassword(in.Password); err != nil {
			return BootstrapResult{}, err
		}
	}
	rows := BootstrapRows{User: u, OrgName: strings.TrimSpace(in.OrgName)}
	if rows.OrgName == "" {
		rows.OrgName = "Default"
	}
	if strings.TrimSpace(in.SiteName) != "" {
		site := sites.Site{Name: strings.TrimSpace(in.SiteName), Domain: strings.ToLower(strings.TrimSpace(in.Domain)),
			Timezone: in.Timezone, Currency: strings.ToUpper(in.Currency)}
		if site.Timezone == "" {
			site.Timezone = "UTC"
		}
		if site.Currency == "" {
			site.Currency = "EUR"
		}
		if _, err := time.LoadLocation(site.Timezone); err != nil || site.Domain == "" || !sites.ValidCurrency(site.Currency) {
			return BootstrapResult{}, fmt.Errorf("%w: site needs a domain, an IANA timezone and an ISO 4217 currency", ErrInvalidInput)
		}
		if err := site.ApplyPreset(in.Preset); err != nil {
			return BootstrapResult{}, fmt.Errorf("%w: unknown preset (blog, shop, saas or landing)", ErrInvalidInput)
		}
		rows.Site = &site
	}
	return s.store.Bootstrap(ctx, rows)
}

// CompleteSetup runs the setup wizard: consumes the one-time setup token and bootstraps the first admin.
// Inputs are validated first, so a typo does not burn the token.
func (s *Service) CompleteSetup(ctx context.Context, token string, in Bootstrap) (BootstrapResult, error) {
	if _, err := NormalizeEmail(in.Email); err != nil {
		return BootstrapResult{}, err
	}
	if err := ValidatePassword(in.Password); err != nil {
		return BootstrapResult{}, err
	}
	if _, _, err := s.useLink(ctx, token, LinkSetup); err != nil {
		return BootstrapResult{}, err
	}
	return s.BootstrapAdmin(ctx, in)
}

// RequestPasswordReset returns a reset token (30 min) for email, or "" without error when there is nothing to
// reset: unknown address, disabled user, or no password (passkey-only users cannot add one via reset, §5.4).
func (s *Service) RequestPasswordReset(ctx context.Context, email string) (string, User, error) {
	u, err := s.UserByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) || (err == nil && (u.Status != "active" || u.PasswordHash == "")) {
		return "", User{}, nil
	}
	if err != nil {
		return "", User{}, err
	}
	tok, err := s.newLink(ctx, LinkPasswordReset, u.ID, PasswordResetTTL)
	return tok, u, err
}

// RecoveryLink is the CLI's link for a user (adnek user reset-password / user create): a password reset (30 min)
// if the user has a password, an account setup link (24 h) if the user has no credentials yet; a passkey-only
// user gets ErrForbidden (§5.4: reset never adds a password).
func (s *Service) RecoveryLink(ctx context.Context, userID int64) (token, purpose string, err error) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return "", "", err
	}
	switch {
	case u.PasswordHash != "":
		purpose = LinkPasswordReset
		token, err = s.newLink(ctx, purpose, u.ID, PasswordResetTTL)
	case !u.HasPasskey:
		purpose = LinkAccountSetup
		token, err = s.newLink(ctx, purpose, u.ID, AccountSetupLinkTTL)
	default:
		err = fmt.Errorf("%w: the user signs in with a passkey; reset-password cannot add a password", ErrForbidden)
	}
	return token, purpose, err
}

// ResetPassword consumes a password reset or account setup link and sets the password. A reset signs the user out
// everywhere and revokes PATs and OAuth grants created in the last 24 h (§5.4); it never removes a second factor, so a user with
// TOTP or a passkey still needs it at the next login.
func (s *Service) ResetPassword(ctx context.Context, token, password string) (User, error) {
	if err := ValidatePassword(password); err != nil {
		return User{}, err
	}
	purpose, uid, err := s.useLink(ctx, token, LinkPasswordReset, LinkAccountSetup)
	if err != nil {
		return User{}, err
	}
	u, err := s.store.UserByID(ctx, uid)
	if err != nil {
		return User{}, err
	}
	if u.Status != "active" || (purpose == LinkPasswordReset && u.PasswordHash == "") {
		return User{}, ErrLinkInvalid
	}
	if err := s.SetPassword(ctx, uid, password, 0); err != nil {
		return User{}, err
	}
	return u, s.store.RevokeRecentCredentials(ctx, uid, s.now().Add(-RecentTokenWindow))
}

// EmailVerifyToken returns a verification link token (24 h) for the user's address.
func (s *Service) EmailVerifyToken(ctx context.Context, userID int64) (string, error) {
	return s.newLink(ctx, LinkEmailVerify, userID, EmailVerifyTTL)
}

// ConfirmEmail consumes a verification link and marks the address verified.
func (s *Service) ConfirmEmail(ctx context.Context, token string) (int64, error) {
	_, uid, err := s.useLink(ctx, token, LinkEmailVerify)
	if err != nil {
		return 0, err
	}
	return uid, s.store.MarkEmailVerified(ctx, uid)
}

// UpdateProfile changes the user's display name and locale.
func (s *Service) UpdateProfile(ctx context.Context, userID int64, name, locale string) error {
	return s.store.UpdateUserProfile(ctx, userID, strings.TrimSpace(name), locale)
}

// ListSessions returns the user's active sessions (device list).
func (s *Service) ListSessions(ctx context.Context, userID int64) ([]Session, error) {
	return s.store.ListSessions(ctx, userID)
}

// RevokeSession revokes one of the user's sessions (ErrNotFound for other users' sessions).
func (s *Service) RevokeSession(ctx context.Context, userID, id int64) error {
	return s.store.RevokeUserSession(ctx, userID, id)
}

// ListPasskeys returns the user's passkeys.
func (s *Service) ListPasskeys(ctx context.Context, userID int64) ([]Passkey, error) {
	return s.store.ListPasskeys(ctx, userID)
}

// DeletePasskey removes one of the user's passkeys.
func (s *Service) DeletePasskey(ctx context.Context, userID, id int64) error {
	return s.store.DeletePasskey(ctx, userID, id)
}

// RenamePasskey sets the display name of one of the user's passkeys (1 to 100 characters).
func (s *Service) RenamePasskey(ctx context.Context, userID, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return fmt.Errorf("%w: a passkey name has 1 to 100 characters", ErrInvalidInput)
	}
	return s.store.RenamePasskey(ctx, userID, id, name)
}

// RecoveryCodesLeft returns how many of the user's recovery codes are unused.
func (s *Service) RecoveryCodesLeft(ctx context.Context, userID int64) (int, error) {
	return s.store.CountRecoveryCodes(ctx, userID)
}

// ListTokens returns unrevoked tokens matching f.
func (s *Service) ListTokens(ctx context.Context, f TokenFilter) ([]Token, error) {
	return s.store.ListTokens(ctx, f)
}

// RevokePersonalToken revokes one of the user's PATs (ErrNotFound for other users' tokens).
func (s *Service) RevokePersonalToken(ctx context.Context, userID, id int64) error {
	return s.store.RevokePersonalToken(ctx, userID, id)
}

// checkTOTP verifies a TOTP code of u and consumes its time step (replay protection).
func (s *Service) checkTOTP(ctx context.Context, u User, code string) (bool, error) {
	if u.TOTPSecretEnc == nil || s.sealer == nil {
		return false, nil
	}
	secret, err := s.sealer.Open(u.TOTPSecretEnc, SealedIn(totpColumn, u.ID))
	if err != nil {
		return false, err
	}
	step, ok := VerifyTOTP(string(secret), code, s.now())
	if !ok {
		return false, nil
	}
	return s.store.ConsumeTOTPStep(ctx, u.ID, step)
}

// ReauthPassword re-verifies the session's user for step-up (§5.5) and rotates the session with auth_time now:
// the password, plus a TOTP code when the user has TOTP. A user whose only second factor is a passkey must use
// ReauthPasskey. Failures count towards the login limits.
func (s *Service) ReauthPassword(ctx context.Context, old Session, password, code string, c Client) (NewSession, error) {
	now := s.now()
	u, err := s.store.UserByID(ctx, old.UserID)
	if err != nil {
		return NewSession{}, err
	}
	acct, second := accountKey(u.Email, c), "2fa:"+itoa(u.ID)
	if ra, blocked := s.secondFactor.Blocked(second, now); blocked {
		return NewSession{}, &RateLimitError{RetryAfter: ra}
	}
	// Each check counts before it runs (Try) and is given back when it passes, so parallel guesses cannot pass the
	// limits together.
	if ra, ok := s.loginAccount.Try(acct, now); !ok {
		return NewSession{}, &RateLimitError{RetryAfter: ra}
	}
	hash := u.PasswordHash
	if hash == "" {
		hash = dummyHash
	}
	ok, _, err := CheckPassword(hash, password)
	if err != nil {
		s.loginAccount.Give(acct, now)
		return NewSession{}, err
	}
	if !ok || u.PasswordHash == "" || u.Status != "active" {
		return NewSession{}, ErrInvalidCredentials
	}
	s.loginAccount.Give(acct, now)
	aal := uint8(1)
	switch {
	case u.TOTPSecretEnc != nil:
		if ra, ok := s.secondFactor.Try(second, now); !ok {
			return NewSession{}, &RateLimitError{RetryAfter: ra}
		}
		ok, err := s.checkTOTP(ctx, u, code)
		if err != nil {
			s.secondFactor.Give(second, now)
			return NewSession{}, err
		}
		if !ok {
			return NewSession{}, ErrInvalidCredentials
		}
		s.secondFactor.Give(second, now)
		aal = 2
	case u.HasPasskey:
		return NewSession{}, fmt.Errorf("%w: confirm with your passkey", ErrInvalidInput)
	}
	return s.RotateSession(ctx, old, aal, true, c)
}

// ReauthPasskey re-verifies the session's user with a passkey assertion and rotates the session (AAL 2).
func (s *Service) ReauthPasskey(ctx context.Context, old Session, sd webauthn.SessionData,
	resp *protocol.ParsedCredentialAssertionData, c Client) (NewSession, error) {
	u, err := s.verifyPasskey(ctx, sd, resp)
	if err != nil {
		return NewSession{}, err
	}
	if u.ID != old.UserID {
		return NewSession{}, ErrInvalidCredentials
	}
	return s.RotateSession(ctx, old, 2, true, c)
}

// SealState encrypts WebAuthn ceremony state for the client to carry from begin to finish (no server-side
// storage; AES-GCM authenticated with the secret key, expiry enforced by go-webauthn).
// ponytail: a sealed login state can be replayed with the same assertion until it expires (5 min); store used
// challenges if that ever matters (an attacker would need the TLS-protected assertion).
func (s *Service) SealState(sd *webauthn.SessionData) (string, error) {
	if s.sealer == nil {
		return "", ErrDisabled
	}
	b, err := json.Marshal(sd)
	if err != nil {
		return "", err
	}
	enc, err := s.sealer.Seal(b, webauthnState)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(enc), nil
}

// OpenState decrypts a state from SealState; tampered or foreign states are ErrInvalidCredentials.
func (s *Service) OpenState(state string) (webauthn.SessionData, error) {
	var sd webauthn.SessionData
	if s.sealer == nil {
		return sd, ErrDisabled
	}
	enc, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		return sd, ErrInvalidCredentials
	}
	b, err := s.sealer.Open(enc, webauthnState)
	if err != nil || json.Unmarshal(b, &sd) != nil {
		return sd, ErrInvalidCredentials
	}
	return sd, nil
}

// PasskeysEnabled reports whether passkeys are configured (RP id and secret key).
func (s *Service) PasskeysEnabled() bool { return s.wa != nil && s.sealer != nil }

// TOTPEnabled reports whether TOTP is configured (secret key).
func (s *Service) TOTPEnabled() bool { return s.sealer != nil }
