package iam

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/adnek-com/adnek/internal/authz"
)

// Timeouts and limits (§5.1, §5.4, §5.5, §6.1).
const (
	SessionIdle        = 24 * time.Hour
	SessionMax         = 14 * 24 * time.Hour
	LoginAttemptTTL    = 5 * time.Minute
	AttemptMaxFailures = 5
	InvitationTTL      = 7 * 24 * time.Hour
	InvitationMaxTTL   = 30 * 24 * time.Hour
	TokenDefaultTTL    = 90 * 24 * time.Hour
)

// Config configures the Service. Everything is optional: without SecretKey TOTP is disabled, without
// RPID passkeys are (both return ErrDisabled), so the CLI can use the Service for migrations.
type Config struct {
	SecretKey []byte // 32-byte root key (ADNEK_SECRET_KEY)
	// PreviousKey (ADNEK_SECRET_KEY_PREVIOUS) still opens secrets sealed before a key rotation.
	PreviousKey []byte
	RPID        string   // WebAuthn relying party id: the host of ADNEK_BASE_URL
	RPOrigins   []string // e.g. https://analytics.example.com
	Issuer      string   // TOTP issuer and RP display name; default "adnek"
}

// Service implements IAM use cases over a Store.
type Service struct {
	store  Store
	sealer *Sealer
	wa     *webauthn.WebAuthn
	issuer string
	now    func() time.Time

	loginAccount *Limiter // password failures per account and client address (/64): 5 / 15 min
	loginIP      *Limiter // password failures per IP (/64): 30 / 15 min
	secondFactor *Limiter // second-factor failures per account: 10 / hour (across IPs and attempts)
	loginAlert   *Limiter // password failures per account: the owner is emailed at the 10th in an hour
	loginPoW     *Limiter // password failures per account across addresses: a proof of work after 10 in 15 min (pow.go)
	powUsed      *Limiter // nonces of used proof-of-work challenges (replay guard)
	powKey       []byte   // MAC key of proof-of-work challenges
}

// New returns a Service.
func New(store Store, cfg Config) (*Service, error) {
	s := &Service{
		store: store, issuer: cfg.Issuer, now: time.Now,
		loginAccount: NewLimiter("login_account", 5, 15*time.Minute),
		loginIP:      NewLimiter("login_ip", 30, 15*time.Minute),
		secondFactor: NewLimiter("second_factor", 10, time.Hour),
		loginAlert:   NewLimiter("login_alert", AlertPasswordFailures, time.Hour),
		loginPoW:     NewLimiter("login_pow", PoWFreeFailures, PoWWindow),
		powUsed:      NewLimiter("pow_used", 1, PoWChallengeTTL),
		powKey:       powKeyFrom(cfg.SecretKey),
	}
	if s.issuer == "" {
		s.issuer = "adnek"
	}
	if cfg.SecretKey != nil {
		var err error
		if s.sealer, err = NewSealer(cfg.SecretKey, cfg.PreviousKey); err != nil {
			return nil, err
		}
	}
	if cfg.RPID != "" {
		wa, err := webauthn.New(&webauthn.Config{
			RPID: cfg.RPID, RPDisplayName: s.issuer, RPOrigins: cfg.RPOrigins,
			AuthenticatorSelection: protocol.AuthenticatorSelection{
				ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
				UserVerification: protocol.VerificationRequired,
			},
			Timeouts: webauthn.TimeoutsConfig{ // enforced: the sealed ceremony state expires with them
				Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: 5 * time.Minute, TimeoutUVD: 5 * time.Minute},
				Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: 5 * time.Minute, TimeoutUVD: 5 * time.Minute},
			},
		})
		if err != nil {
			return nil, fmt.Errorf("iam: webauthn: %w", err)
		}
		s.wa = wa
	}
	return s, nil
}

// RateLimitError is returned when a brute-force limit is reached (429 + Retry-After).
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return "iam: too many attempts, retry after " + e.RetryAfter.String()
}

// AlertPasswordFailures is the number of failed passwords per account and hour after which its owner is emailed (§5.6).
const AlertPasswordFailures = 10

// AlertError wraps a sign-in failure the account owner must be told about by email (§5.6): the AlertPasswordFailures-th
// failed password in an hour, or a second-factor lockout (the password was right). errors.Is and errors.As see the
// wrapped error, so callers that ignore the alert answer as before.
type AlertError struct {
	Err          error
	UserID       int64
	SecondFactor bool
}

func (e *AlertError) Error() string { return e.Err.Error() }
func (e *AlertError) Unwrap() error { return e.Err }

