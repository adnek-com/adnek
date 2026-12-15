package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
)

// The caller's own account. Everything but GET /me is session only (§3.4 step 0): tokens
// cannot change credentials or mint tokens. Credential changes are sensitive (step-up within 10 minutes).

// MeOutput is the response of getMe.
type MeOutput struct {
	Body struct {
		OrgID          uint32   `json:"org_id" doc:"The token's organization; for a session the first organization (0 = none)"`
		Org            Org      `json:"org" doc:"The organization of org_id"`
		TokenName      string   `json:"token_name" doc:"Name of the token; empty for sessions"`
		Scopes         []string `json:"scopes" nullable:"false" doc:"Token scopes; empty for sessions (role permissions apply)"`
		CredentialType string   `json:"credential_type" enum:"session,personal_token,service_token,legacy_token"`
		User           *MeUser  `json:"user" doc:"The signed-in user; null for service accounts and legacy tokens"`
		Orgs           []MeOrg  `json:"orgs" nullable:"false" doc:"Organizations with your role and effective permissions"`
	}
}

// MeUser is the caller's user account.
type MeUser struct {
	ID              int64     `json:"id"`
	Email           string    `json:"email"`
	Name            string    `json:"name"`
	Locale          string    `json:"locale"`
	EmailVerified   bool      `json:"email_verified"`
	InstanceAdmin   bool      `json:"instance_admin"`
	HasPassword     bool      `json:"has_password"`
	TOTP            bool      `json:"totp"`
	Passkeys        bool      `json:"passkeys"`
	AAL             uint8     `json:"aal" doc:"Assurance level of this sign-in: 1 one factor, 2 two factors"`
	AuthMethod      string    `json:"auth_method"`
	ReauthExpiresAt string    `json:"reauth_expires_at,omitempty" doc:"Sessions: sensitive operations need no re-authentication until then"`
	CreatedAt       time.Time `json:"created_at" doc:"When the account was created"`
	RecoveryCodes   *int      `json:"recovery_codes_left,omitempty" doc:"Sessions: unused recovery codes"`
	CanCreateOrgs   bool      `json:"can_create_orgs" doc:"Sessions: may create organizations (POST /api/v1/orgs; ADNEK_ALLOW_ORG_CREATE or instance admin)"`
}

// MeOrg is an organization of the caller.
type MeOrg struct {
	ID          uint32   `json:"id"`
	Name        string   `json:"name"`
	Role        string   `json:"role"`
	VisitorData bool     `json:"visitor_data"`
	Permissions []string `json:"permissions" nullable:"false" doc:"Effective org-wide permissions (role ∩ token scopes)"`
	// SSORequired: members must sign in through the org's SSO connection.
	SSORequired bool `json:"sso_required" doc:"Sessions: the org requires single sign-on from you and this session did not come from its connection; continue at GET /api/v1/auth/sso/start"`
}

