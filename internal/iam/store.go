// Package iam holds identity and access management business logic with its invariants:
// users, passwords, TOTP, recovery codes, passkeys, sessions, the login state machine, memberships,
// invitations, service accounts and tokens. Used by REST handlers and the CLI. Storage goes through Store.
package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// Errors returned by Store implementations and the Service.
var (
	ErrNotFound           = errors.New("iam: not found")
	ErrConflict           = errors.New("iam: already exists")
	ErrLastOwner          = errors.New("iam: an organisation must keep at least one owner")
	ErrUnauthenticated    = errors.New("iam: invalid or expired credential")
	ErrInvalidCredentials = errors.New("iam: invalid email or password")
	ErrInvalidInput       = errors.New("iam: invalid input")
	ErrForbidden          = errors.New("iam: not allowed")
	ErrEmailNotVerified   = errors.New("iam: email address not verified")
	ErrInvitationInvalid  = errors.New("iam: invitation expired, used, revoked or void")
	ErrDisabled           = errors.New("iam: feature not configured")
	ErrLinkInvalid        = errors.New("iam: link expired, used or invalid")
	// ErrAgentUnsupervised refuses an agent's token while no supervisor answers for the agent (deleted, removed
	// from the org, disabled, or no longer holding the agent's role). It wraps ErrUnauthenticated, so every caller
	// that knows only that one refuses it too.
	ErrAgentUnsupervised = fmt.Errorf("%w: the agent has no supervisor; an owner or admin must assign one", ErrUnauthenticated)
	// ErrNetworkNotAllowed refuses a valid agent token used from outside the agent's allowed networks. It wraps
	// ErrUnauthenticated like ErrAgentUnsupervised; it is no guessed token, so the bad-token limiter skips it.
	ErrNetworkNotAllowed = fmt.Errorf("%w: the token is not allowed from this network", ErrUnauthenticated)
)

// User is a global human identity.
type User struct {
	ID              int64
	Email           string
	EmailVerifiedAt *time.Time
	Name            string
	PasswordHash    string // "" = no password
	TOTPSecretEnc   []byte // nil = no TOTP
	HasPasskey      bool
	IsInstanceAdmin bool
	Status          string // active | disabled
	Locale          string
	CreatedAt       time.Time
	LastLoginAt     *time.Time
}

// HasSecondFactor reports whether a password login needs a second step (§5.1).
func (u User) HasSecondFactor() bool { return u.HasPasskey || u.TOTPSecretEnc != nil }

// Passkey is a stored WebAuthn credential.
type Passkey struct {
	ID             int64
	UserID         int64
	CredentialID   []byte
	PublicKey      []byte
	SignCount      uint32
	AAGUID         []byte
	Transports     []string
	BackupEligible bool
	BackupState    bool
	UVInitialized  bool
	Name           string
	CreatedAt      time.Time
	LastUsedAt     *time.Time
}

// Session is a browser login. TokenHash is the SHA-256 of the cookie value.
type Session struct {
	ID         int64
	TokenHash  []byte
	UserID     int64
	AuthMethod string // password | passkey | sso
	AAL        uint8
	AuthTime   time.Time
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	IPPrefix   string // "203.0.113.0/24"; "" = unknown
	UserAgent  string // browser + OS family only
	RevokedAt  *time.Time

	SSOConnectionID int64  // auth_method sso: the connection signed in with (0 = none)
	SSOOrgID        uint32 // that connection's org, loaded by SessionByHash (0 = none)
	IDPMFA          string // auth_method sso: the IdP's two-step evidence, e.g. "amr:mfa" ("" = none)
	// AALFromIdP: the AAL 2 rests on the SSO connection's word (IdP evidence or "trust"), so it counts only for
	// SSOOrgID (SEC-02). An adnek factor (rotation after TOTP or passkey) clears it.
	AALFromIdP bool
}

// LoginAttempt is the half-authenticated state between password and second factor.
type LoginAttempt struct {
	UserID    int64
	Failures  int
	ExpiresAt time.Time
}

// InvitedSiteGrant is one entry of invitations.site_grants.
type InvitedSiteGrant struct {
	SiteID      uint32         `json:"site_id"`
	Role        authz.SiteRole `json:"role"`
	VisitorData bool           `json:"visitor_data" required:"false" doc:"The site role also reads visitor-level data. Default false."`
}