// Client describes the caller of an auth endpoint. UserAgent must already be reduced to browser + OS family.
type Client struct {
	IP        netip.Addr
	UserAgent string
}

// NewSession is a freshly created session and its cookie value (shown once, stored hashed).
type NewSession struct {
	Cookie  string
	Session Session
}

// NormalizeEmail trims and lower-cases an address and rejects anything that is not a bare address.
func NormalizeEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > 254 {
		return "", fmt.Errorf("%w: invalid email address", ErrInvalidInput)
	}
	return s, nil
}

// MaskEmail keeps the first character of the local part and the domain: alice@example.com is a***@example.com.
// Callers without members:read see members' addresses only like this.
func MaskEmail(s string) string {
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" {
		return "***"
	}
	r := []rune(local)
	return string(r[0]) + "***@" + domain
}

// NewUser is the input of CreateUser. Verified is for users created by setup, CLI or env (the operator vouches)
// and after an emailed code; Password "" creates a passkey/SSO-only user.
type NewUser struct {
	Email, Name, Password string
	Verified              bool
}

// CreateUser creates a user. ErrConflict if the email is taken.
func (s *Service) CreateUser(ctx context.Context, in NewUser) (User, error) {
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return User{}, err
	}
	u := User{Email: email, Name: strings.TrimSpace(in.Name), Status: "active"}
	if in.Password != "" {
		if err := ValidatePassword(in.Password); err != nil {
			return User{}, err
		}
		if u.PasswordHash, err = HashPassword(in.Password); err != nil {
			return User{}, err
		}
	}
	if in.Verified {
		now := s.now()
		u.EmailVerifiedAt = &now
	}
	return s.store.CreateUser(ctx, u)
}

// VerifyEmail marks the user's address as verified.
func (s *Service) VerifyEmail(ctx context.Context, userID int64) error {
	return s.store.MarkEmailVerified(ctx, userID)
}

// SetPassword sets a new password and signs out every other session of the user (§5.5).
func (s *Service) SetPassword(ctx context.Context, userID int64, password string, keepSessionID int64) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	if err := s.store.SetPasswordHash(ctx, userID, h); err != nil {
		return err
	}
	return s.store.RevokeUserSessions(ctx, userID, keepSessionID)
}

// LoginResult is the outcome of the password step: a session, or a login-attempt token when a second factor
// is required (no session before the second factor, §5.1).
type LoginResult struct {
	Session      *NewSession
	AttemptToken string
	Methods      []string // second factors the user can use: passkey, totp, recovery_code
}

// accountKey is the login-failure key of an account (§5.6): the address plus the client address (IPv6 /64).
func accountKey(email string, c Client) string { return "acct:" + email + "|" + IPKey(c.IP) }

