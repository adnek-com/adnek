package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/mcpserver"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/oauth"
	"github.com/adnek-com/adnek/internal/observability"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// newEngine is the analytics engine of the api and mcp roles: the catalog with the per-org goal, calculated-metric
// and channel-rule sources (cached), the site registry and the error triage states.
func newEngine(cfg config.Config, pg *postgres.DB, reg *sites.Registry, ch *clickhouse.DB) (*semantic.Engine, *semantic.Catalog) {
	cat := semantic.DefaultCatalog().WithSessionTimeout(cfg.SessionTimeout) // visits in the sessions table
	eng := semantic.NewEngine(ch.Conn, cat, cfg.QueryTimeout)
	eng.UseGoals(pg, 30*time.Second)             // goal metrics resolve per query from Postgres, cached per org
	eng.UseCalculatedMetrics(pg, 30*time.Second) // calc:<id> metrics likewise
	eng.UseChannelRules(pg, 30*time.Second)      // custom_channel: each org's rules, likewise
	eng.UseSites(reg)                            // currency amounts are never summed across currencies
	eng.UseNetwork(reg)                          // own_network channel and the site network
	eng.UseSiteZones(reg)                        // rollup days also in each non-UTC site's own zone
	eng.UseErrorStates(pg)                       // error groups read their triage states (Postgres error_groups)
	return eng, cat
}

// rowPolicies probes the row policies of the read user (docs/configuration.md "Row policies") and, when ClickHouse
// accepts their settings, makes eng send each query's tenant. Without them in place it warns, or fails with
// ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES; it always fails when the read user could read nothing adnek can use.
func rowPolicies(ctx context.Context, cfg config.Config, read *clickhouse.DB, eng *semantic.Engine, log *slog.Logger) error {
	const off = "clickhouse row policies are not in place: tenant isolation rests on adnek's own query filters " +
		"(docs/configuration.md, Row policies)"
	if cfg.ClickHouseReadURL == "" { // config.Validate refuses ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES without it
		log.Warn(off, "reason", "analytics queries run as the user of ADNEK_CLICKHOUSE_URL; set ADNEK_CLICKHOUSE_READ_URL")
		return nil
	}
	st, err := read.RowPolicies(ctx)
	if err != nil {
		return fmt.Errorf("ADNEK_CLICKHOUSE_READ_URL: %w", err)
	}
	if st.Settings {
		eng.UseRowPolicies(st.Active)
	}
	reason := "the read user has no row policies (deploy/compose/clickhouse-reader.xml)"
	switch {
	case !st.Settings:
		reason = "ClickHouse refuses custom settings: add SQL_ to custom_settings_prefixes"
	case st.Active && len(st.Open) > 0:
		reason = "the read user sees rows without an organization named, or of another one, in " + strings.Join(st.Open, ", ") +
			": a row policy is missing there or a permissive one lets them through (deploy/compose/clickhouse-reader.xml)"
	}
	switch {
	case st.Active && len(st.Open) == 0:
		log.Info("clickhouse row policies are active for the read user")
	case cfg.ClickHouseRequireRowPolicies:
		return fmt.Errorf("ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES: %s", reason)
	default:
		log.Warn(off, "reason", reason)
	}
	return nil
}