// Invitation is a pending membership.
type Invitation struct {
	ID          int64
	OrgID       uint32
	Email       string
	Role        authz.OrgRole
	VisitorData bool
	SiteGrants  []InvitedSiteGrant
	Delivery    string // email | link
	TokenHash   []byte
	InvitedBy   int64 // 0 = inviter deleted
	CreatedAt   time.Time
	ExpiresAt   time.Time
	AcceptedAt  *time.Time
	RevokedAt   *time.Time
}

// SiteGrantsJSON encodes the site grants for storage.
func (i Invitation) SiteGrantsJSON() []byte {
	if len(i.SiteGrants) == 0 {
		return []byte("[]")
	}
	b, _ := json.Marshal(i.SiteGrants) // plain struct, cannot fail
	return b
}

// ServiceAccount is a non-human principal in one org.
type ServiceAccount struct {
	ID          int64
	OrgID       uint32
	Name        string
	Description string
	Kind        string // integration | agent | ci | legacy
	Role        authz.OrgRole
	VisitorData bool
	ExpiresAt   *time.Time
	DisabledAt  *time.Time
	CreatedBy   int64
	CreatedAt   time.Time

	// Agents (kind agent, MCP concept §5).
	Group            string         // agent group label, e.g. "paperclip"; empty for none
	SupervisorUserID int64          // the member who answers for the agent; 0 once that user is deleted
	AllowedCIDRs     []netip.Prefix // nil = any address; else its tokens work only from these networks
	// WriteWithoutConfirmation: its MCP changes skip T1 confirmations (never T2 approvals); owners set it.
	WriteWithoutConfirmation bool
}

// Token kinds (api_tokens.kind).
const (
	TokenKindPersonal = "personal"
	TokenKindService  = "service"
)

// Token is an API token's metadata; the plaintext is never stored.
type Token struct {
	ID               int64
	OrgID            uint32
	Name             string
	Kind             string
	UserID           int64
	ServiceAccountID int64
	Hash             string             // hex SHA-256 of the plaintext
	LegacyScopes     []string           // api_tokens.scopes (scaffold vocabulary)
	Scopes           []authz.Permission // api_tokens.scopes_v2; nil = not migrated yet
	SiteIDs          []uint32           // nil = all sites the owner can access
	Last4            string
	Restrictions     authz.Restrictions // MCP restrictions (api_tokens.restrictions)
	CreatedBy        int64
	CreatedAt        time.Time
	LastUsedAt       *time.Time
	ExpiresAt        *time.Time
	RevokedAt        *time.Time
	// OAuthClientID makes the token an agent's OAuth client (client.go): it authenticates at /oauth/token with
	// ClientJWKS (private_key_jwt) or, without keys, a client secret whose hash is Hash; never a bearer token itself.
	OAuthClientID string
	ClientJWKS    []byte

	// Owner state, filled by TokenByHash.
	OwnerActive bool // user active, or service account neither disabled nor expired, or legacy (no owner)
	OwnerHasMFA bool // personal tokens: the user has a second factor (AAL 2 for org MFA)
	// WriteWithoutConfirmation: the owning service account skips MCP confirmations (authz.Credential).
	WriteWithoutConfirmation bool
	// AllowedCIDRs are the owning service account's networks (nil = any), checked by VerifyToken.
	AllowedCIDRs []netip.Prefix
	// Agent: the owning service account is of kind agent, with group AgentGroup and supervisor SupervisorUserID
	// (0 = none). Supervisor is the supervisor's membership in the token's org (nil = none) and SupervisorActive
	// whether their account is active, so VerifyToken checks the supervision without another query.
	Agent            bool
	AgentGroup       string
	SupervisorUserID int64
	Supervisor       *authz.Membership
	SupervisorActive bool
}