// TokenInfo describes an API token; the secret is shown only once, at creation.
type TokenInfo struct {
	ID               int64              `json:"id"`
	OrgID            uint32             `json:"org_id"`
	Name             string             `json:"name"`
	Kind             string             `json:"kind" enum:"personal,service"`
	Legacy           bool               `json:"legacy" doc:"A scaffold adk_ token (deprecated, removed in v1.0)"`
	UserID           int64              `json:"user_id,omitempty"`
	ServiceAccountID int64              `json:"service_account_id,omitempty"`
	Display          string             `json:"display" doc:"Prefix and last four characters, e.g. adkp_…Xw2a"`
	Scopes           []string           `json:"scopes" nullable:"false"`
	SiteIDs          []uint32           `json:"site_ids" doc:"null = all sites the owner can access"`
	CreatedBy        int64              `json:"created_by,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	LastUsedAt       *time.Time         `json:"last_used_at"`
	ExpiresAt        *time.Time         `json:"expires_at" doc:"null = never expires"`
	Restrictions     authz.Restrictions `json:"restrictions" doc:"What the token may do over MCP, on top of its scopes (toolsets, denied data classes, write mode, longest period, request limits)"`
	OAuthClientID    string             `json:"oauth_client_id,omitempty" doc:"Agents: the token is an OAuth client with this client_id (grant_type client_credentials at /oauth/token), never a bearer token"`
	ClientAuth       string             `json:"client_auth,omitempty" enum:"private_key_jwt,client_secret" doc:"How the OAuth client authenticates"`
}

// tokenAudit is the token.created audit detail: what the new token may do and how long, plus extra.
func tokenAudit(t iam.Token, extra map[string]any) map[string]any {
	ti := tokenInfo(t)
	d := map[string]any{"kind": t.Kind, "scopes": ti.Scopes, "site_ids": t.SiteIDs, "restrictions": t.Restrictions,
		"expires_at": t.ExpiresAt, "never_expires": t.ExpiresAt == nil}
	if ti.OAuthClientID != "" {
		d["oauth_client_id"], d["client_auth"] = ti.OAuthClientID, ti.ClientAuth
	}
	maps.Copy(d, extra)
	return d
}

func tokenInfo(t iam.Token) TokenInfo {
	ti := TokenInfo{ID: t.ID, OrgID: t.OrgID, Name: t.Name, Kind: t.Kind, UserID: t.UserID, ServiceAccountID: t.ServiceAccountID,
		SiteIDs: t.SiteIDs, CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt, ExpiresAt: t.ExpiresAt, Scopes: []string{},
		Restrictions: t.Restrictions}
	scopes := t.Scopes
	if t.Last4 == "" { // scaffold token: its hash is all we have
		ti.Legacy, ti.Display = true, iam.PrefixLegacy+"…"
		if scopes == nil {
			scopes = authz.MapLegacyScopes(t.LegacyScopes)
		}
	} else {
		prefix := iam.PrefixService
		if t.Kind == iam.TokenKindPersonal {
			prefix = iam.PrefixPersonal
		}
		ti.Display = prefix + "…" + t.Last4
	}
	if t.OAuthClientID != "" {
		ti.Display, ti.OAuthClientID, ti.ClientAuth = t.OAuthClientID, t.OAuthClientID, "client_secret"
		if t.ClientJWKS != nil {
			ti.ClientAuth = "private_key_jwt"
		}
	}
	for _, s := range scopes {
		ti.Scopes = append(ti.Scopes, string(s))
	}
	return ti
}

// CreatedToken is a new token with its secret (shown once).
type CreatedToken struct {
	TokenInfo
	Token string `json:"token" doc:"The secret; shown only once, store it securely. Empty for an OAuth client (client_id, client_secret)"`
	// OAuth clients of agents (oauth_client): the client_id, and the client secret unless it authenticates with keys.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty" doc:"Shown only once; empty for private_key_jwt"`
}

// OAuthClientFields choose how an agent's OAuth client authenticates.
type OAuthClientFields struct {
	JWKS map[string]any `json:"jwks,omitempty" doc:"private_key_jwt: a JWK Set with 1-10 public signing keys (RSA ≥ 2048 bits, EC P-256/P-384, Ed25519). Omit for a client secret (shown once)."`
}

func (f OAuthClientFields) jwks() ([]byte, error) {
	if f.JWKS == nil {
		return nil, nil
	}
	b, err := json.Marshal(f.JWKS)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("jwks: " + err.Error())
	}
	return b, nil
}

// createdToken is the response to a new token or OAuth client: the bearer token, or the client_id and client secret.
func createdToken(t iam.Token, plain string) CreatedToken {
	if t.OAuthClientID != "" {
		return CreatedToken{TokenInfo: tokenInfo(t), ClientID: t.OAuthClientID, ClientSecret: plain}
	}
	return CreatedToken{TokenInfo: tokenInfo(t), Token: plain}
}