// LoginPassword runs the password step. Unknown emails, wrong passwords and disabled users all return
// ErrInvalidCredentials after the same amount of hashing work. pow is the caller's proof of work ("" if none): after
// PoWFreeFailures failures for the account from any address it must solve a challenge (*PoWRequiredError, pow.go).
func (s *Service) LoginPassword(ctx context.Context, email, password string, c Client, pow string) (LoginResult, error) {
	now := s.now()
	email = strings.ToLower(strings.TrimSpace(email))
	// The account counter is per account and client address, so failures from other addresses never lock the owner
	// out (an anonymous attacker could otherwise keep any account blocked); loginAlert counts per account only, and
	// loginPoW per account makes guessing from many addresses cost a proof of work instead of locking anyone out.
	acct, ipk, pk := accountKey(email, c), "ip:"+IPKey(c.IP), powKey(email)
	// The limits count the attempt before the password is checked (Try), so a burst of parallel guesses cannot pass
	// them together; a success or an internal error gives the attempt back.
	if _, free := s.loginPoW.Try(pk, now); !free {
		if err := s.checkPoW(email, pow, s.loginPoW.Count(pk, now), now); err != nil {
			return LoginResult{}, err
		}
		s.loginPoW.Add(pk, now) // past the free failures every attempt counts, so the difficulty keeps growing
	}
	if ra, ok := s.loginAccount.Try(acct, now); !ok {
		s.loginPoW.Give(pk, now)
		return LoginResult{}, &RateLimitError{RetryAfter: ra}
	}
	if ra, ok := s.loginIP.Try(ipk, now); !ok {
		s.loginAccount.Give(acct, now)
		s.loginPoW.Give(pk, now)
		return LoginResult{}, &RateLimitError{RetryAfter: ra}
	}
	refund := func() { s.loginAccount.Give(acct, now); s.loginIP.Give(ipk, now); s.loginPoW.Give(pk, now) }
	u, err := s.store.UserByEmail(ctx, email)
	if err != nil && !errors.Is(err, ErrNotFound) {
		refund()
		return LoginResult{}, err
	}
	fail := func() (LoginResult, error) {
		if u.ID != 0 && u.Status == "active" && s.loginAlert.Add("acct:"+email, now) == AlertPasswordFailures {
			return LoginResult{}, &AlertError{Err: ErrInvalidCredentials, UserID: u.ID}
		}
		return LoginResult{}, ErrInvalidCredentials
	}
	hash := u.PasswordHash
	if hash == "" {
		hash = dummyHash
	}
	ok, rehash, err := CheckPassword(hash, password)
	if err != nil {
		refund()
		return LoginResult{}, err
	}
	if !ok || u.PasswordHash == "" || u.Status != "active" {
		return fail()
	}
	s.loginAccount.Reset(acct)
	s.loginPoW.Reset(pk)
	s.loginIP.Give(ipk, now)
	if rehash {
		if h, err := HashPassword(password); err == nil {
			_ = s.store.SetPasswordHash(ctx, u.ID, h) // best effort; the old hash keeps working
		}
	}
	if !u.HasSecondFactor() {
		ns, err := s.startSession(ctx, u.ID, "password", 1, time.Time{}, c)
		return LoginResult{Session: &ns}, err
	}
	tok := randomToken()
	if err := s.store.CreateLoginAttempt(ctx, sha(tok), u.ID, now.Add(LoginAttemptTTL)); err != nil {
		return LoginResult{}, err
	}
	res := LoginResult{AttemptToken: tok}
	if u.HasPasskey {
		res.Methods = append(res.Methods, "passkey")
	}
	if u.TOTPSecretEnc != nil {
		res.Methods = append(res.Methods, "totp")
	}
	res.Methods = append(res.Methods, "recovery_code")
	return res, nil
}

// LoginTOTP completes a login attempt with a TOTP code.
func (s *Service) LoginTOTP(ctx context.Context, attemptToken, code string, c Client) (NewSession, error) {
	return s.completeAttempt(ctx, attemptToken, c, func(u User) (bool, error) { return s.checkTOTP(ctx, u, code) })
}

// LoginRecoveryCode completes a login attempt with a recovery code. Like a password reset (§5.4) it signs out every
// other session and revokes PATs and OAuth grants created in the last 24 h; the caller notifies the user.
func (s *Service) LoginRecoveryCode(ctx context.Context, attemptToken, code string, c Client) (NewSession, error) {
	return s.completeAttempt(ctx, attemptToken, c, func(u User) (bool, error) {
		ok, err := s.store.UseRecoveryCode(ctx, u.ID, hashRecoveryCode(code))
		if ok && err == nil {
			err = s.store.RevokeUserSessions(ctx, u.ID, 0)
		}
		if ok && err == nil {
			err = s.store.RevokeRecentCredentials(ctx, u.ID, s.now().Add(-RecentTokenWindow))
		}
		return ok, err
	})
}

// completeAttempt enforces the second-factor limits: 5 tries per attempt and 10 failures per hour per account. Both
// count the try before the factor is checked (an atomic row update and Limiter.Try), so parallel guesses with one
// attempt token cannot pass them together, and only the request that deletes the attempt gets the session.
func (s *Service) completeAttempt(ctx context.Context, attemptToken string, c Client, verify func(User) (bool, error)) (NewSession, error) {
	now := s.now()
	h := sha(attemptToken)
	a, err := s.store.TryLoginAttempt(ctx, h, AttemptMaxFailures)
	if errors.Is(err, ErrNotFound) {
		return NewSession{}, ErrUnauthenticated
	}
	if err != nil {
		return NewSession{}, err
	}
	key := "2fa:" + itoa(a.UserID)
	if ra, ok := s.secondFactor.Try(key, now); !ok {
		return NewSession{}, &RateLimitError{RetryAfter: ra}
	}
	u, err := s.store.UserByID(ctx, a.UserID)
	if err != nil {
		s.secondFactor.Give(key, now)
		return NewSession{}, err
	}
	ok, err := verify(u)
	if err != nil {
		s.secondFactor.Give(key, now)
		return NewSession{}, err
	}
	if !ok || u.Status != "active" {
		res := ErrInvalidCredentials
		if a.Failures >= AttemptMaxFailures {
			_ = s.store.DeleteLoginAttempt(ctx, h)
			res = &RateLimitError{}
		}
		// A lockout (this attempt or the hourly limit) after a correct password: tell the owner (§5.6). At most about
		// twice an hour, since the account allows 10 failures per hour.
		if a.Failures >= AttemptMaxFailures || s.secondFactor.Count(key, now) == 10 {
			return NewSession{}, &AlertError{Err: res, UserID: u.ID, SecondFactor: true}
		}
		return NewSession{}, res
	}
	s.secondFactor.Give(key, now)
	if err := s.store.DeleteLoginAttempt(ctx, h); errors.Is(err, ErrNotFound) {
		return NewSession{}, ErrUnauthenticated // a parallel request completed or used up the attempt first
	} else if err != nil {
		return NewSession{}, err
	}
	return s.startSession(ctx, u.ID, "password", 2, time.Time{}, c)
}

