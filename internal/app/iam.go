package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/oauth"
	"github.com/adnek-com/adnek/internal/sso"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// migratePostgres applies the schema migrations and the M2 data step: every legacy token gets its
// own legacy service account, then the token owner constraint is added. Idempotent.
func migratePostgres(ctx context.Context, url string, log *slog.Logger) error {
	if err := postgres.Migrate(ctx, url); err != nil {
		return err
	}
	db, err := postgres.Open(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	svc, err := iam.New(db, iam.Config{})
	if err != nil {
		return err
	}
	n, err := svc.MigrateLegacyTokens(authz.System(ctx)) // a migration step: every org
	if err != nil {
		return fmt.Errorf("migrate legacy tokens: %w", err)
	}
	if n > 0 && log != nil {
		log.Info("legacy tokens migrated to service accounts", "tokens", n)
	}
	return nil
}

// testOAuthDeps lets integration tests adjust the OAuth collaborators (a CIMD client that reaches loopback).
// ponytail: package-level test seam; Run takes no options yet. Never set outside tests.
var testOAuthDeps func(*oauth.Deps)

// testSSOAllow replaces the SSO egress guard in integration tests (the test IdP listens on loopback, which
// ADNEK_SSO_PRIVATE_ISSUERS does not open). Never set outside tests.
var testSSOAllow func(netip.Addr) bool

// identity is the IAM side of the api and mcp roles: user management, authentication, audit log and email.
type identity struct {
	svc   *iam.Service
	auth  *auth.Authenticator
	audit *audit.Writer
	mail  mail.Sender
	job   *audit.Job
	oauth *oauth.Server // nil: OAuth is off (ADNEK_BASE_URL not https or loopback); /mcp then takes static tokens only
	sso   *sso.Service  // nil: no ADNEK_SECRET_KEY (client secrets are stored encrypted)
}

// warnWithoutSecretKey logs once what is off without ADNEK_SECRET_KEY (docs/configuration.md "Without a secret key").
func warnWithoutSecretKey(cfg config.Config, log *slog.Logger) {
	if cfg.SecretKey != "" {
		return
	}
	off := []string{"single sign-on (503)", "notification channels (Slack, Teams, webhooks)",
		"authenticator apps (TOTP)", "passkeys", "embed tokens (503)"}
	if cfg.PseudonymKey == "" { // the pseudonym key falls back to the secret key
		off = append(off, "user ids (dropped by the collector, adnek_collector_dropped_total{reason=\"user_id_no_key\"})",
			"links to visits and visitors after a restart", "audit id hashes across restarts")
	}
	log.Warn("ADNEK_SECRET_KEY is not set, these features are off: " + strings.Join(off, "; ") +
		". Password sign-in works. Generate a key with: openssl rand -base64 32")
}

func newIdentity(cfg config.Config, pg *postgres.DB, log *slog.Logger) (identity, error) {
	key, err := cfg.Key()
	if err != nil {
		return identity{}, err
	}
	rpID, origins := cfg.Passkey()
	switch {
	case key == nil: // logged once by warnWithoutSecretKey
		rpID = ""
	case net.ParseIP(rpID) != nil:
		log.Warn("passkeys are disabled: WebAuthn needs a domain name, not an IP address (set ADNEK_BASE_URL or ADNEK_PASSKEY_RP_ID)")
		rpID = ""
	}
	prev, err := cfg.PreviousKey()
	if err != nil {
		return identity{}, err
	}
	svc, err := iam.New(pg, iam.Config{SecretKey: key, PreviousKey: prev, RPID: rpID, RPOrigins: origins})
	if err != nil {
		return identity{}, err
	}
	var sender mail.Sender = mail.Noop{Log: log}
	if cfg.SMTPURL != "" {
		s, err := mail.NewSMTP(cfg.SMTPURL, cfg.SMTPPassword, cfg.MailFrom)
		if err != nil {
			return identity{}, err
		}
		sender = s
	} else {
		log.Info("SMTP is not configured: invitation links are shown to the inviter, reset links come from `adnek user reset-password`")
	}
	id := identity{
		svc: svc, auth: auth.New(svc, cfg.TrustedProxies), mail: sender,
		audit: &audit.Writer{Store: pg, Log: log},
		job:   &audit.Job{Store: pg, Log: log, RetentionMonths: cfg.AuditRetentionMonths},
	}
	deps := oauth.Deps{
		Store: pg, ClientIP: id.auth.ClientIP, Audit: id.audit, Log: log,
		Session: func(r *http.Request) (authz.Principal, error) { // consent is session only
			c, err := r.Cookie(auth.CookieName)
			if err != nil {
				return authz.Principal{}, err
			}
			p, _, err := svc.AuthenticateSession(r.Context(), c.Value)
			return p, err
		},
	}
	if testOAuthDeps != nil {
		testOAuthDeps(&deps)
	}
	if key != nil {
		sealer, err := iam.NewSealer(key, prev)
		if err != nil {
			return identity{}, err
		}
		allow := egress.PublicIP
		if cfg.SSOPrivateIssuers { // self-hosted IdPs on the internal network (Keycloak, ADFS)
			allow = egress.InternalIP // still not loopback, link-local or cloud metadata
		}
		if testSSOAllow != nil {
			allow = testSSOAllow
		}
		if id.sso, err = sso.New(pg, svc, sso.Config{
			BaseURL: cfg.BaseURL, Sealer: sealer, HTTP: egress.NewClient(10*time.Second, allow, nil), AllowHTTP: cfg.SSOPrivateIssuers,
			Audit: id.audit.Write, Client: id.auth.Client,
		}); err != nil {
			return identity{}, err
		}
	}
	ocfg := oauth.Config{BaseURL: strings.TrimRight(cfg.BaseURL, "/"), DCR: cfg.OAuthDCR}
	if key != nil { // agents' client-credentials tokens are signed: every replica must accept what another issued
		m := hmac.New(sha256.New, key)
		m.Write([]byte("adnek agent access token v1"))
		ocfg.TokenKey, deps.Agents = m.Sum(nil), svc
	}
	if id.sso != nil {
		deps.IDJAG = id.sso // identity assertion grants from the IdPs of OIDC connections
	}
	id.oauth, err = oauth.New(ocfg, deps)
	if err != nil {
		log.Warn("OAuth for MCP clients is off: " + err.Error() + "; /mcp accepts personal and service tokens only")
		id.oauth = nil
	} else {
		id.auth.OAuth = id.oauth
	}
	return id, nil
}

// bootstrap creates the first admin from ADNEK_ADMIN_EMAIL, or prints a one-time setup URL, while no user exists.
// On an install with orgs but no users (token-only upgrade) the admin becomes owner of all orgs.
func (id identity) bootstrap(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	need, err := id.svc.SetupRequired(ctx)
	if err != nil {
		return err
	}
	if !need {
		warnAdminPassword(ctx, id.svc, cfg, log)
		return nil
	}
	if cfg.AdminEmail != "" {
		res, err := id.svc.BootstrapAdmin(ctx, iam.Bootstrap{Email: cfg.AdminEmail, Password: cfg.AdminPassword, OrgName: cfg.AdminOrg})
		if errors.Is(err, iam.ErrConflict) {
			return nil // another pod was first
		}
		if err != nil {
			return fmt.Errorf("ADNEK_ADMIN_EMAIL bootstrap: %w", err)
		}
		id.audit.Write(ctx, audit.Event{ActorType: audit.ActorSystem, ActorLabel: "ADNEK_ADMIN_EMAIL", Action: "instance.setup",
			TargetType: "user", TargetID: fmt.Sprint(res.User.ID), Details: map[string]any{"org_ids": res.OrgIDs, "created_org": res.CreatedOrg}})
		log.Info("first administrator created from ADNEK_ADMIN_EMAIL", "orgs", len(res.OrgIDs))
		return nil
	}
	tok, err := id.svc.SetupToken(ctx)
	if err != nil || tok == "" {
		return err
	}
	// The setup URL is the documented way to claim a fresh instance (T10): it goes to the operator's log only, at
	// INFO (not WARN, which aggregators forward to alert channels); single use, dead once any user exists.
	log.Info("no user exists yet: open the setup URL to create the first administrator (or run `adnek bootstrap --admin-email`)",
		"setup_url", strings.TrimRight(cfg.BaseURL, "/")+"/setup?token="+tok)
	return nil
}

// warnAdminPassword warns at every start while ADNEK_ADMIN_PASSWORD is still the password of the administrator it
// created: the variable stays in the container's environment (Coolify always sets it), readable to anyone with
// access to the deployment.
func warnAdminPassword(ctx context.Context, svc *iam.Service, cfg config.Config, log *slog.Logger) {
	if cfg.AdminEmail == "" || cfg.AdminPassword == "" {
		return
	}
	u, err := svc.UserByEmail(ctx, cfg.AdminEmail)
	if err != nil || u.PasswordHash == "" {
		return
	}
	if ok, _, _ := iam.CheckPassword(u.PasswordHash, cfg.AdminPassword); ok {
		log.Warn("ADNEK_ADMIN_PASSWORD is still the first administrator's password: change it in the web UI, " +
			"then remove the variable from the deployment")
	}
}