// Store is the persistence the Service needs. internal/storage/postgres implements it.
type Store interface {
	// Users
	CreateUser(ctx context.Context, u User) (User, error) // ErrConflict for a taken email
	UserByEmail(ctx context.Context, email string) (User, error)
	UserByID(ctx context.Context, id int64) (User, error)
	SetPasswordHash(ctx context.Context, userID int64, hash string) error
	MarkEmailVerified(ctx context.Context, userID int64) error
	SetTOTP(ctx context.Context, userID int64, secretEnc []byte, step int64) error // nil secret disables TOTP
	ConsumeTOTPStep(ctx context.Context, userID int64, step int64) (bool, error)   // false = step already used
	ReplaceRecoveryCodes(ctx context.Context, userID int64, hashes [][]byte) error
	UseRecoveryCode(ctx context.Context, userID int64, hash []byte) (bool, error)

	// Passkeys
	AddPasskey(ctx context.Context, p Passkey) (Passkey, error)
	ListPasskeys(ctx context.Context, userID int64) ([]Passkey, error)
	UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, backupState, uvInitialized bool) error

	// Sessions and login attempts
	CreateSession(ctx context.Context, s Session) (Session, error)
	SessionByHash(ctx context.Context, hash []byte) (Session, error)
	TouchSession(ctx context.Context, id int64) error
	TouchSessionOrg(ctx context.Context, sessionID int64, orgID uint32) error
	SessionOrgActivity(ctx context.Context, sessionID int64) (map[uint32]time.Time, error)
	RevokeSession(ctx context.Context, id int64) error
	RevokeUserSessions(ctx context.Context, userID, exceptID int64) error
	CreateLoginAttempt(ctx context.Context, hash []byte, userID int64, expiresAt time.Time) error
	LoginAttemptByHash(ctx context.Context, hash []byte) (LoginAttempt, error) // unexpired only
	// TryLoginAttempt counts one second-factor try of an unexpired attempt that has had fewer than maxTries and returns
	// it with the tries so far (Failures); ErrNotFound when it is gone, expired or used up.
	TryLoginAttempt(ctx context.Context, hash []byte, maxTries int) (LoginAttempt, error)
	DeleteLoginAttempt(ctx context.Context, hash []byte) error // ErrNotFound when it was already gone

	// Orgs, memberships, grants
	OrgPolicy(ctx context.Context, orgID uint32) (authz.OrgPolicy, error)
	AddMembership(ctx context.Context, orgID uint32, userID int64, m authz.Membership, createdBy int64) error
	Membership(ctx context.Context, orgID uint32, userID int64) (authz.Membership, error)
	UserGrants(ctx context.Context, userID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error)
	ServiceAccountGrants(ctx context.Context, saID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error)

	// Invitations
	CreateInvitation(ctx context.Context, inv Invitation) (Invitation, error) // ErrConflict: open invitation exists
	InvitationByHash(ctx context.Context, hash []byte) (Invitation, error)
	// AcceptInvitation atomically marks the invitation accepted (if still open), adds the membership and site
	// grants, and marks the email verified if verifyEmail. ErrInvitationInvalid if it was no longer open.
	AcceptInvitation(ctx context.Context, inv Invitation, userID int64, verifyEmail bool) error
	RevokeInvitation(ctx context.Context, orgID uint32, id int64) error
	// RenewInvitation sets a new token hash, expiry, delivery and inviter on an open invitation (ErrNotFound if none).
	RenewInvitation(ctx context.Context, inv Invitation) error

	// Service accounts and tokens
	CreateServiceAccount(ctx context.Context, sa ServiceAccount) (ServiceAccount, error)
	// EnsureIngestServiceAccount returns the org's service account of approved ingest tokens (one per org, marked as
	// such, not found by name), creating it from sa when there is none (created), and grants it Site admin on siteID.
	// Concurrent calls create one account.
	EnsureIngestServiceAccount(ctx context.Context, sa ServiceAccount, siteID uint32) (out ServiceAccount, created bool, err error)
	ServiceAccountByID(ctx context.Context, orgID uint32, id int64) (ServiceAccount, error)
	CreateToken(ctx context.Context, t Token) (Token, error)
	TokenByHash(ctx context.Context, hash string) (Token, error)          // any state; bumps last_used_at at most once per minute
	TokenByID(ctx context.Context, orgID uint32, id int64) (Token, error) // like TokenByHash
	TokenByClientID(ctx context.Context, clientID string) (Token, error)  // an agent's OAuth client, any org; like TokenByHash
	// RotateClientCredential replaces the secret hash and public keys of a live OAuth client (ErrNotFound otherwise).
	RotateClientCredential(ctx context.Context, orgID uint32, id int64, hash string, jwks []byte) error
	SetWriteWithoutConfirmation(ctx context.Context, orgID uint32, saID int64, enabled bool) error
	RevokeToken(ctx context.Context, orgID uint32, id int64) error
	SetTokenRestrictions(ctx context.Context, orgID uint32, id int64, r authz.Restrictions) error
	RevokeAgentTokens(ctx context.Context, orgID uint32) (int64, error) // every token of the org's agent accounts
	// IngestTokens lists the unrevoked, unexpired service tokens whose scopes may hold ingest:write, with owner state
	// (the collector's token registry, ingest.go). TouchTokens sets last_used_at of the given tokens to now, at most once
	// a minute each.
	IngestTokens(ctx context.Context) ([]Token, error)
	TouchTokens(ctx context.Context, ids []int64) error

	// Migration step M2
	UnownedTokens(ctx context.Context) ([]Token, error)
	AssignLegacyServiceAccount(ctx context.Context, t Token, saName string, scopes []authz.Permission) error
	EnsureTokenOwnerConstraint(ctx context.Context) error

	// Setup (§5.9) and one-time links
	CountUsers(ctx context.Context) (int64, error)
	CountOrgs(ctx context.Context) (int64, error)
	// Bootstrap creates the first user in one transaction; ErrConflict if any user exists (§5.9).
	Bootstrap(ctx context.Context, b BootstrapRows) (BootstrapResult, error)
	CreateLink(ctx context.Context, hash []byte, purpose string, userID int64, expiresAt time.Time) error
	// UseLink consumes an open, unexpired link of one of purposes; ErrNotFound otherwise.
	UseLink(ctx context.Context, hash []byte, purposes ...string) (purpose string, userID int64, err error)

	// Account (/me)
	UpdateUserProfile(ctx context.Context, userID int64, name, locale string) error
	DeletePasskey(ctx context.Context, userID, id int64) error
	RenamePasskey(ctx context.Context, userID, id int64, name string) error // ErrNotFound for other users' passkeys
	CountRecoveryCodes(ctx context.Context, userID int64) (int, error)      // unused codes
	SetUserStatus(ctx context.Context, userID int64, status string) error   // active | disabled
	ListSessions(ctx context.Context, userID int64) ([]Session, error)      // active sessions only
	RevokeUserSession(ctx context.Context, userID, id int64) error
	ListTokens(ctx context.Context, f TokenFilter) ([]Token, error) // unrevoked tokens
	RevokePersonalToken(ctx context.Context, userID, id int64) error
	// RevokeRecentCredentials revokes the user's personal tokens and OAuth grants created since (§5.4).
	RevokeRecentCredentials(ctx context.Context, userID int64, since time.Time) error

	// Org administration
	ListMembers(ctx context.Context, orgID uint32) ([]Member, error)
	UpdateMembership(ctx context.Context, orgID uint32, userID int64, m authz.Membership) error
	RevokeInvitationsBy(ctx context.Context, orgID uint32, inviterID int64, roles []authz.OrgRole) (int64, error)
	// RemoveMember deletes the membership (site grants cascade), revokes the member's tokens and open invitations in
	// the org and disables (reassignTo 0) or reassigns the service accounts they created, in one transaction.
	RemoveMember(ctx context.Context, orgID uint32, userID, reassignTo int64) (RemovalResult, error)
	CreatedServiceAccounts(ctx context.Context, orgID uint32, userID int64) ([]ServiceAccount, error)
	UpsertSiteGrant(ctx context.Context, orgID, siteID uint32, userID int64, g authz.SiteGrant, createdBy int64) error
	DeleteSiteGrant(ctx context.Context, orgID, siteID uint32, userID int64) error
	ListInvitations(ctx context.Context, orgID uint32) ([]Invitation, error) // open invitations
	ListServiceAccounts(ctx context.Context, orgID uint32) ([]ServiceAccount, error)
	UpdateServiceAccount(ctx context.Context, sa ServiceAccount) error
	DeleteServiceAccount(ctx context.Context, orgID uint32, id int64) error
	UpdateOrgPolicy(ctx context.Context, orgID uint32, p authz.OrgPolicy, updatedBy int64) error
}