// startSession creates a session; authTime zero means now.
func (s *Service) startSession(ctx context.Context, userID int64, method string, aal uint8, authTime time.Time, c Client) (NewSession, error) {
	now := s.now()
	if authTime.IsZero() {
		authTime = now
	}
	cookie := randomToken()
	sess, err := s.store.CreateSession(ctx, Session{
		TokenHash: sha(cookie), UserID: userID, AuthMethod: method, AAL: aal, AuthTime: authTime,
		ExpiresAt: now.Add(SessionMax), IPPrefix: ipPrefix(c.IP), UserAgent: c.UserAgent,
	})
	if err != nil {
		return NewSession{}, err
	}
	return NewSession{Cookie: cookie, Session: sess}, nil
}

// StartSSOSession signs a user in after a verified SSO login: a normal session with auth_method sso
// bound to the connection, so authz can tell an SSO session of the org from a password one. authTime is the IdP's
// auth_time (zero = now), so step-up asks for a fresh IdP sign-in when the IdP session is old.
func (s *Service) StartSSOSession(ctx context.Context, userID, connectionID int64, aal uint8, authTime time.Time, mfa string, c Client) (NewSession, error) {
	now := s.now()
	if authTime.IsZero() || authTime.After(now) {
		authTime = now
	}
	cookie := randomToken()
	sess, err := s.store.CreateSession(ctx, Session{
		TokenHash: sha(cookie), UserID: userID, AuthMethod: "sso", AAL: aal, AuthTime: authTime,
		ExpiresAt: now.Add(SessionMax), IPPrefix: ipPrefix(c.IP), UserAgent: c.UserAgent, SSOConnectionID: connectionID, IDPMFA: mfa,
		AALFromIdP: aal >= 2,
	})
	if err != nil {
		return NewSession{}, err
	}
	return NewSession{Cookie: cookie, Session: sess}, nil
}

// AuthenticateSession resolves a session cookie to a principal (global idle and absolute timeouts; per-org
// timeouts are applied by authz.Decide from Principal.OrgActivity). Bumps last_seen_at at most once per minute.
// ponytail: four small indexed queries; P2 folds them into the auth_load_principal function (§4.3).
func (s *Service) AuthenticateSession(ctx context.Context, cookie string) (authz.Principal, Session, error) {
	if cookie == "" {
		return authz.Principal{}, Session{}, ErrUnauthenticated
	}
	sess, err := s.store.SessionByHash(ctx, sha(cookie))
	if errors.Is(err, ErrNotFound) {
		return authz.Principal{}, Session{}, ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, Session{}, err
	}
	now := s.now()
	if sess.RevokedAt != nil || !now.Before(sess.ExpiresAt) || now.Sub(sess.LastSeenAt) > SessionIdle {
		return authz.Principal{}, Session{}, ErrUnauthenticated
	}
	u, err := s.store.UserByID(ctx, sess.UserID)
	if err != nil {
		return authz.Principal{}, Session{}, err
	}
	if u.Status != "active" {
		return authz.Principal{}, Session{}, ErrUnauthenticated
	}
	grants, pols, err := s.store.UserGrants(ctx, u.ID)
	if err != nil {
		return authz.Principal{}, Session{}, err
	}
	act, err := s.store.SessionOrgActivity(ctx, sess.ID)
	if err != nil {
		return authz.Principal{}, Session{}, err
	}
	if err := s.store.TouchSession(ctx, sess.ID); err != nil {
		return authz.Principal{}, Session{}, err
	}
	return authz.Principal{
		Kind: authz.KindUser, UserID: u.ID, Cred: authz.Credential{Type: authz.CredSession, ID: sess.ID},
		AuthMethod: sess.AuthMethod, AAL: sessionAAL(sess, u), AuthTime: sess.AuthTime,
		Grants: grants, Policies: pols, OrgActivity: act, InstanceAdmin: u.IsInstanceAdmin, SSOOrgID: sess.SSOOrgID,
		MFAOrgID: mfaOrg(sess),
	}, sess, nil
}

