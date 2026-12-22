package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// Admin commands. They call iam with a system principal: no role checks (the operator has
// database access anyway) but every invariant holds, and actions are audited with actor_type cli.

var system = authz.Principal{Kind: authz.KindSystem}

type cli struct {
	cfg   config.Config
	db    *postgres.DB
	svc   *iam.Service
	audit *audit.Writer
}

// openCLI loads the config, migrates if ADNEK_MIGRATE_ON_START is set (like the server) and opens the database.
func openCLI(ctx context.Context) (*cli, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if cfg.MigrateOnStart {
		if err := postgres.Migrate(ctx, cfg.PostgresURL); err != nil {
			return nil, err
		}
	}
	db, err := postgres.Open(ctx, cfg.PostgresURL)
	if err != nil {
		return nil, err
	}
	key, err := cfg.Key()
	if err != nil {
		db.Close()
		return nil, err
	}
	svc, err := iam.New(db, iam.Config{SecretKey: key})
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err := svc.MigrateLegacyTokens(ctx); err != nil { // M2 must precede tokens with owners only
		db.Close()
		return nil, err
	}
	if err := db.EnsureAuditPartitions(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return &cli{cfg: cfg, db: db, svc: svc, audit: &audit.Writer{Store: db}}, nil
}

func (c *cli) Close() { c.db.Close() }

func (c *cli) link(path, token string) string {
	return strings.TrimRight(c.cfg.BaseURL, "/") + path + "?token=" + token
}

func (c *cli) log(ctx context.Context, e audit.Event) {
	e.ActorType, e.ActorLabel = audit.ActorCLI, "adnek CLI"
	c.audit.Write(ctx, e)
}

// mapScopes accepts new permission strings and, with a deprecation warning, the scaffold names (§3.3).
func mapScopes(list string, stderr io.Writer) ([]authz.Permission, error) {
	var out []authz.Permission
	for s := range strings.SplitSeq(list, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if ps, err := authz.ParseScopes([]string{s}); err == nil {
			out = append(out, ps...)
			continue
		}
		legacy := authz.MapLegacyScopes([]string{s})
		if legacy == nil {
			return nil, fmt.Errorf("%w: unknown scope %q (use permission names such as stats:read, config:write, ingest:write)", errUsage, s)
		}
		names := make([]string, len(legacy))
		for i, p := range legacy {
			names[i] = string(p)
		}
		if s == "admin" {
			names = []string{"every admin permission"}
		}
		fmt.Fprintf(stderr, "warning: scope %q is deprecated; using %s (removed in v1.0)\n", s, strings.Join(names, ","))
		out = append(out, legacy...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// parseExpiry parses --expires: "never", "<n>d" or a Go duration.
func parseExpiry(s string) (time.Duration, bool, error) {
	switch {
	case s == "never":
		return 0, true, nil
	case strings.HasSuffix(s, "d"):
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return 0, false, fmt.Errorf("%w: invalid --expires %q", errUsage, s)
		}
		return time.Duration(n) * 24 * time.Hour, false, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, false, fmt.Errorf("%w: invalid --expires %q (e.g. 90d, 720h or never)", errUsage, s)
	}
	return d, false, nil
}

func parseSiteIDs(s string) ([]uint32, error) {
	if s == "" {
		return nil, nil
	}
	var out []uint32
	for f := range strings.SplitSeq(s, ",") {
		n, err := strconv.ParseUint(strings.TrimSpace(f), 10, 32)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("%w: invalid --site-ids %q", errUsage, s)
		}
		out = append(out, uint32(n))
	}
	return out, nil
}

// serviceToken creates a service token, creating the service account saName (role) if it does not exist (M5: tokens
// always have an owner).
func (c *cli) serviceToken(ctx context.Context, orgID uint32, saName string, role authz.OrgRole, req iam.TokenRequest) (string, iam.Token, iam.ServiceAccount, error) {
	list, err := c.svc.ServiceAccounts(ctx, orgID)
	if err != nil {
		return "", iam.Token{}, iam.ServiceAccount{}, err
	}
	i := slices.IndexFunc(list, func(sa iam.ServiceAccount) bool { return sa.Name == saName })
	var sa iam.ServiceAccount
	if i >= 0 {
		sa = list[i]
	} else {
		if sa, err = c.svc.CreateServiceAccount(ctx, system, iam.NewServiceAccount{OrgID: orgID, Name: saName, Kind: "ci", Role: role,
			Description: "Created by adnek CLI"}); err != nil {
			return "", iam.Token{}, sa, err
		}
		c.log(ctx, audit.Event{OrgID: orgID, Action: "service_account.created", TargetType: "service_account", TargetID: strconv.FormatInt(sa.ID, 10),
			Details: map[string]any{"role": role}})
	}
	plain, t, err := c.svc.CreateServiceToken(ctx, system, sa.ID, req)
	if err != nil {
		return "", t, sa, err
	}
	c.log(ctx, audit.Event{OrgID: orgID, Action: "token.created", TargetType: "token", TargetID: strconv.FormatInt(t.ID, 10),
		Details: map[string]any{"kind": t.Kind, "service_account_id": sa.ID}})
	return plain, t, sa, nil
}

func scopeNames(ps []authz.Permission) string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = string(p)
	}
	return strings.Join(names, ",")
}

