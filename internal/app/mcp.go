package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/mcpserver"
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

// mcpOptions are the MCP server's dependencies, the same for /mcp and `adnek mcp --stdio`; every report runs
// behind the per-org query limit lim.
func mcpOptions(cfg config.Config, pg *postgres.DB, chread *clickhouse.DB, eng *semantic.Engine, cat *semantic.Catalog,
	lim *querylimit.Limiter, id identity, rt mcpserver.RealtimeSource, version string,
) (mcpserver.Options, error) {
	visits, auditIDs, err := newVisitLog(cfg, eng, lim) // list_visits, get_visit, get_visitor_profile, list_recordings
	if err != nil {
		return mcpserver.Options{}, err
	}
	return mcpserver.Options{
		Recordings: visits, Visits: visits, AuditIDs: auditIDs,
		Sites: pg, Activity: chread, Engine: lim.Runner(eng), Catalog: cat, Auth: id.auth, Version: version,
		Realtime: rt, Goals: pg, Segments: pg, Dimensions: pg,
		CalcMetrics: pg, PropKeys: lim.PropKeys(eng.PropKeys),

		Transitions: lim.Transitions(eng.Transitions),
		Exception:   lim.Exception(eng.Exception),
		ErrorGroups: lim.ErrorGroups(eng.ErrorGroups), ErrorStates: pg,
		Funnels: pg, RunFunnel: lim.Funnel(eng.Funnel),
		Explore: pg, Audit: id.audit,
		CrossSite: pg, Journeys: lim.Journeys(eng.Journeys),
		Retention:   lim.Retention(eng.Retention),
		Heatmap:     lim.Heatmap(eng.Heatmap),
		Attribution: lim.Attribution(eng.Attribution), ChannelRules: pg,
		Paths: lim.Paths(eng.Paths), Experiments: lim.Experiments(eng.Experiments),
		Bots: lim.Bots(eng.Bots), AITraffic: lim.AITraffic(eng.AITraffic),
		Forms: lim.Forms(eng.Forms), Media: lim.Media(eng.Media),
		Dashboards: pg, Notify: pg,
		Orders: lim.Orders(eng.Orders), Subscriptions: lim.Subscriptions(eng.Subscriptions),
		State: pg, Drops: dropCounts(cfg), BaseURL: cfg.BaseURL, // state and tracking tools
		Agents:       pg,                         // agent id and group in mcp.tool_called
		SiteParallel: cfg.QueryConcurrencyPerOrg, // get_org_state, get_digest: no more sites at once than the org's query slots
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
	lim := querylimit.New(cfg.QueryConcurrencyPerOrg, 2*time.Second).Within(querylimit.New(cfg.QueryConcurrencyTotal, 2*time.Second))
	id, err := newIdentity(cfg, pg, log)
	if err != nil {
		return err
	}
	o, err := mcpOptions(cfg, pg, ch, eng, cat, lim, id, semantic.NewRealtimeCache(lim.Realtime(eng.Realtime), 4*time.Second), version)
	if err != nil {
		return err
	}
	if cfg.ValkeyURL == "" { // this process runs no collector: its own drop counts would read as none
		o.Drops = nil
	}
	return mcpserver.ServeStdio(ctx, o, token, &mcp.StdioTransport{})
}