// mcpOptions are the MCP server's dependencies, the same for /mcp and `adnek mcp --stdio`; every report runs
// behind the per-org query limit lim. notifier and wapi come from newWrites.
func mcpOptions(cfg config.Config, pg *postgres.DB, chread *clickhouse.DB, eng *semantic.Engine, cat *semantic.Catalog,
	lim *querylimit.Limiter, id identity, rt mcpserver.RealtimeSource, version string, log *slog.Logger,
	notifier *notify.Service, wapi http.Handler,
) (mcpserver.Options, error) {
	visits, auditIDs, err := newVisitLog(cfg, eng, lim) // list_visits, get_visit, get_visitor_profile, list_recordings
	if err != nil {
		return mcpserver.Options{}, err
	}
	return mcpserver.Options{
		Recordings: visits, Visits: visits, AuditIDs: auditIDs,
		Sites: pg, Activity: chread, Engine: lim.Runner(eng), Catalog: cat, Auth: id.auth, Version: version,
		Realtime: rt, Goals: pg, Segments: pg, Dimensions: pg,
		CalcMetrics: pg, PropKeys: querylimit.ScopeWith(lim, eng.PropKeys),

		Transitions: querylimit.Scope(lim, eng.Transitions),
		Exception:   querylimit.Org(lim, eng.Exception),
		ErrorGroups: querylimit.Org(lim, eng.ErrorGroups), ErrorStates: pg,
		Funnels: pg, RunFunnel: querylimit.ScopeWith(lim, eng.Funnel),
		Explore: pg, Audit: id.audit,
		CrossSite: pg, Journeys: querylimit.Org(lim, eng.Journeys),
		Retention:   querylimit.Scope(lim, eng.Retention),
		Heatmap:     querylimit.Org(lim, eng.Heatmap),
		Attribution: querylimit.Org(lim, eng.Attribution), ChannelRules: pg,
		Paths: querylimit.Scope(lim, eng.Paths), Experiments: querylimit.Scope(lim, eng.Experiments),
		Bots: querylimit.Org(lim, eng.Bots), AITraffic: querylimit.Org(lim, eng.AITraffic),
		Forms: querylimit.Org(lim, eng.Forms), Media: querylimit.Org(lim, eng.Media),
		Dashboards: pg, Notify: pg,
		Orders: querylimit.Org(lim, eng.Orders), Subscriptions: querylimit.Org(lim, eng.Subscriptions),
		State: pg, Drops: dropCounts(cfg), BaseURL: cfg.BaseURL, // state and tracking tools
		SiteParallel:  cfg.QueryConcurrencyPerOrg, // get_org_state, get_digest: no more sites at once than the org's query slots
		MaxQueryBytes: cfg.MCPMaxBytesPerQuery, QueryTimeout: cfg.MCPQueryTimeout,
		// write tools (MCP concept §4.2, §6.7): the internal API they dispatch into, client_ref, approvals
		API: wapi, Writes: pg, Approvals: pg, ConfirmKey: confirmKey(cfg),
		Embed: embedAuth(cfg, pg, id.svc, log), // /mcp/embed
		// export_report's PDF: the report of POST /sites/{id}/report.pdf (the tool runs it with the caller's restrictions)
		Reports:    notifier,
		InviteMail: mail.Enabled(id.mail), // invite_member (invite.go)
	}, nil
}

// RunMCPStdio serves the MCP tools on stdin/stdout for the API token in ADNEK_TOKEN (`adnek mcp --stdio`,
// user-management §7.10) until the client closes stdin or ctx ends. It opens Postgres and ClickHouse like the mcp role,
// runs no migrations and no background jobs, and logs to stderr only (stdout carries the protocol).
func RunMCPStdio(ctx context.Context, cfg config.Config, version, token string) error {
	log, err := observability.NewLogger(cfg.LogLevel, cfg.LogFormat, os.Stderr)
	if err != nil {
		return err
	}
	slog.SetDefault(log) // mcpserver logs through slog.Default
	// The token's call limits and read budget count with its HTTP use and its other stdio sessions, as in serve.
	if cfg.ValkeyURL != "" {
		limitKey, _ := cfg.PseudonymKeyBytes()
		stopLimits, err := iam.ShareLimits(cfg.ValkeyURL, limitKey)
		if err != nil {
			return err
		}
		defer stopLimits()
	}
	pg, err := postgres.Open(ctx, cfg.PostgresURL)
	if err != nil {
		return err
	}
	defer pg.Close()
	reg := sites.NewRegistry(func(ctx context.Context) ([]sites.Site, error) {
		return pg.ListRegistrySites(authz.System(ctx)) // every site, as in serve (row-level security)
	}, cfg.SiteRefreshInterval, log)
	if err := reg.Refresh(ctx); err != nil {
		return fmt.Errorf("load sites: %w", err)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = reg.Run(ctx) }()
	chURL := cfg.ClickHouseURL
	if cfg.ClickHouseReadURL != "" { // analytics reads use the read-only user when one is configured
		chURL = cfg.ClickHouseReadURL
	}
	ch, err := clickhouse.Open(ctx, chURL)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()
	eng, cat := newEngine(cfg, pg, reg, ch)
	if err := rowPolicies(ctx, cfg, ch, eng, log); err != nil {
		return err
	}
	lim := querylimit.New(cfg.QueryConcurrencyPerOrg, 2*time.Second).Within(querylimit.New(cfg.QueryConcurrencyTotal, 2*time.Second))
	id, err := newIdentity(cfg, pg, log)
	if err != nil {
		return err
	}
	notifier, wapi, err := newWrites(cfg, pg, ch, eng, cat, lim, id, reg, log, version)
	if err != nil {
		return err
	}
	o, err := mcpOptions(cfg, pg, ch, eng, cat, lim, id, semantic.NewRealtimeCache(querylimit.Org(lim, eng.Realtime), 4*time.Second), version, log, notifier, wapi)
	if err != nil {
		return err
	}
	if cfg.ValkeyURL == "" { // this process runs no collector: its own drop counts would read as none
		o.Drops = nil
	}
	return mcpserver.ServeStdio(ctx, o, token, &mcp.StdioTransport{})
}