// BootstrapRows is the input of Store.Bootstrap: the first user (instance admin, verified), and an org (+ site)
// to create when no org exists. With existing orgs the user becomes owner of all of them and nothing is created.
type BootstrapRows struct {
	User    User
	OrgName string
	Site    *sites.Site // Name, Domain, Timezone, Currency; nil = no site
}

// BootstrapResult reports what Bootstrap created.
type BootstrapResult struct {
	User       User
	OrgIDs     []uint32 // orgs the user owns
	CreatedOrg bool
	SiteID     uint32 // 0 = no site created
}

// TokenFilter selects tokens; zero fields do not filter.
type TokenFilter struct {
	OrgID            uint32
	UserID           int64
	ServiceAccountID int64
}

// Member is a user's membership in an org.
type Member struct {
	User        User // ID, Email, Name, EmailVerifiedAt, LastLoginAt, Status, Locale
	HasMFA      bool
	Role        authz.OrgRole
	VisitorData bool
	SiteGrants  []InvitedSiteGrant // the member's site grants in this org
	CreatedAt   time.Time
}

// RemovalResult is what RemoveMember revoked, disabled or reassigned.
type RemovalResult struct {
	TokensRevoked      int64
	InvitationsRevoked int64
	ServiceAccounts    []int64 // disabled or reassigned
}
