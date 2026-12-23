package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
)

// Authentication endpoints. None needs a credential; the session cookie they set is
// __Host-adnek_session (§5.5). Login and second-factor failures are rate limited and audited.

// SessionOutput sets the session cookie.
type SessionOutput struct {
	SetCookie string `header:"Set-Cookie" doc:"The session cookie (__Host-adnek_session)"`
	Body      LoginResult
}

// LoginResult is the outcome of a login step.
type LoginResult struct {
	Status       string   `json:"status" enum:"authenticated,second_factor_required" doc:"authenticated: the session cookie is set; second_factor_required: continue with /auth/login/mfa or the passkey step"`
	AttemptToken string   `json:"attempt_token,omitempty" doc:"Login attempt (5 minutes) for the second factor"`
	Methods      []string `json:"methods,omitempty" doc:"Second factors the user can use: passkey, totp, recovery_code"`
}

func sessionOut(ns iam.NewSession) *SessionOutput {
	c := auth.SessionCookie(ns.Cookie, ns.Session.ExpiresAt)
	return &SessionOutput{SetCookie: c.String(), Body: LoginResult{Status: "authenticated"}}
}

// link builds an absolute link to a web route.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func (h *handlers) link(path, token string) string {
	return strings.TrimRight(h.o.BaseURL, "/") + path + "?token=" + token
}

// notify emails a security notice when SMTP is configured; without SMTP the audit event is the notice (§5.4).
func (h *handlers) notify(ctx context.Context, userID int64, what mail.Notice) {
	if !mail.Enabled(h.o.Mail) || h.o.IAM == nil {
		return
	}
	u, err := h.o.IAM.User(ctx, userID)
	if err != nil {
		return
	}
	if err := h.o.Mail.Send(context.WithoutCancel(ctx), mail.SecurityNotice(u.Email, what, u.Locale)); err != nil {
		h.mailFailed(ctx, err)
	}
}

// signInAlert emails the owner of an account under attack (§5.6) when err carries an iam.AlertError. In the background,
// so the response takes as long as any other failure and does not reveal that the account exists.
func (h *handlers) signInAlert(ctx context.Context, err error) {
	var a *iam.AlertError
	if !errors.As(err, &a) {
		return
	}
	n := mail.Notice{
		EN: "There were 10 failed sign-in attempts on your adnek account within an hour. If this was not you, " +
			"use a strong, unique password and add a passkey or an authenticator app under Account.",
		DE: "Für Ihr adnek-Konto gab es innerhalb einer Stunde 10 fehlgeschlagene Anmeldeversuche. Falls Sie das nicht waren, " +
			"verwenden Sie ein starkes, nur hier genutztes Passwort und richten Sie unter Konto einen Passkey oder eine Authenticator-App ein.",
	}
	if a.SecondFactor {
		n = mail.Notice{
			EN: "Someone entered the correct password for your adnek account, but the second factor failed repeatedly. " +
				"If this was not you, change your password now.",
			DE: "Jemand hat das richtige Passwort Ihres adnek-Kontos eingegeben, aber der zweite Faktor ist wiederholt fehlgeschlagen. " +
				"Falls Sie das nicht waren, ändern Sie jetzt Ihr Passwort.",
		}
	}
	go h.notify(context.WithoutCancel(ctx), a.UserID, n)
}

func (h *handlers) mailFailed(ctx context.Context, err error) {
	h.audit(ctx, audit.Event{ActorType: audit.ActorSystem, Action: "mail.failed", Outcome: audit.Failure, Details: map[string]any{"error": err.Error()}})
}

// loginAudit records a login step.
func (h *handlers) loginAudit(ctx context.Context, action string, userID int64, label string, err error) {
	e := audit.Event{Action: action, ActorType: audit.ActorAnonymous, ActorLabel: label}
	if userID != 0 {
		e.ActorType, e.ActorID = audit.ActorUser, userID
	}
	if err != nil {
		e.Outcome = audit.Failure
		var rl *iam.RateLimitError
		var pw *iam.PoWRequiredError
		if errors.As(err, &rl) || errors.As(err, &pw) {
			e.Outcome = audit.Denied
		}
	}
	h.audit(ctx, e)
}