// NewTokenFields are the fields of a new personal or service token.
type NewTokenFields struct {
	Name          string             `json:"name" minLength:"1" maxLength:"100"`
	Scopes        []string           `json:"scopes" minItems:"1" doc:"Permission strings, e.g. stats:read, config:write; at most what the owner holds"`
	SiteIDs       []uint32           `json:"site_ids,omitempty" doc:"Restrict the token to these sites; omit for all sites the owner can access (an empty list is 422)"`
	ExpiresInDays int                `json:"expires_in_days,omitempty" minimum:"0" maximum:"3650" doc:"Default 90; at most the organization's token_max_days"`
	Restrictions  authz.Restrictions `json:"restrictions,omitzero" required:"false" doc:"Narrow the token over MCP; omit for none. Agent service accounts default to write_mode propose."`
}

func (f NewTokenFields) request(orgID uint32) (iam.TokenRequest, error) {
	scopes, err := authz.ParseScopes(f.Scopes)
	if err != nil {
		return iam.TokenRequest{}, huma.Error422UnprocessableEntity(err.Error())
	}
	return iam.TokenRequest{OrgID: orgID, Name: f.Name, Scopes: scopes, SiteIDs: f.SiteIDs,
		TTL: time.Duration(f.ExpiresInDays) * 24 * time.Hour, Restrictions: f.Restrictions}, nil
}

// checkTokenSites requires every restricted site to be in org and readable by the caller (§6.3: site_ids ⊆ owner's).
func (h *handlers) checkTokenSites(ctx context.Context, orgID uint32, ids []uint32) error {
	for _, id := range ids {
		_, s, err := h.site(ctx, authz.SitesRead, id)
		if err != nil {
			return err
		}
		if s.OrgID != orgID {
			return errNotFound("site")
		}
	}
	return nil
}