// tokenCreate implements "token create"; args start with the "create" subcommand.
func tokenCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "create" { //nolint:gosec // G602 false positive: length checked first
		return fmt.Errorf("%w: expected \"token create\"", errUsage)
	}
	fs := newFlags("token create", stderr)
	orgID := fs.Uint("org-id", 0, "organization id (required)")
	name := fs.String("name", "", "token name (required)")
	scopeList := fs.String("scopes", string(authz.StatsRead), "comma-separated permissions, e.g. stats:read,config:write,ingest:write")
	expires := fs.String("expires", "90d", "lifetime: <n>d, a duration such as 720h, or never (if the org allows it)")
	saName := fs.String("service-account", "", "service account that owns the token (created if missing; default: the token name)")
	role := fs.String("role", string(authz.RoleAdmin), "role of a newly created service account: admin, analyst, viewer or member")
	siteList := fs.String("site-ids", "", "restrict the token to these comma-separated site ids")
	if err := parse(fs, args[1:]); err != nil { //nolint:gosec // G602 false positive: len(args) > 0 here
		return err
	}
	if *orgID == 0 || *orgID > 1<<32-1 || strings.TrimSpace(*name) == "" {
		return fmt.Errorf("%w: --org-id and --name are required", errUsage)
	}
	scopes, err := mapScopes(*scopeList, stderr)
	if err != nil {
		return err
	}
	ttl, never, err := parseExpiry(*expires)
	if err != nil {
		return err
	}
	siteIDs, err := parseSiteIDs(*siteList)
	if err != nil {
		return err
	}
	if *saName == "" {
		*saName = strings.TrimSpace(*name)
	}
	c, err := openCLI(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	plain, t, sa, err := c.serviceToken(ctx, uint32(*orgID), *saName, authz.OrgRole(*role), iam.TokenRequest{
		OrgID: uint32(*orgID), Name: strings.TrimSpace(*name), Scopes: scopes, SiteIDs: siteIDs, TTL: ttl, NeverExpires: never,
	})
	if errors.Is(err, iam.ErrNotFound) {
		return fmt.Errorf("org %d not found", *orgID)
	}
	if err != nil {
		return err
	}
	exp := "never"
	if t.ExpiresAt != nil {
		exp = t.ExpiresAt.UTC().Format(time.DateOnly)
	}
	fmt.Fprintf(stderr, "token %d of service account %q in org %d (scopes %s, expires %s); shown only once:\n",
		t.ID, sa.Name, t.OrgID, scopeNames(t.Scopes), exp)
	_, err = fmt.Fprintln(stdout, plain)
	return err
}