// PasskeyOptionsOutput carries WebAuthn options and the sealed ceremony state.
type PasskeyOptionsOutput struct {
	Body struct {
		Options json.RawMessage `json:"options" doc:"PublicKeyCredentialRequestOptions / CreationOptions for navigator.credentials"`
		State   string          `json:"state" doc:"Opaque ceremony state; send it back with the credential (valid 5 minutes)"`
	}
}

// PasskeyAssertion is a passkey login or confirmation.
type PasskeyAssertion struct {
	State      string          `json:"state" minLength:"1" doc:"state from the options call"`
	Credential json.RawMessage `json:"credential" doc:"The PublicKeyCredential from navigator.credentials.get, JSON-encoded"`
}

func parseAssertion(raw json.RawMessage) (*protocol.ParsedCredentialAssertionData, error) {
	resp, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("malformed passkey credential")
	}
	return resp, nil
}

func registerAuth(api huma.API, h *handlers) {
	tags := []string{"auth"}

	huma.Register(api, op(huma.Operation{
		OperationID: "getSetupStatus", Method: http.MethodGet, Path: "/api/v1/auth/setup",
		Summary: "Setup and sign-in capabilities", Tags: tags,
		Description: "setup_required is true while no user exists: open the setup URL from the server log or run `adnek bootstrap --admin-email`.",
	}, permPublic, false), func(ctx context.Context, _ *struct{}) (*SetupStatusOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		need, err := h.o.IAM.SetupRequired(ctx)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &SetupStatusOutput{}
		if need {
			if out.Body.OrgsExist, err = h.o.IAM.OrgsExist(ctx); err != nil {
				return nil, iamError(ctx, err)
			}
		}
		out.Body.SetupRequired, out.Body.Passkeys, out.Body.TOTP, out.Body.Email = need, h.o.IAM.PasskeysEnabled(), h.o.IAM.TOTPEnabled(), mail.Enabled(h.o.Mail)
		out.Body.SSO = h.o.SSO != nil && h.o.SSO.Available(ctx) // sso.go
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "completeSetup", Method: http.MethodPost, Path: "/api/v1/auth/setup", DefaultStatus: http.StatusCreated,
		Summary: "Create the first administrator", Tags: tags,
		Description: "Needs the one-time setup token printed to the server log while no user exists. Creates the user (owner and instance admin). " +
			"On an install that already has organizations (token-only upgrade) the user becomes owner of all of them and org/site fields are ignored; " +
			"otherwise the organization and, if site_name is set, the first site are created. Sign in afterwards.",
	}, permPublic, false), func(ctx context.Context, in *SetupInput) (*SetupOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		b := in.Body
		res, err := h.o.IAM.CompleteSetup(ctx, b.Token, iam.Bootstrap{Email: b.Email, Name: b.Name, Password: b.Password,
			OrgName: b.OrgName, SiteName: b.SiteName, Domain: b.Domain, Timezone: b.Timezone, Currency: b.Currency, Preset: b.Preset})
		if errors.Is(err, iam.ErrLinkInvalid) {
			return nil, errNotFound("setup")
		}
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{ActorType: audit.ActorUser, ActorID: res.User.ID, ActorLabel: res.User.Email, Action: "instance.setup",
			TargetType: "user", TargetID: itoa(res.User.ID), Details: map[string]any{"org_ids": res.OrgIDs, "created_org": res.CreatedOrg}})
		out := &SetupOutput{}
		out.Body.UserID, out.Body.OrgIDs, out.Body.CreatedOrg, out.Body.SiteID = res.User.ID, res.OrgIDs, res.CreatedOrg, res.SiteID
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "login", Method: http.MethodPost, Path: "/api/v1/auth/login",
		Summary: "Sign in with email and password", Tags: tags,
		Description: "Users without a second factor get the session cookie right away. Users with a passkey or authenticator app get an " +
			"attempt_token (no session before the second factor) for /auth/login/mfa or the passkey step. Unknown emails and wrong " +
			"passwords give the same 401. Limits: 5 failures per account and client address and 30 per client address in 15 minutes (429); the account owner is emailed after 10 failures in an hour. " +
			"After 10 failures for the account in 15 minutes from any address the request needs a proof of work: 428 pow_required carries a challenge and bits; " +
			"find a counter so that SHA-256 of challenge:counter starts with bits zero bits and send that string as pow (each challenge works once, for 5 minutes).",
	}, permPublic, false), func(ctx context.Context, in *LoginInput) (*SessionOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		res, err := h.o.IAM.LoginPassword(ctx, in.Body.Email, in.Body.Password, client(ctx), in.Body.PoW)
		if err != nil {
			h.loginAudit(ctx, "auth.login", 0, strings.ToLower(strings.TrimSpace(in.Body.Email)), err)
			h.signInAlert(ctx, err)
			return nil, iamError(ctx, err)
		}
		if res.Session != nil {
			h.loginAudit(ctx, "auth.login", res.Session.Session.UserID, "", nil)
			return sessionOut(*res.Session), nil
		}
		return &SessionOutput{Body: LoginResult{Status: "second_factor_required", AttemptToken: res.AttemptToken, Methods: res.Methods}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "loginSecondFactor", Method: http.MethodPost, Path: "/api/v1/auth/login/mfa",
		Summary: "Complete a login with an authenticator code or a recovery code", Tags: tags,
		Description: "5 tries per login attempt and 10 failures per hour per account (429). A recovery code signs out every other " +
			"session and revokes personal tokens created in the last 24 hours.",
	}, permPublic, false), func(ctx context.Context, in *SecondFactorInput) (*SessionOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		var (
			ns  iam.NewSession
			err error
		)
		action := "auth.login_totp"
		if in.Body.Method == "recovery_code" {
			action = "auth.login_recovery_code"
			ns, err = h.o.IAM.LoginRecoveryCode(ctx, in.Body.AttemptToken, in.Body.Code, client(ctx))
		} else {
			ns, err = h.o.IAM.LoginTOTP(ctx, in.Body.AttemptToken, in.Body.Code, client(ctx))
		}
		if err != nil {
			h.loginAudit(ctx, action, 0, "", err)
			h.signInAlert(ctx, err)
			return nil, iamError(ctx, err)
		}
		h.loginAudit(ctx, action, ns.Session.UserID, "", nil)
		if in.Body.Method == "recovery_code" {
			h.notify(ctx, ns.Session.UserID, mail.Notice{
				EN: "A recovery code was used to sign in to your account. All other sessions were signed out " +
					"and personal tokens created in the last 24 hours were revoked. Generate new recovery codes under Account.",
				DE: "Für die Anmeldung wurde ein Wiederherstellungscode verwendet. Alle anderen Sitzungen wurden abgemeldet " +
					"und in den letzten 24 Stunden erstellte persönliche Tokens widerrufen. Neue Wiederherstellungscodes lassen sich unter Konto erstellen.",
			})
		}
		return sessionOut(ns), nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "passkeyLoginOptions", Method: http.MethodPost, Path: "/api/v1/auth/passkey/options",
		Summary: "Start a passkey sign-in", Tags: tags,
		Description: "Returns options for navigator.credentials.get (discoverable credential, user verification required).",
	}, permPublic, false), func(ctx context.Context, _ *struct{}) (*PasskeyOptionsOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if !h.o.IAM.PasskeysEnabled() {
			return nil, iamError(ctx, iam.ErrDisabled)
		}
		ca, sd, err := h.o.IAM.BeginPasskeyLogin()
		if err != nil {
			return nil, iamError(ctx, err)
		}
		return passkeyOptions(ctx, h, ca, sd)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "passkeyLogin", Method: http.MethodPost, Path: "/api/v1/auth/passkey/verify",
		Summary: "Finish a passkey sign-in", Tags: tags,
		Description: "A passkey sign-in counts as two factors. With attempt_token it completes a password login instead (same user).",
	}, permPublic, false), func(ctx context.Context, in *PasskeyLoginInput) (*SessionOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		sd, err := h.o.IAM.OpenState(in.Body.State)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		resp, err := parseAssertion(in.Body.Credential)
		if err != nil {
			return nil, err
		}
		ns, err := h.o.IAM.FinishPasskeyLogin(ctx, sd, resp, in.Body.AttemptToken, client(ctx))
		if err != nil {
			h.loginAudit(ctx, "auth.login_passkey", 0, "", err)
			return nil, iamError(ctx, err)
		}
		h.loginAudit(ctx, "auth.login_passkey", ns.Session.UserID, "", nil)
		return sessionOut(ns), nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "logout", Method: http.MethodPost, Path: "/api/v1/auth/logout", DefaultStatus: http.StatusNoContent,
		Summary: "Sign out (revoke this session)", Tags: tags,
	}, permPublic, false), func(ctx context.Context, _ *struct{}) (*CookieOutput, error) {
		c := auth.ClearSessionCookie()
		out := &CookieOutput{SetCookie: c.String()}
		p, ok := authz.FromContext(ctx)
		if !ok || p.Cred.Type != authz.CredSession || h.o.IAM == nil {
			return out, nil
		}
		if err := h.o.IAM.Logout(ctx, p.Cred.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "auth.logout", TargetType: "session", TargetID: itoa(p.Cred.ID)})
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "reauth", Method: http.MethodPost, Path: "/api/v1/auth/reauth",
		Summary: "Confirm your identity again (step-up)", Tags: tags,
		Description: "Sensitive operations (tokens, credentials, security settings, owner changes) need a sign-in within the last " +
			"10 minutes; otherwise they answer 401 reauth_required. Confirm with password (plus code if you use an authenticator app) " +
			"or with a passkey (state + credential from /auth/passkey/options). Rotates the session cookie. Session only.",
	}, permAccount, true), func(ctx context.Context, in *ReauthInput) (*SessionOutput, error) {
		_, sess, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		var ns iam.NewSession
		if in.Body.State != "" {
			sd, err := h.o.IAM.OpenState(in.Body.State)
			if err != nil {
				return nil, iamError(ctx, err)
			}
			resp, err := parseAssertion(in.Body.Credential)
			if err != nil {
				return nil, err
			}
			ns, err = h.o.IAM.ReauthPasskey(ctx, *sess, sd, resp, client(ctx))
			if err != nil {
				h.audit(ctx, audit.Event{Action: "auth.reauth", Outcome: audit.Failure})
				return nil, iamError(ctx, err)
			}
		} else {
			ns, err = h.o.IAM.ReauthPassword(ctx, *sess, in.Body.Password, in.Body.Code, client(ctx))
			if err != nil {
				h.audit(ctx, audit.Event{Action: "auth.reauth", Outcome: audit.Failure})
				return nil, iamError(ctx, err)
			}
		}
		h.audit(ctx, audit.Event{Action: "auth.reauth"})
		return sessionOut(ns), nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "forgotPassword", Method: http.MethodPost, Path: "/api/v1/auth/password/forgot", DefaultStatus: http.StatusAccepted,
		Summary: "Request a password reset link", Tags: tags,
		Description: "Always 202 with no body, whether or not the address exists. With SMTP configured a link (30 minutes, single use) is " +
			"emailed to users that have a password; without SMTP nothing is sent and the link comes from `adnek user reset-password`. " +
			"At most 3 emails per address and 20 per IP per hour. Like login, after 10 failed passwords for the account in 15 minutes it needs pow (428 pow_required).",
	}, permPublic, false), func(ctx context.Context, in *EmailInput) (*struct{}, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RequirePoW(in.Body.Email, in.Body.PoW); err != nil {
			return nil, iamError(ctx, err)
		}
		h.sendReset(ctx, in.Body.Email)
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "resetPassword", Method: http.MethodPost, Path: "/api/v1/auth/password/reset", DefaultStatus: http.StatusNoContent,
		Summary: "Set a new password with a reset or setup link", Tags: tags,
		Description: "Signs out every session and revokes personal tokens and connected apps (OAuth grants) created in the last 24 hours. A second factor the user has " +
			"stays required at the next sign-in. Sign in afterwards.",
	}, permPublic, false), func(ctx context.Context, in *ResetInput) (*struct{}, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		u, err := h.o.IAM.ResetPassword(ctx, in.Body.Token, in.Body.Password)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{ActorType: audit.ActorUser, ActorID: u.ID, ActorLabel: u.Email, Action: "auth.password_reset"})
		h.notify(ctx, u.ID, mail.Notice{EN: "The password of your adnek account was reset. All sessions were signed out.",
			DE: "Das Passwort des adnek-Kontos wurde zurückgesetzt. Alle Sitzungen wurden abgemeldet."})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "verifyEmail", Method: http.MethodPost, Path: "/api/v1/auth/email/verify", DefaultStatus: http.StatusNoContent,
		Summary: "Confirm an email address with a verification link", Tags: tags,
	}, permPublic, false), func(ctx context.Context, in *TokenInput) (*struct{}, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		uid, err := h.o.IAM.ConfirmEmail(ctx, in.Body.Token)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{ActorType: audit.ActorUser, ActorID: uid, Action: "user.email_verified"})
		return nil, nil
	})
}