func registerAccount(api huma.API, h *handlers) {
	tags := []string{"account"}

	huma.Register(api, op(huma.Operation{
		OperationID: "getMe", Method: http.MethodGet, Path: "/api/v1/me",
		Summary: "Current principal", Tags: tags,
		Description: "The signed-in user (or token) with organizations, roles and effective permissions. Also accepts tokens.",
	}, permAccount, false), func(ctx context.Context, _ *struct{}) (*MeOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		return h.me(ctx, p)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateMe", Method: http.MethodPatch, Path: "/api/v1/me", Summary: "Change your name or language", Tags: tags,
	}, permAccount, true), func(ctx context.Context, in *ProfileInput) (*MeOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		u, err := h.o.IAM.User(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		set(&u.Name, in.Body.Name)
		set(&u.Locale, in.Body.Locale)
		if err := h.o.IAM.UpdateProfile(ctx, p.UserID, u.Name, u.Locale); err != nil {
			return nil, iamError(ctx, err)
		}
		return h.me(ctx, p)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "changePassword", Method: http.MethodPost, Path: "/api/v1/me/password", DefaultStatus: http.StatusNoContent,
		Summary: "Set or change your password", Tags: tags,
		Description: "Step-up required. Signs out every other session. Users without a password (passkey only) can add one here.",
	}, permAccount, true), func(ctx context.Context, in *PasswordInput) (*struct{}, error) {
		p, sess, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.o.IAM.SetPassword(ctx, p.UserID, in.Body.Password, sess.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "user.password_changed"})
		h.notify(ctx, p.UserID, mail.Notice{EN: "The password of your adnek account was changed. Other sessions were signed out.",
			DE: "Das Passwort des adnek-Kontos wurde geändert. Andere Sitzungen wurden abgemeldet."})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "requestEmailVerification", Method: http.MethodPost, Path: "/api/v1/me/email-verification", DefaultStatus: http.StatusAccepted,
		Summary: "Email a verification link to your address", Tags: tags,
		Description: "Needs SMTP (503 otherwise; an instance admin can run `adnek user verify-email`). 3 per hour.",
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if !mail.Enabled(h.o.Mail) {
			return nil, huma.Error503ServiceUnavailable("email is not configured on this instance; ask an administrator to run adnek user verify-email")
		}
		u, err := h.o.IAM.User(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if u.EmailVerifiedAt != nil {
			return nil, nil
		}
		now := time.Now()
		if ra, b := h.forgotEmail.Blocked(u.Email, now); b {
			return nil, rateLimited(ra)
		}
		h.forgotEmail.Add(u.Email, now)
		tok, err := h.o.IAM.EmailVerifyToken(ctx, u.ID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if err := h.o.Mail.Send(context.WithoutCancel(ctx), mail.VerifyEmail(u.Email, h.link("/verify-email", tok), u.Locale)); err != nil {
			h.mailFailed(ctx, err)
			return nil, huma.Error503ServiceUnavailable("the email could not be sent; try again later")
		}
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "beginTOTP", Method: http.MethodPost, Path: "/api/v1/me/totp",
		Summary: "Start setting up an authenticator app", Tags: tags,
		Description: "Returns a new secret and its otpauth:// URI (show it as a QR code). Nothing is stored until confirmTOTP. Step-up required.",
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*TOTPOutput, error) {
		p, _, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		u, err := h.o.IAM.User(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		secret, uri, err := h.o.IAM.BeginTOTP(u)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &TOTPOutput{}
		out.Body.Secret, out.Body.URI = secret, uri
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "confirmTOTP", Method: http.MethodPost, Path: "/api/v1/me/totp/confirm",
		Summary: "Finish setting up an authenticator app", Tags: tags,
		Description: "Stores the secret once a current code proves the app has it, returns 10 new recovery codes (shown once) and " +
			"rotates the session (now two factors). Replaces an existing authenticator. Step-up required.",
	}, permAccount, true), func(ctx context.Context, in *ConfirmTOTPInput) (*RecoveryCodesOutput, error) {
		p, sess, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.o.IAM.ConfirmTOTP(ctx, p.UserID, in.Body.Secret, in.Body.Code); err != nil {
			h.audit(ctx, audit.Event{Action: "mfa.totp_enabled", Outcome: audit.Failure})
			return nil, iamError(ctx, err)
		}
		codes, err := h.o.IAM.RegenerateRecoveryCodes(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		ns, err := h.o.IAM.RotateSession(ctx, *sess, 2, false, client(ctx))
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "mfa.totp_enabled"})
		h.notify(ctx, p.UserID, mail.Notice{EN: "An authenticator app was set up for your adnek account.",
			DE: "Für das adnek-Konto wurde eine Authenticator-App eingerichtet."})
		out := &RecoveryCodesOutput{SetCookie: sessionOut(ns).SetCookie}
		out.Body.RecoveryCodes = codes
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "disableTOTP", Method: http.MethodDelete, Path: "/api/v1/me/totp", DefaultStatus: http.StatusNoContent,
		Summary: "Remove your authenticator app", Tags: tags,
		Description: "Step-up required. In organizations that require MFA you lose access until you set up another factor.",
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		p, _, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.o.IAM.DisableTOTP(ctx, p.UserID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "mfa.totp_disabled"})
		h.notify(ctx, p.UserID, mail.Notice{EN: "The authenticator app was removed from your adnek account.",
			DE: "Die Authenticator-App wurde aus dem adnek-Konto entfernt."})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "regenerateRecoveryCodes", Method: http.MethodPost, Path: "/api/v1/me/recovery-codes",
		Summary: "Generate new recovery codes", Tags: tags,
		Description: "10 single-use codes, shown once; the old set stops working. Step-up required.",
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*RecoveryCodesOutput, error) {
		p, _, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		codes, err := h.o.IAM.RegenerateRecoveryCodes(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "mfa.recovery_codes_generated"})
		out := &RecoveryCodesOutput{}
		out.Body.RecoveryCodes = codes
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listPasskeys", Method: http.MethodGet, Path: "/api/v1/me/passkeys", Summary: "List your passkeys", Tags: tags,
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*PasskeysOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListPasskeys(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &PasskeysOutput{}
		out.Body.Passkeys = make([]PasskeyInfo, len(list))
		for i, k := range list {
			out.Body.Passkeys[i] = PasskeyInfo{ID: k.ID, Name: k.Name, Synced: k.BackupState, CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "passkeyRegistrationOptions", Method: http.MethodPost, Path: "/api/v1/me/passkeys/options",
		Summary: "Start adding a passkey", Tags: tags,
		Description: "Returns options for navigator.credentials.create (resident key, user verification required). Step-up required.",
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*PasskeyOptionsOutput, error) {
		p, _, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		if !h.o.IAM.PasskeysEnabled() {
			return nil, iamError(ctx, iam.ErrDisabled)
		}
		cc, sd, err := h.o.IAM.BeginPasskeyRegistration(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		return passkeyOptions(ctx, h, cc, sd)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "addPasskey", Method: http.MethodPost, Path: "/api/v1/me/passkeys", DefaultStatus: http.StatusCreated,
		Summary: "Finish adding a passkey", Tags: tags,
		Description: "Stores the passkey and rotates the session (now two factors). Step-up required.",
	}, permAccount, true), func(ctx context.Context, in *AddPasskeyInput) (*PasskeyOutput, error) {
		p, sess, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		sd, err := h.o.IAM.OpenState(in.Body.State)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		resp, err := protocol.ParseCredentialCreationResponseBytes(in.Body.Credential)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("malformed passkey credential")
		}
		k, err := h.o.IAM.FinishPasskeyRegistration(ctx, p.UserID, sd, resp, in.Body.Name)
		if err != nil {
			h.audit(ctx, audit.Event{Action: "mfa.passkey_added", Outcome: audit.Failure})
			return nil, iamError(ctx, err)
		}
		ns, err := h.o.IAM.RotateSession(ctx, *sess, 2, false, client(ctx))
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "mfa.passkey_added", TargetType: "passkey", TargetID: itoa(k.ID)})
		h.notify(ctx, p.UserID, mail.Notice{EN: "A passkey named \"" + k.Name + "\" was added to your adnek account.",
			DE: "Dem adnek-Konto wurde ein Passkey namens „" + k.Name + "“ hinzugefügt."})
		out := &PasskeyOutput{SetCookie: sessionOut(ns).SetCookie}
		out.Body = PasskeyInfo{ID: k.ID, Name: k.Name, Synced: k.BackupState, CreatedAt: k.CreatedAt}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deletePasskey", Method: http.MethodDelete, Path: "/api/v1/me/passkeys/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Remove a passkey", Tags: tags, Description: "Step-up required.",
	}, permAccount, true), func(ctx context.Context, in *IDInput) (*struct{}, error) {
		p, _, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.o.IAM.DeletePasskey(ctx, p.UserID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "mfa.passkey_removed", TargetType: "passkey", TargetID: itoa(in.ID)})
		h.notify(ctx, p.UserID, mail.Notice{EN: "A passkey was removed from your adnek account.",
			DE: "Ein Passkey wurde aus dem adnek-Konto entfernt."})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "renamePasskey", Method: http.MethodPatch, Path: "/api/v1/me/passkeys/{id}",
		Summary: "Rename a passkey", Tags: tags,
	}, permAccount, true), func(ctx context.Context, in *RenamePasskeyInput) (*PasskeyOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RenamePasskey(ctx, p.UserID, in.ID, in.Body.Name); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "mfa.passkey_renamed", TargetType: "passkey", TargetID: itoa(in.ID)})
		list, err := h.o.IAM.ListPasskeys(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &PasskeyOutput{}
		for _, k := range list {
			if k.ID == in.ID {
				out.Body = PasskeyInfo{ID: k.ID, Name: k.Name, Synced: k.BackupState, CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt}
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listSessions", Method: http.MethodGet, Path: "/api/v1/me/sessions", Summary: "List your active sessions", Tags: tags,
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*SessionsOutput, error) {
		p, sess, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListSessions(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &SessionsOutput{}
		out.Body.Sessions = make([]SessionInfo, len(list))
		for i, s := range list {
			out.Body.Sessions[i] = SessionInfo{ID: s.ID, Current: s.ID == sess.ID, AuthMethod: s.AuthMethod, AAL: s.AAL,
				CreatedAt: s.CreatedAt, LastSeenAt: s.LastSeenAt, ExpiresAt: s.ExpiresAt, IPPrefix: s.IPPrefix, Device: s.UserAgent, IDPMFA: s.IDPMFA}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeSession", Method: http.MethodDelete, Path: "/api/v1/me/sessions/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Sign out one session", Tags: tags,
	}, permAccount, true), func(ctx context.Context, in *IDInput) (*struct{}, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RevokeSession(ctx, p.UserID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "session.revoked", TargetType: "session", TargetID: itoa(in.ID)})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeOtherSessions", Method: http.MethodDelete, Path: "/api/v1/me/sessions", DefaultStatus: http.StatusNoContent,
		Summary: "Sign out everywhere else", Tags: tags,
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		p, sess, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RevokeOtherSessions(ctx, p.UserID, sess.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "session.revoked_others"})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listMyTokens", Method: http.MethodGet, Path: "/api/v1/me/tokens", Summary: "List your personal tokens", Tags: tags,
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*TokensOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{UserID: p.UserID})
		return tokensOut(ctx, list, err)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createMyToken", Method: http.MethodPost, Path: "/api/v1/me/tokens", DefaultStatus: http.StatusCreated,
		Summary: "Create a personal token", Tags: tags,
		Description: "A personal token (adkp_) acts for you in one organization with at most your permissions there; on every use it " +
			"is intersected with your current role. Expires after expires_in_days (default 90). The secret is shown once. Step-up required.",
	}, permAccount, true), func(ctx context.Context, in *CreateMyTokenInput) (*CreatedTokenOutput, error) {
		if _, _, err := h.sensitive(ctx); err != nil {
			return nil, err
		}
		p, err := h.require(ctx, authz.OrgRead, authz.Org(in.Body.OrgID), authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if err := h.checkTokenSites(ctx, in.Body.OrgID, in.Body.SiteIDs); err != nil {
			return nil, err
		}
		req, err := in.Body.request(in.Body.OrgID)
		if err != nil {
			return nil, err
		}
		plain, t, err := h.o.IAM.CreatePersonalToken(ctx, p, req)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: t.OrgID, Action: "token.created", TargetType: "token", TargetID: itoa(t.ID),
			Details: tokenAudit(t, nil)})
		return &CreatedTokenOutput{Body: CreatedToken{TokenInfo: tokenInfo(t), Token: plain}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateMyToken", Method: http.MethodPatch, Path: "/api/v1/me/tokens/{id}",
		Summary: "Change the MCP restrictions of a personal token", Tags: tags,
		Description: "Replaces the token's restrictions (toolsets, denied data classes, write mode, longest period, request limits). " +
			"They only narrow what the token's scopes allow, and apply when it is used over MCP. Step-up required.",
	}, permAccount, true), func(ctx context.Context, in *UpdateMyTokenInput) (*TokenOutput, error) {
		p, _, err := h.sensitive(ctx)
		if err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{UserID: p.UserID})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		return h.setRestrictions(ctx, p, list, in.ID, in.Body.Restrictions)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeMyToken", Method: http.MethodDelete, Path: "/api/v1/me/tokens/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Revoke a personal token", Tags: tags,
	}, permAccount, true), func(ctx context.Context, in *IDInput) (*struct{}, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RevokePersonalToken(ctx, p.UserID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "token.revoked", TargetType: "token", TargetID: itoa(in.ID)})
		return nil, nil
	})
}

