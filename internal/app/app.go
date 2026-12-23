// Package app wires adnek's packages into one running process. It is the only
// package that knows the concrete implementations (Postgres, ClickHouse, NATS, Valkey);
// domain packages only see the small interfaces they declare.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/nats-io/nats.go"
	"golang.org/x/sync/errgroup"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/collector"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/enrich"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/fx"
	"github.com/adnek-com/adnek/internal/httpserver"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/ingest"
	"github.com/adnek-com/adnek/internal/mcpserver"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/oauth"
	"github.com/adnek-com/adnek/internal/observability"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/queue"
	"github.com/adnek-com/adnek/internal/recordings"
	"github.com/adnek-com/adnek/internal/retention"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
	"github.com/adnek-com/adnek/internal/storenotify"
	"github.com/adnek-com/adnek/tracker"
	"github.com/adnek-com/adnek/web"
)

const (
	// ponytail: fixed max age of an unconsumed backlog (acked messages are deleted at once); make it
	// configurable if a deployment must buffer longer outages.
	streamMaxAge = 72 * time.Hour
	consumerName = "adnek-ingest"
)

// Migrate applies all Postgres and ClickHouse migrations, including the legacy token data step (M2).
func Migrate(ctx context.Context, cfg config.Config) error {
	if err := migratePostgres(ctx, cfg.PostgresURL, slog.Default()); err != nil {
		return err
	}
	return migrateClickHouse(ctx, cfg)
}

// chMigrateLockKey is the Postgres advisory lock key of the ClickHouse migrations ("adnekchm").
const chMigrateLockKey int64 = 0x61646e656b63686d

// migrateClickHouse runs the ClickHouse migrations under a Postgres advisory lock (Postgres is always configured
// where ClickHouse is), so two processes migrating at once (migrate on start with several replicas, a migrate Job
// next to a starting pod) never run the INSERT ... SELECT backfills twice.
func migrateClickHouse(ctx context.Context, cfg config.Config) error {
	return postgres.WithAdvisoryLock(ctx, cfg.PostgresURL, chMigrateLockKey, func(ctx context.Context) error {
		return clickhouse.Migrate(ctx, cfg.ClickHouseURL)
	})
}

// needs lists the backing services the enabled roles use. query (api/mcp) needs Postgres on every
// request; the collector only at startup and once per day (sites and salt are cached).
type needs struct{ postgres, clickhouse, queue, query bool }

func needsFor(cfg config.Config) needs {
	query := cfg.HasRole(config.RoleAPI) || cfg.HasRole(config.RoleMCP)
	return needs{
		postgres:   query || cfg.HasRole(config.RoleCollector) || cfg.HasRole(config.RoleWorker), // tokens, sites, salts, retention
		clickhouse: query || cfg.HasRole(config.RoleWorker),
		queue:      cfg.HasRole(config.RoleCollector) || cfg.HasRole(config.RoleWorker),
		query:      query,
	}
}