// writeAPI is the internal /api/v1 router the MCP write tools dispatch into (MCP concept §4.2): the REST handlers of
// the write tools (and of the reads they need: site search, the audit log) with their stores and the audit, no
// authenticator (only api.Dispatch reaches it, with the MCP caller's principal), and never mounted on the server's mux.
func writeAPI(cfg config.Config, pg *postgres.DB, eng *semantic.Engine, cat *semantic.Catalog, lim *querylimit.Limiter, id identity,
	reg *sites.Registry, log *slog.Logger, version string, notifier *notify.Service,
) http.Handler {
	mux := http.NewServeMux()
	api.Register(mux, api.Options{
		Sites: pg, Catalog: cat, Version: version, IAM: id.svc, Audit: id.audit, BaseURL: cfg.BaseURL,
		Goals: pg, GoalsChanged: eng.ForgetGoals, Segments: pg, CustomReports: pg, ResourceOrgs: pg,
		SiteWriter: pg, SitesChanged: refreshSites(reg, log), HostProofs: pg, Privacy: pg, CrossSite: pg,
		Dashboards: pg, Funnels: pg, CalcMetrics: pg, CalcChanged: eng.ForgetCalculatedMetrics, Tracking: pg, SiteKeys: pg,
		Exception: querylimit.Org(lim, eng.Exception), ErrorStates: pg, AuditLog: pg,
		Notify: notifier, // alerts, scheduled reports, webhooks and their tests (outbound.go)
	})
	return mux
}

// newWrites builds, once per process, the notifications service (alerts, reports, webhooks; without it every such MCP
// tool would answer "notifications are not available") and the internal write API on top of it. The api role's
// REST handlers, the MCP tools and the replanner share both.
func newWrites(cfg config.Config, pg *postgres.DB, chread *clickhouse.DB, eng *semantic.Engine, cat *semantic.Catalog,
	lim *querylimit.Limiter, id identity, reg *sites.Registry, log *slog.Logger, version string,
) (*notify.Service, http.Handler, error) {
	n, err := newNotifier(cfg, pg, lim.Runner(eng), chread.Activity, cat, id.mail, log)
	if err != nil {
		return nil, nil, err
	}
	n.ErrorGroups = querylimit.Org(lim, eng.ErrorGroups) // new_error_group alerts, error_group webhooks
	return n, writeAPI(cfg, pg, eng, cat, lim, id, reg, log, version, n), nil
}

// replanner plans approved MCP changes again when a person approves them (api.Options.Replan): the stores and the
// internal API wapi (newWrites) the write tools plan with. The api role needs it whether or not this process serves /mcp.
func replanner(cfg config.Config, pg *postgres.DB, eng *semantic.Engine, cat *semantic.Catalog, lim *querylimit.Limiter,
	wapi http.Handler,
) func(context.Context, authz.Principal, approval.Change) (approval.Change, error) {
	return mcpserver.Replanner(mcpserver.Options{
		Sites: pg, Catalog: cat, Goals: pg, Segments: pg, Dimensions: pg, CalcMetrics: pg, Funnels: pg, Explore: pg,
		Dashboards: pg, State: pg, Exception: querylimit.Org(lim, eng.Exception), BaseURL: cfg.BaseURL,
		API: wapi,
	})
}