func bootstrap(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("bootstrap", stderr)
	org := fs.String("org", "", "organization name (new installs)")
	site := fs.String("site", "", "site name (new installs)")
	domain := fs.String("domain", "", "site domain, e.g. example.com")
	tz := fs.String("timezone", "UTC", "IANA timezone of the site's reports")
	currency := fs.String("currency", "EUR", "ISO 4217 currency of the site's revenue values")
	email := fs.String("admin-email", "", "first administrator (owner of every org, instance admin); prints a one-time setup link")
	name := fs.String("name", "", "the administrator's display name")
	withToken := fs.Bool("with-token", false, "also create service account \"bootstrap\" (admin) with a 30-day token, for scripted setups")
	if err := parse(fs, args); err != nil {
		return err
	}
	*org, *site, *domain = strings.TrimSpace(*org), strings.TrimSpace(*site), strings.ToLower(strings.TrimSpace(*domain))
	*currency = strings.ToUpper(strings.TrimSpace(*currency))
	if *email == "" && (*org == "" || *site == "" || *domain == "") {
		return fmt.Errorf("%w: --org, --site and --domain are required without --admin-email", errUsage)
	}
	if *site != "" && *domain == "" {
		return fmt.Errorf("%w: --site needs --domain", errUsage)
	}
	// Validate before anything is written.
	if _, err := time.LoadLocation(*tz); err != nil || *tz == "" {
		return fmt.Errorf("%w: invalid --timezone %q", errUsage, *tz)
	}
	if !sites.ValidCurrency(*currency) {
		return fmt.Errorf("%w: invalid --currency %q (ISO 4217 code, e.g. EUR)", errUsage, *currency)
	}
	newSite := sites.Site{Name: *site, Domain: *domain, Timezone: *tz, Currency: *currency}
	if *site != "" {
		_ = newSite.ApplyPreset("")
		if err := newSite.Normalize(); err != nil { // the same rules as sites created in the web UI
			return fmt.Errorf("%w: %w", errUsage, err)
		}
	}
	if *email != "" {
		if _, err := iam.NormalizeEmail(*email); err != nil {
			return fmt.Errorf("%w: invalid --admin-email", errUsage)
		}
	}
	c, err := openCLI(ctx)
	if err != nil {
		return err
	}
	defer c.Close()

	var orgID, siteID uint32
	if *email != "" {
		res, err := c.svc.BootstrapAdmin(ctx, iam.Bootstrap{Email: *email, Name: *name, OrgName: *org, SiteName: *site, Domain: *domain,
			Timezone: *tz, Currency: *currency})
		if errors.Is(err, iam.ErrConflict) {
			return errors.New("a user exists already; use `adnek user create` or invite people from the web UI")
		}
		if err != nil {
			return err
		}
		c.log(ctx, audit.Event{Action: "instance.setup", TargetType: "user", TargetID: strconv.FormatInt(res.User.ID, 10),
			Details: map[string]any{"org_ids": res.OrgIDs, "created_org": res.CreatedOrg}})
		tok, _, err := c.svc.RecoveryLink(ctx, res.User.ID)
		if err != nil {
			return err
		}
		orgID, siteID = res.OrgIDs[0], res.SiteID
		what := "owner of org " + strconv.FormatUint(uint64(orgID), 10) + " (created)"
		if !res.CreatedOrg {
			what = fmt.Sprintf("owner of all %d existing orgs (upgrade from a token-only install; --org/--site ignored)", len(res.OrgIDs))
		}
		fmt.Fprintf(stdout, "admin:     %s, instance admin, %s\nsetup:     %s\n           (one-time link, valid 24 h: set the password there)\n",
			res.User.Email, what, c.link("/reset-password", tok))
	} else {
		o, err := c.db.CreateOrg(ctx, *org)
		if err != nil {
			return err
		}
		c.log(ctx, audit.Event{OrgID: o.ID, Action: "org.created", TargetType: "org", TargetID: strconv.FormatUint(uint64(o.ID), 10),
			Details: map[string]any{"name": o.Name}})
		s, err := c.db.AddSite(ctx, o.ID, newSite)
		if err != nil {
			return err
		}
		c.log(ctx, audit.Event{OrgID: o.ID, SiteID: s.ID, Action: "site.created", TargetType: "site", TargetID: strconv.FormatUint(uint64(s.ID), 10),
			Details: map[string]any{"name": s.Name, "domain": s.Domain}})
		orgID, siteID, *withToken = o.ID, s.ID, true
		fmt.Fprintln(stderr, "note: no user was created; run `adnek bootstrap --admin-email you@example.com` to sign in to the web UI with a password")
	}
	if *withToken {
		plain, t, _, err := c.serviceToken(ctx, orgID, "bootstrap", authz.RoleAdmin, iam.TokenRequest{
			OrgID: orgID, Name: "bootstrap", Scopes: authz.RoleAdmin.Permissions(true), TTL: 30 * 24 * time.Hour,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "org id:    %d\napi token: %s\n           (service account bootstrap, role admin, expires %s; shown only once)\n",
			orgID, plain, t.ExpiresAt.UTC().Format(time.DateOnly))
	}
	if siteID != 0 {
		snippet, err := c.snippet(ctx, orgID, siteID)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "site id:   %d\n\nTracking snippet:\n  %s\n", siteID, snippet)
		return err
	}
	return nil
}

// snippet is the site's tracking snippet, built like the UI's (sites.Snippet).
func (c *cli) snippet(ctx context.Context, orgID, siteID uint32) (string, error) {
	org, err := c.db.ListSitesByOrg(ctx, orgID)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(org, func(s sites.Site) bool { return s.ID == siteID })
	if i < 0 {
		return "", fmt.Errorf("site %d not found", siteID)
	}
	p, err := c.db.GetPrivacy(ctx, orgID, siteID)
	if err != nil {
		return "", err
	}
	s := org[i]
	s.Privacy = &p
	return sites.Snippet(c.cfg.BaseURL, s, org, nil), nil // a new site is in no site group
}