// sensitive checks a credential change on the caller's own account: session only and step-up (§3.4).
func (h *handlers) sensitive(ctx context.Context) (authz.Principal, *iam.Session, error) {
	p, sess, err := account(ctx, authz.Sensitive)
	if err == nil {
		err = h.needIAM()
	}
	return p, sess, err
}

func (h *handlers) me(ctx context.Context, p authz.Principal) (*MeOutput, error) {
	out := &MeOutput{}
	b := &out.Body
	b.CredentialType, b.Scopes, b.Orgs = string(p.Cred.Type), []string{}, []MeOrg{}
	for _, s := range p.Cred.Scopes {
		b.Scopes = append(b.Scopes, string(s))
	}
	orgs := readableOrgs(p)
	slices.Sort(orgs)
	for _, id := range orgs {
		m := p.Grants.Orgs[id]
		mo := MeOrg{ID: id, Role: string(m.Role), VisitorData: m.VisitorData, Permissions: []string{}}
		mo.SSORequired = p.Policies[id].SSORequired && p.Cred.Type == authz.CredSession && p.SSOOrgID != id
		for _, perm := range m.Role.Permissions(m.VisitorData) {
			if p.Cred.Scopes == nil || authz.Covers(p.Cred.Scopes, perm) {
				mo.Permissions = append(mo.Permissions, string(perm))
			}
		}
		if h.o.Names != nil {
			name, err := h.o.Names.OrgName(ctx, id)
			if err != nil {
				return nil, iamError(ctx, err)
			}
			mo.Name = name
		}
		b.Orgs = append(b.Orgs, mo)
	}
	if len(b.Orgs) > 0 {
		b.OrgID, b.Org = b.Orgs[0].ID, Org{ID: b.Orgs[0].ID, Name: b.Orgs[0].Name}
	}
	if h.o.IAM == nil {
		return out, nil
	}
	if p.Kind == authz.KindUser {
		u, err := h.o.IAM.User(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		b.User = &MeUser{ID: u.ID, Email: u.Email, Name: u.Name, Locale: u.Locale, EmailVerified: u.EmailVerifiedAt != nil,
			InstanceAdmin: u.IsInstanceAdmin, HasPassword: u.PasswordHash != "", TOTP: u.TOTPSecretEnc != nil, Passkeys: u.HasPasskey,
			AAL: p.AAL, AuthMethod: p.AuthMethod, CreatedAt: u.CreatedAt}
		if p.Cred.Type == authz.CredSession {
			b.User.ReauthExpiresAt = p.AuthTime.Add(authz.StepUpMaxAge).UTC().Format(time.RFC3339)
			b.User.CanCreateOrgs = h.o.Orgs != nil && (h.o.AllowOrgCreate || u.IsInstanceAdmin)
			n, err := h.o.IAM.RecoveryCodesLeft(ctx, p.UserID)
			if err != nil {
				return nil, iamError(ctx, err)
			}
			b.User.RecoveryCodes = &n
		}
	}
	if p.Cred.Type != authz.CredSession {
		f := iam.TokenFilter{OrgID: p.OrgID, UserID: p.UserID, ServiceAccountID: p.ServiceAccountID}
		if toks, err := h.o.IAM.ListTokens(ctx, f); err == nil {
			for _, t := range toks {
				if t.ID == p.Cred.ID {
					b.TokenName = t.Name
				}
			}
		}
	}
	return out, nil
}

func tokensOut(ctx context.Context, list []iam.Token, err error) (*TokensOutput, error) {
	if err != nil {
		return nil, iamError(ctx, err)
	}
	out := &TokensOutput{}
	out.Body.Tokens = make([]TokenInfo, len(list))
	for i, t := range list {
		out.Body.Tokens[i] = tokenInfo(t)
	}
	return out, nil
}

// Request and response bodies of the account endpoints.
type (
	IDInput struct {
		ID int64 `path:"id"`
	}
	ProfileInput struct {
		Body struct {
			Name   *string `json:"name,omitempty" maxLength:"200"`
			Locale *string `json:"locale,omitempty" pattern:"^([a-z]{2}(-[A-Z]{2})?)?$" doc:"UI and email language: en or de; empty = not chosen (the browser decides)"`
		}
	}
	PasswordInput struct {
		Body struct {
			Password string `json:"password" minLength:"15" maxLength:"256"`
		}
	}
	TOTPOutput struct {
		Body struct {
			Secret string `json:"secret" doc:"Base32 secret for manual entry"`
			URI    string `json:"otpauth_uri" doc:"otpauth:// URI for the QR code"`
		}
	}
	ConfirmTOTPInput struct {
		Body struct {
			Secret string `json:"secret" minLength:"16"`
			Code   string `json:"code" minLength:"6" maxLength:"7"`
		}
	}
	RecoveryCodesOutput struct {
		SetCookie string `header:"Set-Cookie"`
		Body      struct {
			RecoveryCodes []string `json:"recovery_codes" nullable:"false" doc:"Single-use codes, shown once"`
		}
	}
	PasskeyInfo struct {
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		Synced     bool       `json:"synced" doc:"Backed up by a passkey provider (e.g. iCloud Keychain)"`
		CreatedAt  time.Time  `json:"created_at"`
		LastUsedAt *time.Time `json:"last_used_at"`
	}
	PasskeysOutput struct {
		Body struct {
			Passkeys []PasskeyInfo `json:"passkeys" nullable:"false"`
		}
	}
	PasskeyOutput struct {
		SetCookie string `header:"Set-Cookie"`
		Body      PasskeyInfo
	}
	RenamePasskeyInput struct {
		ID   int64 `path:"id"`
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"100" doc:"e.g. MacBook"`
		}
	}
	AddPasskeyInput struct {
		Body struct {
			State      string          `json:"state" minLength:"1"`
			Credential json.RawMessage `json:"credential" doc:"The PublicKeyCredential from navigator.credentials.create, JSON-encoded"`
			Name       string          `json:"name" maxLength:"100" doc:"e.g. MacBook"`
		}
	}
	SessionInfo struct {
		ID         int64     `json:"id"`
		Current    bool      `json:"current"`
		AuthMethod string    `json:"auth_method"`
		AAL        uint8     `json:"aal"`
		CreatedAt  time.Time `json:"created_at"`
		LastSeenAt time.Time `json:"last_seen_at"`
		ExpiresAt  time.Time `json:"expires_at"`
		IPPrefix   string    `json:"ip_prefix" doc:"/24 or /48 network"`
		Device     string    `json:"device" doc:"Browser and OS family"`
		IDPMFA     string    `json:"idp_mfa" doc:"Single sign-on: the identity provider's two-step evidence (e.g. amr:mfa); empty = none"`
	}
	SessionsOutput struct {
		Body struct {
			Sessions []SessionInfo `json:"sessions" nullable:"false"`
		}
	}
	TokensOutput struct {
		Body struct {
			Tokens []TokenInfo `json:"tokens" nullable:"false"`
		}
	}
	CreateMyTokenInput struct {
		Body struct {
			OrgID uint32 `json:"org_id" minimum:"1"`
			NewTokenFields
		}
	}
	CreatedTokenOutput struct {
		Body CreatedToken
	}
	// RestrictionsBody replaces the MCP restrictions of a token or OAuth grant.
	RestrictionsBody struct {
		Restrictions authz.Restrictions `json:"restrictions" doc:"The complete new restrictions; {} restricts nothing beyond the scopes."`
	}
	UpdateMyTokenInput struct {
		ID   int64 `path:"id"`
		Body RestrictionsBody
	}
	TokenOutput struct {
		Body TokenInfo
	}
)

// setRestrictions replaces the MCP restrictions of token id among list (the caller's own tokens or a service
// account's) and audits the change.
func (h *handlers) setRestrictions(ctx context.Context, p authz.Principal, list []iam.Token, id int64, r authz.Restrictions) (*TokenOutput, error) {
	i := slices.IndexFunc(list, func(t iam.Token) bool { return t.ID == id })
	if i < 0 {
		return nil, errNotFound("resource")
	}
	t, err := h.o.IAM.SetTokenRestrictions(ctx, p, list[i], r)
	if err != nil {
		return nil, iamError(ctx, err)
	}
	h.audit(ctx, audit.Event{OrgID: t.OrgID, Action: "token.restrictions_changed", TargetType: "token", TargetID: itoa(t.ID),
		Details: map[string]any{"restrictions": t.Restrictions}})
	return &TokenOutput{Body: tokenInfo(t)}, nil
}