// confirmKey keys the MCP confirm tokens: derived from ADNEK_SECRET_KEY, so every replica accepts the others'; nil
// without a key (mcpserver then uses a random key per process).
func confirmKey(cfg config.Config) []byte {
	key, err := cfg.Key()
	if err != nil || key == nil {
		return nil
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek mcp confirm v1"))
	return m.Sum(nil)
}

// requesters loads the current principal of the credential an MCP approval came from (api.RequesterLoader).
type requesters struct {
	iam   *iam.Service
	oauth *oauth.Server // nil: OAuth is off
}

func (r requesters) Requester(ctx context.Context, orgID uint32, cred authz.CredType, id int64) (authz.Principal, error) {
	switch cred {
	case authz.CredOAuth:
		if r.oauth != nil {
			return r.oauth.GrantPrincipal(ctx, orgID, id)
		}
	case authz.CredPersonalToken, authz.CredServiceToken, authz.CredLegacyToken, authz.CredStdio:
		return r.iam.TokenPrincipal(ctx, orgID, id)
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

// embedKey signs embed tokens (iam.MintEmbed): derived from ADNEK_SECRET_KEY, so the api role mints what every mcp
// replica accepts; nil without a key (minting answers 503, /mcp/embed refuses every token).
func embedKey(cfg config.Config) []byte {
	key, err := cfg.Key()
	if err != nil || key == nil {
		return nil
	}
	return deriveEmbedKey(key)
}

// instanceProbeKey signs the tracking host check's /healthz request (auth.InstanceProbe), the same on every replica;
// nil without ADNEK_SECRET_KEY, and /healthz then names the instance to every request.
func instanceProbeKey(cfg config.Config) []byte {
	key, err := cfg.Key()
	if err != nil || key == nil {
		return nil
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek instance probe key v1"))
	return m.Sum(nil)
}

func deriveEmbedKey(key []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek embed token v1"))
	return m.Sum(nil)
}

// embedAuth verifies the embed tokens of /mcp/embed: signed with embedKey, or with the key derived from
// ADNEK_SECRET_KEY_PREVIOUS if issued before the rotation: ADNEK_SECRET_KEY_PREVIOUS_UNTIL, else when a server first
// ran with the current key (secret_keys, recorded on every start, so a restart does not reopen the window). Tokens live
// at most 60 minutes. Without that time (Postgres unreachable) the previous key verifies nothing.
func embedAuth(cfg config.Config, pg *postgres.DB, tokens iam.TokenResolver, log *slog.Logger) *iam.EmbedAuth {
	e := &iam.EmbedAuth{Key: embedKey(cfg), Profiles: pg, Tokens: tokens, Used: pg.TouchEmbedProfile}
	if e.Key == nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m := hmac.New(sha256.New, e.Key) // a fingerprint of the key, never the key
	m.Write([]byte("adnek embed key fingerprint"))
	since, err := pg.KeyFirstSeen(ctx, hex.EncodeToString(m.Sum(nil)))
	if err != nil {
		log.Error("embed tokens: rotation time of ADNEK_SECRET_KEY unknown, tokens of ADNEK_SECRET_KEY_PREVIOUS are refused", "err", err)
	}
	if !cfg.SecretKeyPreviousUntil.IsZero() {
		since, err = cfg.SecretKeyPreviousUntil, nil
	}
	if prev, perr := cfg.PreviousKey(); perr == nil && prev != nil && err == nil {
		e.PreviousKey, e.PreviousIssuedBefore = deriveEmbedKey(prev), since
	}
	return e
}

// legacyServerProps reports whether the sites have events with the property key from before this database was
// migrated to the release whose collector accepts srv_ properties only with an ingest token, or from the day after it:
// during a rollout, collectors of the older release may still run against the migrated database (api: embed profiles
// warn).
// legacyRolloutGrace is how long after the migration older collectors may still have accepted browser srv_ properties.
const legacyRolloutGrace = 24 * time.Hour

func legacyServerProps(pg *postgres.DB, ch *clickhouse.DB) func(context.Context, uint32, []uint32, string) (bool, error) {
	return func(ctx context.Context, orgID uint32, siteIDs []uint32, key string) (bool, error) {
		since, err := pg.TrustedPropsSince(ctx)
		if err != nil {
			return false, err
		}
		return ch.HasPropBefore(ctx, orgID, siteIDs, key, since.Add(legacyRolloutGrace))
	}
}
