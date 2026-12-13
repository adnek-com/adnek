# Changelog

All notable changes to adnek are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org)
as described in [deploy/README.md › Versioning](deploy/README.md#versioning). Before 1.0, any release may contain
breaking changes; they are listed under **Changed** or **Removed** with what to do.

## [Unreleased]

### Added

- Rolling builds: every push to `main` publishes `ghcr.io/adnek-com/adnek:latest` and the chart version
  `0.0.0-latest`, every push to `develop` publishes `:develop` and `0.0.0-develop`
  ([deploy/README.md](deploy/README.md#rolling-builds-latest-and-develop)).

### Changed

- The image tag `latest` follows the `main` branch; releases no longer move it (before 1.0 they never did). Pin a
  version for production.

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