// userCmd implements "user create|reset-password|verify-email|instance-admin".
func userCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: expected \"user create|reset-password|verify-email|instance-admin\"", errUsage)
	}
	sub := args[0] //nolint:gosec // G602 false positive: length checked first
	fs := newFlags("user "+sub, stderr)
	email := fs.String("email", "", "the user's email address (required)")
	var (
		orgID         *uint
		role          *string
		name          *string
		grant, revoke *bool
	)
	switch sub {
	case "create":
		orgID = fs.Uint("org-id", 0, "organization to add the user to (required)")
		role = fs.String("role", string(authz.RoleViewer), "org role: owner, admin, analyst, viewer, member, billing")
		name = fs.String("name", "", "display name")
	case "reset-password", "verify-email":
	case "instance-admin":
		grant = fs.Bool("grant", false, "make the user an instance admin (instance-wide audit log)")
		revoke = fs.Bool("revoke", false, "take the instance admin flag away")
	default:
		return fmt.Errorf("%w: unknown user command %q", errUsage, sub)
	}
	if err := parse(fs, args[1:]); err != nil { //nolint:gosec // G602 false positive: len(args) >= 1 checked at the top
		return err
	}
	if _, err := iam.NormalizeEmail(*email); err != nil {
		return fmt.Errorf("%w: --email is required", errUsage)
	}
	if sub == "create" && (*orgID == 0 || *orgID > 1<<32-1 || !authz.OrgRole(*role).Valid()) {
		return fmt.Errorf("%w: --org-id and a valid --role are required", errUsage)
	}
	if sub == "instance-admin" && *grant == *revoke {
		return fmt.Errorf("%w: give exactly one of --grant or --revoke", errUsage)
	}
	c, err := openCLI(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	u, err := c.svc.UserByEmail(ctx, *email)
	switch {
	case errors.Is(err, iam.ErrNotFound) && sub == "create":
		// The operator vouches for the address (§5.4).
		if u, err = c.svc.CreateUser(ctx, iam.NewUser{Email: *email, Name: *name, Verified: true}); err != nil {
			return err
		}
		c.log(ctx, audit.Event{Action: "user.created", TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10)})
	case errors.Is(err, iam.ErrNotFound):
		return fmt.Errorf("no user with email %s", *email)
	case err != nil:
		return err
	}
	uid := strconv.FormatInt(u.ID, 10)
	switch sub {
	case "instance-admin":
		if err := c.db.SetInstanceAdmin(ctx, u.ID, *grant); err != nil {
			return err
		}
		action, state := "instance.admin_granted", "is"
		if *revoke {
			action, state = "instance.admin_revoked", "is no longer"
		}
		c.log(ctx, audit.Event{Action: action, TargetType: "user", TargetID: uid})
		_, err = fmt.Fprintf(stdout, "%s %s an instance admin\n", u.Email, state)
		return err
	case "verify-email":
		if err := c.svc.VerifyEmail(ctx, u.ID); err != nil {
			return err
		}
		c.log(ctx, audit.Event{Action: "user.email_verified", TargetType: "user", TargetID: uid})
		_, err = fmt.Fprintf(stdout, "%s is verified\n", u.Email)
		return err
	case "create":
		m := authz.Membership{Role: authz.OrgRole(*role)}
		if err := c.svc.AddMember(ctx, system, uint32(*orgID), u.ID, m); err != nil { //nolint:gosec // G115: --org-id is checked to be <= MaxUint32 above
			if errors.Is(err, iam.ErrNotFound) {
				return fmt.Errorf("org %d not found", *orgID)
			}
			if errors.Is(err, iam.ErrConflict) {
				return fmt.Errorf("%s is already a member of org %d", u.Email, *orgID)
			}
			return err
		}
		c.log(ctx, audit.Event{OrgID: uint32(*orgID), Action: "member.added", TargetType: "user", TargetID: uid, Details: map[string]any{"role": m.Role}}) //nolint:gosec // G115: --org-id is checked to be <= MaxUint32 above
		fmt.Fprintf(stdout, "%s is %s of org %d\n", u.Email, m.Role, *orgID)
		if u.PasswordHash != "" || u.HasPasskey {
			return nil // existing account: it signs in as before
		}
	}
	tok, purpose, err := c.svc.RecoveryLink(ctx, u.ID)
	if err != nil {
		return err
	}
	c.log(ctx, audit.Event{Action: "auth.password_reset_requested", TargetType: "user", TargetID: uid, Details: map[string]any{"link": purpose}})
	valid := "30 min"
	if purpose == iam.LinkAccountSetup {
		valid = "24 h"
	}
	_, err = fmt.Fprintf(stdout, "one-time link (valid %s, %s):\n%s\n", valid, strings.ReplaceAll(purpose, "_", " "), c.link("/reset-password", tok))
	return err
}