// sendReset emails a reset link if allowed; the caller always answers 202 (no enumeration, §5.6 silent drop). The
// limits count synchronously (Try: parallel requests cannot pass them together); the lookup and the mail run in the
// background, so a known address answers as fast as an unknown one.
func (h *handlers) sendReset(ctx context.Context, email string) {
	if !mail.Enabled(h.o.Mail) {
		return
	}
	now := time.Now()
	ek, ipk := strings.ToLower(strings.TrimSpace(email)), iam.IPKey(client(ctx).IP)
	if _, ok := h.forgotEmail.Try(ek, now); !ok {
		return
	}
	if _, ok := h.forgotIP.Try(ipk, now); !ok {
		h.forgotEmail.Give(ek, now)
		return
	}
	go func(ctx context.Context) {
		tok, u, err := h.o.IAM.RequestPasswordReset(ctx, email)
		if err != nil || tok == "" {
			return
		}
		if err := h.o.Mail.Send(ctx, mail.PasswordReset(u.Email, h.link("/reset-password", tok), u.Locale)); err != nil {
			h.mailFailed(ctx, err)
		}
		h.audit(ctx, audit.Event{ActorType: audit.ActorUser, ActorID: u.ID, ActorLabel: u.Email, Action: "auth.password_reset_requested"})
	}(context.WithoutCancel(ctx))
}