// Run starts the enabled roles and blocks until ctx is done (returns nil) or a component fails.
// Shutdown order: HTTP server first, then the queue consumer, then (deferred) stores and NATS.
func Run(ctx context.Context, cfg config.Config, version string) error {
	log, err := observability.NewLogger(cfg.LogLevel, cfg.LogFormat, os.Stderr)
	if err != nil {
		return err
	}
	slog.SetDefault(log)               // api, auth and mcpserver log through slog.Default
	tuneMemory(&cfg, log, os.ReadFile) // GOMEMLIMIT and the session store budget from the container limit
	warnWithoutSecretKey(cfg, log)

	n := needsFor(cfg)
	srv := httpserver.New(cfg.HTTPAddr, cfg.MetricsAddr, log)
	srv.SetReadTimeout(cfg.HTTPReadTimeout) // headers and body of every request (slow clients)
	mux := srv.Mux()
	srv.Use(web.SecurityHeaders(cfg.BaseURL)) // CSP, nosniff, Referrer-/Permissions-Policy, HSTS on https

	// Brute-force and abuse limits (§5.6) and the collector rate count across replicas in Valkey; without it, per
	// process. A Valkey outage at runtime falls back to per-process counts (iam.ShareLimits), no readiness check.
	if cfg.ValkeyURL != "" && (n.query || cfg.HasRole(config.RoleCollector)) {
		limitKey, _ := cfg.PseudonymKeyBytes() // keys the hashed counter names; nil without ADNEK_SECRET_KEY
		stop, err := iam.ShareLimits(cfg.ValkeyURL, limitKey)
		if err != nil {
			return err
		}
		defer stop()
	}

	if cfg.MigrateOnStart {
		if n.postgres {
			if err := retryConn(ctx, log, "postgres", retryFirstDelay, retryBudget, func(ctx context.Context) error {
				return migratePostgres(ctx, cfg.PostgresURL, log)
			}); err != nil {
				return err
			}
		}
		if n.clickhouse {
			if err := retryConn(ctx, log, "clickhouse", retryFirstDelay, retryBudget, func(ctx context.Context) error {
				return migrateClickHouse(ctx, cfg)
			}); err != nil {
				return err
			}
		}
	}

	var pg *postgres.DB
	if n.postgres {
		if pg, err = postgres.Open(ctx, cfg.PostgresURL); err != nil {
			return err
		}
		defer pg.Close()
		if warn, err := pg.RowSecurityWarning(ctx); err != nil || warn != "" {
			log.Warn("postgres: "+warn, "err", err) // docs/operations.md, security checklist
		}
		// Not for collector-only pods: a Postgres blip must not pull them out of the Service and lose beacons.
		if n.query {
			srv.AddReadinessCheck("postgres", pg.Ping)
		}
	}
	// Every process with Postgres keeps the site registry: the collector checks events against it, the worker
	// orgs, and the HTTP layer tells tracking hosts apart from the admin host (docs/tracking/multi-domain.md).
	var reg *sites.Registry
	if n.postgres {
		reg = sites.NewRegistry(func(ctx context.Context) ([]sites.Site, error) {
			// Every site of every org by design: system scope, like a background job (row-level security).
			return pg.ListRegistrySites(authz.System(ctx))
		}, cfg.SiteRefreshInterval, log) // without groups (kind group), with cross-site identities
		if cfg.HasRole(config.RoleCollector) { // publishable keys and ingest tokens (collector/ingest.go)
			idSvc, err := iam.New(pg, iam.Config{})
			if err != nil {
				return err
			}
			reg.UseCredentials(ingestCredentials(pg, idSvc, log))
		}
		if err := reg.Refresh(ctx); err != nil {
			return fmt.Errorf("load sites: %w", err)
		}
	}
	srv.SetInstanceID(cfg.InstanceID(), instanceProbeKey(cfg))
	hosts := httpserver.HostPolicy{Admin: cfg.AdminHostnames(), Strict: cfg.StrictHosts, Trusted: cfg.TrustedProxies,
		Collector: cfg.HasRole(config.RoleCollector)}
	var knownHost func(context.Context, string) bool
	if reg != nil {
		hosts.Tracking, knownHost = reg.IsTrackingHost, reg.LookupTrackingHost
	}
	srv.SetHostPolicy(hosts)
	// Caddy's on-demand TLS asks here before it requests a certificate (deploy/compose/Caddyfile).
	srv.HandleInternal("GET /internal/tls-allowed", httpserver.TLSAllowed(hosts.Admin, knownHost))
	var chdb *clickhouse.DB
	if n.clickhouse {
		if chdb, err = clickhouse.Open(ctx, cfg.ClickHouseURL); err != nil {
			return err
		}
		defer func() { _ = chdb.Close() }()
		srv.AddReadinessCheck("clickhouse", chdb.Ping)
	}
	// Session recordings: chunk rows in ClickHouse, data there or in the configured bucket (recordings.go). The eraser
	// deletes their objects before ClickHouse deletes the rows of erased visits and deleted sites.
	var rec *recordings.Service
	if chdb != nil {
		rec = newRecordings(cfg, chdb, log)
	}
	eraser := recordingEraser{chdb, rec}
	// Analytics reads (REST, MCP, reports) go through a read-only ClickHouse user when one is configured; inserts,
	// rollups, migrations and deletions keep the main user.
	chread := chdb
	if n.query && cfg.ClickHouseReadURL != "" {
		if chread, err = clickhouse.Open(ctx, cfg.ClickHouseReadURL); err != nil {
			return fmt.Errorf("ADNEK_CLICKHOUSE_READ_URL: %w", err)
		}
		defer func() { _ = chread.Close() }()
		srv.AddReadinessCheck("clickhouse-read", chread.Ping)
	}

	// Background components start only once everything is wired, so an early return leaks nothing.
	var (
		worker       func(context.Context) error
		backlog      func(context.Context) error // queue backlog gauges (worker role)
		geoip        func(context.Context)       // keeps the GeoIP database current (worker role with ADNEK_GEOIP_URL)
		retentionJob *retention.Job
		auditJob     *audit.Job // audit_events partitions, IP truncation and retention (api/mcp roles write audit events)
		oauthSrv     *oauth.Server
		notifyJob    *notify.Job         // alerts, scheduled reports, delivery outbox (one pod via advisory lock)
		rollupJob    *semantic.RollupJob // daily rollups of closed days (one pod via advisory lock, semantic/rollup.go)
		exportJob    *export.Job         // daily raw data export to each org's bucket (worker role, one pod via advisory lock)
		fxJob        *fx.Job             // exchange rates of the ingest worker (worker role, downloaded on one pod via advisory lock)
		hostProofJob *sites.HostProofJob // background DNS TXT checks of pending tracking hosts (worker role)
	)
	var stateNATS *nats.Conn // the queue's connection, also for MCP resource subscriptions (state changes)
	if n.queue {
		url, storeDir := cfg.NATSURL, ""
		if url == "" {
			storeDir = cfg.NATSDataDir
		}
		maxBytes, err := queue.MaxBytes(cfg.QueueMaxBytes, storeDir, log)
		if err != nil {
			return err
		}
		var inproc []nats.Option
		if url == "" {
			embedded, shutdown, err := queue.StartEmbedded(cfg.NATSDataDir, log)
			if err != nil {
				return err
			}
			defer shutdown()
			inproc = append(inproc, embedded)
		}
		nc, js, err := queue.Connect(url, log, inproc...)
		if err != nil {
			return err
		}
		defer nc.Close() // deferred after shutdown, so it runs before the embedded server stops
		stateNATS = nc
		srv.AddReadinessCheck("nats", func(context.Context) error {
			if !nc.IsConnected() {
				return fmt.Errorf("nats %s", nc.Status())
			}
			return nil
		})
		if err := queue.EnsureStream(ctx, js, cfg.NATSReplicas, streamMaxAge, maxBytes, log); err != nil {
			return err
		}

		if cfg.HasRole(config.RoleCollector) {
			userIDKey, _ := cfg.PseudonymKeyBytes() // nil (no ADNEK_SECRET_KEY): user ids are dropped; an invalid key fails config
			col := collector.New(collector.Options{
				Sites: reg, Salts: pg, Publisher: queue.NewPublisher(js),
				TrustedProxies: cfg.TrustedProxies, Log: log,
				Rate: cfg.CollectorRate, Burst: cfg.CollectorBurst,
				UserIDKey: userIDKey, Credentials: reg,
				IngestRate: cfg.IngestRate, IngestBurst: cfg.IngestBurst,
				ExceptionRate: cfg.ExceptionRate, ExceptionBurst: cfg.ExceptionBurst,
			})
			col.Routes(mux)
			// Server logs and Cloudflare logs (POST /api/v1/ingest/logs, /cloudflare): bearer tokens with ingest:write.
			tokens, err := iam.New(pg, iam.Config{})
			if err != nil {
				return err
			}
			collector.ServerIngest{C: col, Auth: auth.New(tokens, cfg.TrustedProxies), Sites: reg}.Routes(mux)
			// App store server notifications (POST /api/v1/store/{store}/{token}): verified, mapped to subscription events.
			(&storenotify.Handler{Store: pg, Sink: col, Sites: reg, BaseURL: cfg.BaseURL, Log: log}).Routes(mux)
			mux.Handle("GET /adnek.js", trackerHandler(tracker.Script()))
			mux.Handle("GET /adnek-ext.js", trackerHandler(tracker.Extension())) // vitals + content
			mux.Handle("GET /adnek-hm.js", trackerHandler(tracker.Heatmaps()))   // heatmap capture + overlay
			mux.Handle("GET /adnek-rec.js", trackerHandler(tracker.Recorder()))  // session recordings
			mux.Handle("GET /adnek-errors.js", trackerHandler(tracker.Errors())) // error capture (data-errors)
		}

		if cfg.HasRole(config.RoleWorker) {
			// With ADNEK_GEOIP_URL the file is loaded (or first downloaded) in the background, so a slow or failing
			// download never holds up the start; without it a missing file fails the start.
			geoPath := cfg.GeoIPPath
			if cfg.GeoIPURL != "" {
				geoPath = ""
			}
			enr, err := enrich.New(geoPath)
			if err != nil {
				return err
			}
			defer func() { _ = enr.Close() }()
			enr.UseInternalHosts(reg) // referrers on the site's own domains count as direct (sites.InternalReferrer)
			if cfg.GeoIPURL != "" {
				geoip = func(ctx context.Context) { enr.KeepGeoIP(ctx, cfg.GeoIPURL, cfg.GeoIPPath, log) }
			}
			var store session.Store = session.NewMemory(cfg.SessionTimeout, cfg.SessionMaxBytes)
			if cfg.ValkeyURL != "" {
				v, err := session.NewValkey(cfg.ValkeyURL, cfg.SessionTimeout)
				if err != nil {
					return err
				}
				defer v.Close()
				srv.AddReadinessCheck("valkey", v.Ping)
				store = v
			}
			fxJob = newFXJob(cfg, pg, log) // fx.go
			w := ingest.NewWorker(withEventHook(chdb, pg, reg, cfg, log), store, enr, log).VerifyOrgs(reg).DedupOrders(chdb).DedupRedeliveries(chdb).
				ConvertCurrencies(fxJob.Rates).BookRefunds(chdb).StoreHeatmaps(chdb).StoreBots(chdb).StoreRecordings(rec)
			worker = func(ctx context.Context) error {
				if n, err := queue.ReplayDeadLetters(ctx, js); err != nil || n > 0 { // once per start (queue.go)
					log.Warn("dead letters replayed into the event stream", "messages", n, "err", err)
				}
				return queue.Consume(ctx, js, consumerName, cfg.IngestBatchSize, cfg.IngestFlushInterval, w.Handle, log)
			}
			retentionJob = &retention.Job{Store: pg, Events: chdb, Log: log, Deletions: pg, Purger: eraser, Recordings: rec,
				Audit: &audit.Writer{Store: pg, Log: log}}
			hostProofJob = &sites.HostProofJob{Store: pg, Log: log}
			if exportJob, err = newExportJob(cfg, pg, chdb, reg, log); err != nil {
				return err
			}
			backlog = func(ctx context.Context) error { return queue.WatchBacklog(ctx, js, consumerName, 15*time.Second, log) }
			srv.HandleInternal("/internal/dead-letters", deadLetterHandler(js)) // `adnek dead-letters` with embedded NATS
		}
	}

	if n.query {
		eng, cat := newEngine(cfg, pg, reg, chread) // mcp.go
		rollupEng := eng                            // rollups write: the main user, also when reads use the read-only one
		if chread != chdb {
			rollupEng = semantic.NewEngine(chdb.Conn, cat, cfg.QueryTimeout)
			rollupEng.UseSiteZones(reg)
		}
		rollupJob = &semantic.RollupJob{Engine: rollupEng, Lock: pg, Log: log}
		if err := rowPolicies(ctx, cfg, chread, eng, log); err != nil { // mcp.go
			return err
		}
		// Per-org cap of concurrent analytics queries (REST, MCP, realtime snapshots); excess waits 2 s, then 429.
		// Every query also needs a slot of the process-wide cap.
		total := querylimit.New(cfg.QueryConcurrencyTotal, 2*time.Second)
		lim := querylimit.New(cfg.QueryConcurrencyPerOrg, 2*time.Second).Within(total)
		runner := lim.Runner(eng)
		id, err := newIdentity(cfg, pg, log)
		if err != nil {
			return err
		}
		// Audited state changes reach the MCP resource subscriptions of every replica (mcpserver subscriptions.go).
		if stateNATS == nil && cfg.NATSURL != "" { // api or mcp pods without the queue roles
			nc, _, err := queue.Connect(cfg.NATSURL, log)
			if err != nil {
				return err
			}
			defer nc.Close()
			stateNATS = nc
		}
		changes := queue.NewStateChanges(stateNATS, log)
		id.audit.Changed = func(e audit.Event) {
			if mcpserver.ChangesState(e.Action) {
				changes.Publish(e.OrgID, e.SiteID, e.Action)
			}
		}
		auditJob = id.job
		// One realtime snapshot per site per 4 s, shared by REST, /live streams (5 s ticks) and MCP.
		rt := semantic.NewRealtimeCache(querylimit.Org(lim, eng.Realtime), 4*time.Second)
		notifier, wapi, err := newWrites(cfg, pg, chread, eng, cat, lim, id, reg, log, version) // mcp.go
		if err != nil {
			return err
		}
		if cfg.HasRole(config.RoleAPI) {
			visits, auditIDs, err := newVisitLog(cfg, eng, lim)
			if err != nil {
				return err
			}
			gdpr, err := newGDPR(cfg, eng, pg.MaxSiteGroupID)
			if err != nil {
				return err
			}
			notifyJob = &notify.Job{Svc: notifier}
			exportSvc, err := newExportService(cfg, pg) // data export settings (export.go)
			if err != nil {
				return err
			}
			// Share links get their own small budget per org, so anonymous traffic never takes members' slots.
			public := querylimit.New(api.PublicQueriesPerOrg, 2*time.Second).Within(total).Runner(eng)
			api.Register(mux, api.Options{
				Visits: visits, AuditIDs: auditIDs, Notify: notifier, Recordings: visits, RecordingPlayer: rec,
				Sites: pg, Activity: chread, Names: pg, Engine: runner, PublicEngine: public, Catalog: cat, Version: version,
				Auth: id.auth, IAM: id.svc, Audit: id.audit, Mail: id.mail, BaseURL: cfg.BaseURL,
				Realtime: rt, Shutdown: ctx.Done(), Goals: pg, GoalsChanged: eng.ForgetGoals,
				CalcMetrics: pg, CalcChanged: eng.ForgetCalculatedMetrics, PropKeys: querylimit.ScopeWith(lim, eng.PropKeys),

				Privacy: pg, SiteKeys: pg, StoreEndpoints: pg, Tracking: pg, Drops: dropCounts(cfg), UserIDKey: hasUserIDKey(cfg),
				SiteWriter: pg, SiteEvents: eraser, SitesChanged: refreshSites(reg, log),
				OAuthGrants: pg, AuditLog: pg, Segments: pg,
				Transitions: querylimit.Scope(lim, eng.Transitions),
				Funnels:     pg, RunFunnel: querylimit.ScopeWith(lim, eng.Funnel), RunFunnels: querylimit.ScopeWith(lim, eng.FunnelBatch),
				Orders: querylimit.Org(lim, eng.Orders), Subscriptions: querylimit.Org(lim, eng.Subscriptions), Exception: querylimit.Org(lim, eng.Exception),
				ErrorGroups: querylimit.Org(lim, eng.ErrorGroups), ErrorStates: pg,
				Forms: querylimit.Org(lim, eng.Forms), Media: querylimit.Org(lim, eng.Media),
				Orgs: pg, AllowOrgCreate: cfg.AllowOrgCreate, ResourceOrgs: pg,
				AdminHosts: hosts.Admin, InstanceID: cfg.InstanceID(), InstanceProbeKey: instanceProbeKey(cfg), PublicIPs: cfg.PublicIPs, HostProofs: pg,
				Dashboards: pg,
				GDPR:       gdpr, VisitDeleter: eraser,
				CustomReports: pg,
				Preferences:   pg,
				SSO:           id.sso,
				CrossSite:     pg, Journeys: querylimit.Org(lim, eng.Journeys),
				RawEvents: querylimit.Org(lim, eng.RawEvents), Export: exportSvc,
				Retention:   querylimit.Scope(lim, eng.Retention),
				Heatmap:     querylimit.Org(lim, eng.Heatmap),
				Experiments: querylimit.Scope(lim, eng.Experiments), Paths: querylimit.Scope(lim, eng.Paths),
				Attribution: querylimit.Org(lim, eng.Attribution), ChannelRules: pg, ChannelRulesChanged: eng.ForgetChannelRules,
				Bots: querylimit.Org(lim, eng.Bots), AITraffic: querylimit.Org(lim, eng.AITraffic),
				Approvals: pg, Requesters: requesters{iam: id.svc, oauth: id.oauth}, // approvals.go
				EmbedProfiles: pg, EmbedKey: embedKey(cfg), // embed profiles and tokens (mcp.go)
				Replan:            replanner(cfg, pg, eng, cat, lim, wapi),
				LegacyServerProps: legacyServerProps(pg, chread),
			})
			if err := id.bootstrap(authz.System(ctx), cfg, log); err != nil {
				return err
			}
			created, err := bootstrapSite(authz.System(ctx), cfg, pg, id.audit, hosts.Admin, log)
			if err != nil {
				return err
			}
			if refresh := refreshSites(reg, log); created && refresh != nil {
				refresh() // the collector accepts the new site's events right away
			}
			if id.sso != nil {
				id.sso.Mount(mux) // GET /api/v1/auth/sso/start and /callback (browser redirects)
			}
		}
		var challenger mcpserver.Challenger // stays a nil interface when OAuth is off
		if id.oauth != nil {
			challenger = id.oauth
			id.oauth.Mount(mux) // metadata + /oauth/* as exact paths: /oauth/consent stays with the SPA
			oauthSrv = id.oauth
		}
		if cfg.HasRole(config.RoleMCP) {
			o, err := mcpOptions(cfg, pg, chread, eng, cat, lim, id, rt, version, log, notifier, wapi) // mcp.go
			if err != nil {
				return err
			}
			o.OAuth = challenger
			o.Changes = changes
			mux.Handle("/mcp", mcpserver.Handler(o))
			mux.Handle("/mcp/readonly", mcpserver.ReadOnlyHandler(o)) // read tools only, same tokens
			mux.Handle("/mcp/embed", mcpserver.EmbedHandler(o))       // embed tokens (adke_) only
		}
	}
	if cfg.HasRole(config.RoleWeb) {
		mux.Handle("/", web.Handler())
		// AGPL-3.0 §13: every user of the UI is offered the source (About › Source code links here).
		mux.Handle("GET /source", http.RedirectHandler(cfg.SourceURL, http.StatusFound))
		if pg != nil { // public dashboard pages are framable only by their link's embed origins (else 'none')
			mux.Handle("GET /share/d/{token}", api.ShareFrame(pg, web.Handler()))
		}
	}

	g, gctx := errgroup.WithContext(ctx)
	// Background jobs see every org (system scope, row-level security): each job works across orgs by design (retention,
	// salts, audit partitions, rollups, alerts and reports, site deletions, the ingest worker's webhooks), and the
	// audit job drops partitions, which needs the owner's rights. Requests never get this scope.
	sys := authz.System(gctx)
	if reg != nil {
		g.Go(func() error { return reg.Run(gctx) })
	}
	if exportJob != nil {
		g.Go(func() error { return exportJob.Run(sys) })
	}
	if fxJob != nil {
		g.Go(func() error { return fxJob.Run(sys) })
	}
	if retentionJob != nil {
		g.Go(func() error { return retentionJob.Run(sys) })
	}
	if hostProofJob != nil {
		g.Go(func() error { return hostProofJob.Run(sys) })
	}
	if auditJob != nil {
		g.Go(func() error { return auditJob.Run(sys) })
	}
	if notifyJob != nil {
		g.Go(func() error { return notifyJob.Run(sys) })
	}
	if rollupJob != nil {
		g.Go(func() error { return rollupJob.Run(sys) })
	}
	if oauthSrv != nil {
		g.Go(func() error { oauthSrv.RunCleanup(sys); return nil })
	}
	// The consumer stops together with the HTTP drain: events published meanwhile stay in the queue for the next
	// start, and its in-flight batch gets at most finalSettle (queue.Consume), well inside the drain.
	if worker != nil {
		g.Go(func() error { return worker(sys) })
		g.Go(func() error { return backlog(gctx) })
	}
	if geoip != nil {
		g.Go(func() error { geoip(gctx); return nil })
	}
	g.Go(func() error { return srv.Run(gctx, cfg.ShutdownTimeout) })
	log.Info("adnek started", "version", version, "roles", cfg.Roles)
	return g.Wait()
}

// trackerHandler serves the embedded tracker script to any site (CORS *).
func trackerHandler(script []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if script == nil {
			http.Error(w, "tracker not built: run `pnpm --filter @adnek/tracker build`", http.StatusNotFound)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "application/javascript; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=3600")
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(script)
	}
}
