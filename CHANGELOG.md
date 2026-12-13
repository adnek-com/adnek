# Changelog

All notable changes to adnek are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org)
as described in [deploy/README.md › Versioning](deploy/README.md#versioning). Before 1.0, any release may contain
breaking changes; they are listed under **Changed** or **Removed** with what to do.

## [Unreleased]

### Added

- Mobile and desktop app analytics ([docs/tracking/mobile-apps.md](docs/tracking/mobile-apps.md)): the site kind
  **App** (app ids as domain) with the App module; the collector accepts `app://` screen URLs, client timestamps up to
  24 hours old (`ts`, corrected for device clock skew with `sent`), the app context (`app`), per-launch visitor ids
  and the event types `app_install`, `app_update` and `exception` (stack traces scrubbed of e-mail and IP addresses and long numbers). New dimensions `app_version`,
  `app_build`, `platform`, `exception_type`, `exception_fingerprint`; metrics `installs`, `updates`, `exceptions`,
  `crashes`, `crash_free_visits`, `crash_free_visitors`; `GET /api/v1/sites/{id}/exceptions/{fingerprint}` and the
  MCP tool `get_exception`; for app sites `createSite` and the tracking setup return the Flutter setup (`snippet_kind`).
  The Flutter SDK is `adnek_flutter` (a git dependency until it is published on pub.dev). Migrations (additive, run
  on start or by the Helm migration job): Postgres `00050_app_profile` (profile `app`, module `app`), ClickHouse
  `00011_apps` (app columns on events and sessions, table `app_exception_stacks`).
- Tracking: an optional client event id `eid` per event makes retries idempotent; a `400` for a batch lists every
  invalid event (`invalid: [{index, detail}]`); app installs get their own rate bucket behind shared addresses; the
  compatible endpoint honours `cdt` within the last 24 hours.
- Rolling builds: every push to `main` publishes `ghcr.io/adnek-com/adnek:latest` and the chart version
  `0.0.0-latest`, every push to `develop` publishes `:develop` and `0.0.0-develop`
  ([deploy/README.md](deploy/README.md#rolling-builds-latest-and-develop)).
- Saved cross-site funnels for site groups: steps on different member sites (any page, a path prefix or a goal of
  that site), counting people within 1 to 30 days, with a list, a builder with live preview and a result page with
  comparison, opened from the group's section in All sites. REST `…/site-groups/{groupId}/funnels` (CRUD, `…/run`
  with an optional comparison, `…/funnels/run` for list headlines) and the MCP tools `list_group_funnels` and
  `run_group_funnel`. Viewing needs `stats:read`, editing `funnels:write` on every member site; deleting a group
  deletes its funnels ([Privacy and compliance › Site groups](docs/privacy-and-compliance.md#5-site-groups-shared-visitor-identity-across-sites)).

### Changed

- The image tag `latest` follows the `main` branch; releases no longer move it (before 1.0 they never did). Pin a
  version for production.
- **Breaking:** `ADNEK_POSTGRES_URL` and `ADNEK_CLICKHOUSE_URL` have no built-in default any more
  (`adnek:adnek@localhost`); adnek refuses to start when a role that needs them runs without them. The compose files
  and the Helm chart already set both; set them wherever you run the bare binary. `make dev-api`, `make migrate` and
  `make bootstrap` fall back to the `make deps-up` databases.
- **Breaking:** `ADNEK_METRICS_ADDR` defaults to `127.0.0.1:9090` instead of `:9090`. The compose files (Caddy's
  on-demand TLS check) and the Helm chart set `:9090`; set it yourself where Prometheus or another container reads
  `/metrics` or `/internal/tls-allowed` from outside the process.
- **Helm:** the NetworkPolicy is on by default, and an empty `networkPolicy.metricsFrom` now admits nobody to the
  metrics port (it admitted everybody). With `serviceMonitor.enabled`, set `metricsFrom` to Prometheus' namespace (the
  chart refuses to render otherwise), or set `networkPolicy.enabled=false`.
- `ADNEK_QUERY_CONCURRENCY_TOTAL` (default `32`) caps the analytics queries of one process across all organizations,
  on top of `ADNEK_QUERY_CONCURRENCY_PER_ORG`. Realtime snapshots now run under the same memory caps as every other
  report query.

### Security

- PostgreSQL row-level security now fails closed: every request runs scoped to the one organization it is
  authorized on, and a query without that scope sees no tenant rows (it saw every row before). Lookups that run before
  the organization is known (credentials, invitation and share links, a site's organization, SSO sign-in) go
  through narrow database functions; background jobs and admin commands work across organizations. It also covers
  connected OAuth apps and their authorization codes, the queue of deleted sites and per-organization session
  activity. This closes the 0.0.1
  limitation for browser sessions on site routes. adnek logs a warning at startup when row-level security is
  not fully enforced, e.g. a superuser without the `adnek_app` role
  ([Operations › Security checklist](docs/operations.md#security-checklist)).
- Sign-in and abuse limits (failed passwords, second factor, reset and verification mails, invalid bearer tokens,
  invitations, OAuth client registration, client metadata fetches, public dashboards, organization creation) and the
  collector rate limit are shared across replicas in Valkey when `ADNEK_VALKEY_URL` is set, so N api pods no longer
  allow N times the attempts. If Valkey is unreachable they fall back to per-process counts and log a warning
  ([Configuration › Abuse limits](docs/configuration.md#abuse-limits)).
- Failed passwords lock an account only for the client address they came from (5 per account and address in
  15 minutes; 30 per address still apply), so nobody can keep an owner out of their account, or out of step-up, by
  sending wrong passwords from elsewhere.
- The account owner is emailed after 10 failed passwords in an hour, and when the second factor locks a sign-in out
  after a correct password.
- A GDPR search by user id also finds data hashed under a site group that has since been emptied or deleted.
- Inviting someone as owner, or resending an owner invitation, now needs a browser session with a fresh
  confirmation, like promoting a member to owner. API tokens with `members:manage` get `403 session_required`, so a
  leaked token can no longer plant an owner that outlives its revocation.
- The MCP tools `query` and `run_funnel` now write a `visits.read` audit entry when they group or filter by a
  visitor-level dimension, as the REST API already did.
- Creating a personal or service token with `"site_ids": []` is now `422`; before, the empty list was stored as
  "all sites".
- An IdP account already linked to an adnek user signs in only while that user's email domain is still verified by
  the organization; links no longer outlive a removed domain or a switch to another IdP.
- Public dashboards (share links) can no longer starve an organization's query limit: all links of an organization
  share one query slot of their own, concurrent requests for one link build it once, and an answer with busy widgets
  is reused for 10 seconds instead of being rebuilt by every request.
- Analytics queries can run as a read-only ClickHouse user (`ADNEK_CLICKHOUSE_READ_URL`) whose settings profile caps
  execution time, memory, result rows and concurrent queries. Docker Compose creates and uses it by default
  (`deploy/compose/clickhouse-reader.xml`, optional `ADNEK_DB_READER_PASSWORD`; run `docker compose up -d` to pick it
  up); for Helm set `secrets.clickhouseReadURL` after creating the user
  ([Configuration › Read-only ClickHouse user](docs/configuration.md#read-only-clickhouse-user)).
- `/metrics` and `/internal/tls-allowed` listen on loopback unless configured otherwise (see Changed).
- Orders are deduplicated per site, order id **and visitor**: anybody could send upcoming order ids first and so
  suppress the real orders (and their `order.created` webhooks). A reloaded thank-you page still counts once; the
  same id from another visitor is kept as another order (its items share the item rows of that order id).
- Event webhooks: one webhook gets at most `ADNEK_WEBHOOK_MAX_PER_HOUR` deliveries (default 500) in any hour; further
  events are dropped, counted (`adnek_notify_event_deliveries_dropped_total`) and shown as one failed row per hour in
  the delivery log. The notifications job reads the outbox round robin across organizations and sends up to 2 posts
  per organization at once, so one flooded or slow endpoint no longer stalls everyone else. Teams cards escape
  Markdown in visitor-supplied values. The docs now say that goal and order payloads come from browsers and must
  not be used to fulfil orders ([Event webhooks](docs/api-and-mcp.md#event-webhooks-goal-reached-and-orders)).
- Redirects after sign-in (`/login?redirect=`, SSO `return_to`) refuse control characters, backslashes and encoded
  slashes, so `/%09/evil.example` can no longer send users to another site.
- Outbound requests through the SSRF guard (webhooks, client metadata, SSO discovery, JWKS and SAML metadata) read at
  most 1 MiB of a response; SSO error messages no longer repeat what the identity provider answered.
  `ADNEK_SSO_PRIVATE_ISSUERS=true` opens private networks only: loopback, link-local and cloud metadata addresses
  stay blocked (an IdP on `localhost` needs a non-loopback address now).
- URL parameters whose name looks like a credential (containing `token`, `secret`, `password`, `passwd`, `jwt`,
  `signature`, `auth`, `session`, `sessid` or ending in `_key`) are stripped as well, and content tracking targets
  and pieces are stripped like page URLs.
- The tracker sends the user id (`setUserId`) only with consent; with `data-cookieless` or before consent it stays in
  the browser.

## [0.0.1] - 2026-12-12

The first public release of adnek: open-source, privacy-first web analytics you run yourself, licensed under the GNU Affero General Public License v3.0 (`AGPL-3.0-only`). It is an early release for testing and feedback;
expect rough edges, and read the known limitations below before you put production traffic on it.

### Added

**Tracking**

- `adnek.js`, a cookieless tracker under 3 KB gzip: page views including single-page apps, custom events with
  properties and a value, outlinks, downloads, 404 pages, opt-out, engaged time and a heartbeat, User-Agent Client
  Hints. An optional `adnek-ext.js` adds Web Vitals, content tracking and cross-domain linking.
- Collector endpoint `POST /api/event` for websites, apps and server-side tracking (batches of up to 50 events).
- A compatibility tracking endpoint, so many existing tracking snippets and SDKs can send data to adnek without code
  changes (page views, events, site search, goals, ecommerce, custom dimensions, content tracking, bulk requests).
- Ecommerce (product views, carts, orders with items), site search, custom dimensions, manual goals and user IDs.
- First-party tracking hosts per site (`analytics.example.org`), with a DNS/TLS check and automatic certificates in
  the Docker Compose setup.

**Reports**

- Overview, pages (entry, exit, titles, 404s), channels including an AI assistants channel, referrers, campaigns
  (UTM and other common campaign parameters), locations with maps, devices, events, engagement, Web Vitals, site search, content.
- Goals and funnels, both retroactive over all stored data; transitions; ecommerce sales, products and orders.
- Visits log and visitor profile (behind a separate visitor-data permission), realtime view.
- Segments, comparison with the previous period, the previous year or any custom range, an Explorer for ad-hoc
  breakdowns, insights (movers and shakers), annotations.
- Custom dashboards with public, embeddable share links; roll-ups over several sites; an "All sites" overview;
  site groups for visitor journeys across several sites of one controller (opt-in).
- Exports to CSV, TSV, Excel and PDF; scheduled email reports; threshold alerts.
- Daily rollups keep reports fast on large sites; results are identical to the live path.
- User interface, emails, PDFs and API error messages in English and German.

**Privacy**

- Cookieless by default: a daily-rotating salted hash instead of a stored visitor id; IP addresses anonymised or not
  stored; Do Not Track and Global Privacy Control honoured; sensitive URL parameters stripped; bot filter.
- Consent mode per site (optional, cookieless only, required) and compliance presets (Standard, CNIL exemption,
  Strict EU); configurable retention with a daily delete job.
- GDPR tools: find, export and delete a person's data, every step audited.

**Integrations, API and MCP**

- REST API `/api/v1` with an OpenAPI 3.1 description (`/api/docs`); one semantic layer serves the UI, the API and MCP,
  so every number is computed the same way everywhere.
- MCP server at `/mcp` (Streamable HTTP) with 17 tools for AI assistants such as Claude and ChatGPT; read-only unless
  an owner allows the one write tool. OAuth 2.1 sign-in for MCP clients, with consent screen and revocation.
- Webhooks for goal conversions and orders; Slack, Microsoft Teams and signed generic webhooks for alerts and reports.
- Command-line client in the `adnek` binary: `login`, `sites`, `query`, `export`, `goals`, `annotate`, `realtime`.

**Administration and single sign-on**

- Organizations, sites, members with roles and per-site grants, invitations, service accounts, API tokens with
  scopes, expiry and site restrictions.
- Sign-in with password, authenticator app or passkey; organization-wide two-step requirement; step-up confirmation
  for sensitive actions; session management.
- Single sign-on per organization with OpenID Connect or SAML 2.0: verified email domains, accounts created on first
  sign-in, group-to-role mapping, "require single sign-on" with owners as break-glass.
- Audit log with retention, CSV export and an instance-wide view for instance admins.
- Per-site feature modules and profiles (website, shop, SaaS, landing pages) keep the navigation to what a site uses.

**Operations**

- One binary with roles (collector, worker, api, mcp, web), configured only through `ADNEK_*` environment variables;
  PostgreSQL for metadata, ClickHouse for events, NATS JetStream as the queue (embedded for single-server installs).
- Container image `ghcr.io/adnek-com/adnek` for `linux/amd64` and `linux/arm64`, signed with cosign, with SBOM and
  provenance attestations; standalone binaries for Linux, macOS and Windows.
- Docker Compose setup for one server, with Caddy for automatic HTTPS, GeoIP download and ClickHouse backups.
- Helm chart `oci://ghcr.io/adnek-com/charts/adnek` for Kubernetes (including k3s): everything in one pod for small
  clusters, or the roles split with autoscaling, disruption budgets, topology spread and optional NetworkPolicies.
- Automatic forward-only database migrations; health and readiness endpoints; Prometheus metrics with example alerts.
- Security headers, rate and resource limits, an SSRF guard for outgoing requests, encrypted secrets with key
  rotation, PostgreSQL row-level security as a second line of tenant isolation.

### Known limitations

- **Pre-1.0.** Any 0.0.x release may change the API, configuration or Helm values in incompatible ways; read the
  changelog before every upgrade. Database migrations only go forward: to go back, restore the backup you took before
  upgrading.
- Performance was measured on a developer laptop (also with the CPU and memory limits of the documented server sizes),
  not yet on production-size hardware.
- The Helm chart was tested on kind clusters (roles split with CloudNativePG, NATS and Valkey, and everything in one
  pod). Not yet verified on a cluster: NetworkPolicy enforcement, replicated ClickHouse, TLS on the Ingress.
- PostgreSQL row-level security does not yet cover browser sessions on site routes, and sign-in rate limits are
  counted per process, not across pods.
- No importers yet: historical data from other analytics tools cannot be brought into adnek.
- Cross-site funnels for site groups are available through the API only.
- User interface languages: English and German.

[Unreleased]: https://github.com/adnek-com/adnek/compare/v0.0.1...HEAD
[0.0.1]: https://github.com/adnek-com/adnek/releases/tag/v0.0.1