func passkeyOptions(ctx context.Context, h *handlers, options any, sd *webauthn.SessionData) (*PasskeyOptionsOutput, error) {
	state, err := h.o.IAM.SealState(sd)
	if err != nil {
		return nil, iamError(ctx, err)
	}
	b, err := json.Marshal(options)
	if err != nil {
		return nil, iamError(ctx, err)
	}
	out := &PasskeyOptionsOutput{}
	out.Body.Options, out.Body.State = b, state
	return out, nil
}

// Request and response bodies of the auth endpoints.
type (
	SetupStatusOutput struct {
		Body struct {
			SetupRequired bool `json:"setup_required" doc:"No user exists yet: open the setup URL from the server log or run adnek bootstrap --admin-email"`
			OrgsExist     bool `json:"orgs_exist" doc:"While setup is required: organizations exist (token-only upgrade), so setup creates only the user"`
			Passkeys      bool `json:"passkeys" doc:"Passkeys are configured (ADNEK_SECRET_KEY and ADNEK_BASE_URL)"`
			TOTP          bool `json:"totp" doc:"Authenticator apps are configured (ADNEK_SECRET_KEY)"`
			Email         bool `json:"email" doc:"SMTP is configured: invitations, verification and reset links are emailed"`
			SSO           bool `json:"sso" doc:"Some organization signs in with single sign-on: the login page offers Continue with SSO"`
		}
	}
	SetupInput struct {
		Body struct {
			Token    string `json:"token" minLength:"1" doc:"One-time setup token from the server log"`
			Email    string `json:"email" format:"email"`
			Name     string `json:"name,omitempty" maxLength:"200"`
			Password string `json:"password" minLength:"15" maxLength:"256"`
			OrgName  string `json:"org_name,omitempty" maxLength:"200" doc:"New installs: organization name (default Default)"`
			SiteName string `json:"site_name,omitempty" maxLength:"200" doc:"New installs: name of the first website (optional)"`
			Domain   string `json:"domain,omitempty" maxLength:"253"`
			Timezone string `json:"timezone,omitempty" doc:"IANA timezone of the site (default UTC)"`
			Currency string `json:"currency,omitempty" doc:"ISO 4217 currency of the site (default EUR)"`
			Preset   string `json:"preset,omitempty" enum:"blog,shop,saas,landing" doc:"New installs: what the first website is for; seeds its features (default blog, as createSite)"`
		}
	}
	SetupOutput struct {
		Body struct {
			UserID     int64    `json:"user_id"`
			OrgIDs     []uint32 `json:"org_ids" nullable:"false"`
			CreatedOrg bool     `json:"created_org"`
			SiteID     uint32   `json:"site_id,omitempty"`
		}
	}
	LoginInput struct {
		Body struct {
			Email    string `json:"email" maxLength:"254"`
			Password string `json:"password" maxLength:"256"`
			PoW      string `json:"pow,omitempty" maxLength:"200" doc:"Proof of work after 428 pow_required: the challenge, a colon and a counter such that SHA-256 of the string starts with bits zero bits"`
		}
	}
	SecondFactorInput struct {
		Body struct {
			AttemptToken string `json:"attempt_token" minLength:"1"`
			Method       string `json:"method,omitempty" enum:"totp,recovery_code" default:"totp"`
			Code         string `json:"code" minLength:"1" maxLength:"32"`
		}
	}
	PasskeyLoginInput struct {
		Body struct {
			PasskeyAssertion
			AttemptToken string `json:"attempt_token,omitempty" doc:"Completes a password login attempt with the passkey as second factor"`
		}
	}
	ReauthInput struct {
		Body struct {
			Password   string          `json:"password,omitempty" maxLength:"256"`
			Code       string          `json:"code,omitempty" maxLength:"32" doc:"Authenticator code, required with the password if you use an authenticator app"`
			State      string          `json:"state,omitempty" doc:"Passkey confirmation: state from /auth/passkey/options"`
			Credential json.RawMessage `json:"credential,omitempty" doc:"Passkey confirmation: the PublicKeyCredential"`
		}
	}
	EmailInput struct {
		Body struct {
			Email string `json:"email" maxLength:"254"`
			PoW   string `json:"pow,omitempty" maxLength:"200" doc:"Proof of work after 428 pow_required (see login)"`
		}
	}
	ResetInput struct {
		Body struct {
			Token    string `json:"token" minLength:"1"`
			Password string `json:"password" minLength:"15" maxLength:"256"`
		}
	}
	TokenInput struct {
		Body struct {
			Token string `json:"token" minLength:"1"`
		}
	}
	CookieOutput struct {
		SetCookie string `header:"Set-Cookie"`
	}
)