// sessionAAL is the session's assurance level now: an AAL 2 from a local factor lasts only while the user still has a
// second factor (removing the last one downgrades every session, as for PATs); an IdP-asserted one is the IdP's.
func sessionAAL(s Session, u User) uint8 {
	if s.AAL >= 2 && !s.AALFromIdP && !u.HasSecondFactor() {
		return 1
	}
	return s.AAL
}

// mfaOrg is the only org an SSO-asserted AAL 2 counts for (SEC-02): the IdP and the connection's trust setting are
// that org's to decide, not every other org of the user. 0 = the AAL holds everywhere.
func mfaOrg(s Session) uint32 {
	if s.AALFromIdP && s.AAL >= 2 {
		if s.SSOOrgID == 0 { // connection deleted: no org vouches for it any more
			return ^uint32(0)
		}
		return s.SSOOrgID
	}
	return 0
}

// TouchOrg records activity of a session in an org (call after an allowed request to that org).
func (s *Service) TouchOrg(ctx context.Context, sessionID int64, orgID uint32) error {
	return s.store.TouchSessionOrg(ctx, sessionID, orgID)
}

// RotateSession replaces old with a new session id (step-up, MFA enrolment; §5.5 no fixation). reauth sets
// auth_time to now; aal is the new assurance level. The absolute expiry stays that of the original login.
func (s *Service) RotateSession(ctx context.Context, old Session, aal uint8, reauth bool, c Client) (NewSession, error) {
	authTime := old.AuthTime
	if reauth {
		authTime = s.now()
	}
	cookie := randomToken()
	sess, err := s.store.CreateSession(ctx, Session{
		TokenHash: sha(cookie), UserID: old.UserID, AuthMethod: old.AuthMethod, AAL: aal, AuthTime: authTime,
		ExpiresAt: old.ExpiresAt, IPPrefix: ipPrefix(c.IP), UserAgent: c.UserAgent, SSOConnectionID: old.SSOConnectionID,
		IDPMFA: old.IDPMFA,
	})
	if err != nil {
		return NewSession{}, err
	}
	if err := s.store.RevokeSession(ctx, old.ID); err != nil {
		return NewSession{}, err
	}
	return NewSession{Cookie: cookie, Session: sess}, nil
}

// Logout revokes one session.
func (s *Service) Logout(ctx context.Context, sessionID int64) error {
	return s.store.RevokeSession(ctx, sessionID)
}

// RevokeOtherSessions signs the user out everywhere except keepSessionID (0 = everywhere).
func (s *Service) RevokeOtherSessions(ctx context.Context, userID, keepSessionID int64) error {
	return s.store.RevokeUserSessions(ctx, userID, keepSessionID)
}

// BeginTOTP returns a new secret and its otpauth URI; nothing is stored until ConfirmTOTP.
func (s *Service) BeginTOTP(u User) (secret, uri string, err error) {
	if s.sealer == nil {
		return "", "", ErrDisabled
	}
	secret = NewTOTPSecret()
	return secret, TOTPURI(s.issuer, u.Email, secret), nil
}

// ConfirmTOTP stores the secret once the user proved possession with a valid code.
func (s *Service) ConfirmTOTP(ctx context.Context, userID int64, secret, code string) error {
	if s.sealer == nil {
		return ErrDisabled
	}
	step, ok := VerifyTOTP(secret, code, s.now())
	if !ok {
		return ErrInvalidCredentials
	}
	enc, err := s.sealer.Seal([]byte(secret), SealedIn(totpColumn, userID))
	if err != nil {
		return err
	}
	return s.store.SetTOTP(ctx, userID, enc, step)
}

// DisableTOTP removes the TOTP secret.
func (s *Service) DisableTOTP(ctx context.Context, userID int64) error {
	return s.store.SetTOTP(ctx, userID, nil, 0)
}

// RegenerateRecoveryCodes replaces the user's recovery codes and returns the new ones (shown once).
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, userID int64) ([]string, error) {
	codes, hashes := NewRecoveryCodes()
	if err := s.store.ReplaceRecoveryCodes(ctx, userID, hashes); err != nil {
		return nil, err
	}
	return codes, nil
}
