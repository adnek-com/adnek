# adnek documentation

Documentation for people who install, run, integrate and contribute to adnek.

## Start here

- [Getting started](getting-started.md): run adnek locally with Docker Compose, add a website, send a first pageview.
- [Architecture overview](development/architecture.md): the pieces and how data flows through them.

## Install and operate

| Page | Contents |
|---|---|
| [Installing adnek](install/README.md) | Choose a path; sizing and requirements |
| [Docker Compose on a VPS](install/docker-compose-vps.md) | One server with Caddy and automatic HTTPS |
| [Coolify](install/coolify.md) · [Dokploy](install/dokploy.md) | Deploy on a self-hosted PaaS |
| [k3s](install/k3s.md) | Single-node Kubernetes with Traefik and cert-manager |
| [Kubernetes (Helm)](install/kubernetes-helm.md) | Role split, high availability, datastores on operators, backups on Kubernetes |
| [Configuration](configuration.md) | Every `ADNEK_*` variable, abuse limits, secret-key rotation, GeoIP |
| [Upgrading and backup](upgrading-and-backup.md) | Backups and restores of PostgreSQL and ClickHouse, upgrades and migrations |
| [Operations](operations.md) | Health and metrics, queue alerts, alert delivery, command reference, security checklist and headers |
| [Performance](performance.md) | Measured ingest and query numbers, and what is not measured yet |

## Track and integrate

| Page | Contents |
|---|---|
| [Tracking](tracking/README.md) | The snippet, single-page apps, custom events, ecommerce, outlinks, consent, CSP, extensions, troubleshooting |
| [First-party serving](tracking/first-party.md) | Serve the tracker from your own domain (nginx, Caddy, Traefik, Cloudflare Worker) |
| [Multi-domain tracking](tracking/multi-domain.md) | One instance, many websites, each on a subdomain of its own domain |
| [Server-side tracking](tracking/server-side.md) | The versioned tracking API with ingest tokens and publishable keys, examples in curl, Node.js, Python and PHP |
| [Error tracking](tracking/errors.md) | Browser and backend errors grouped by cause, with releases, alerts, REST and MCP |
| [Heatmaps](tracking/heatmaps.md) | Click, move and scroll heatmaps on the live page: setup, framing, security and privacy |
| [Server log import](tracking/server-logs.md) | nginx, Apache and CloudFront access logs: bot hits and historical pageviews, `adnek import-logs` |
| [Cloudflare](tracking/cloudflare.md) | Logpush HTTP destination and a Worker that forward what Cloudflare sees |
| [Bots and AI traffic](tracking/bots-and-ai.md) | The Bots and AI traffic reports, their sources and what can be detected |
| [Form and media analytics](tracking/forms-and-media.md) | Form starts, submissions and drop-off fields; plays, completion and time watched of videos and audio |
| [Subscriptions](tracking/subscriptions.md) | Subscription and in-app purchase events, refunds and the Subscriptions report |
| [Session recordings](tracking/recordings.md) | Replays of consented visits: consent rule, masking, storage in S3 or ClickHouse, limits and retention |
| [Mobile and desktop apps](tracking/mobile-apps.md) | App SDKs (Flutter), apps in adnek, crash reports and the app wire protocol |
| [Compatibility with existing tracking code](tracking/compatibility.md) | Existing tracking code and SDKs send to adnek by changing the tracker URL |
| [API, MCP, CLI and webhooks](api-and-mcp.md) | REST API, MCP for Claude, ChatGPT and other AI clients, the `adnek` CLI, alerts, webhooks, embedded dashboards |
| [Raw data export](data-export.md) | Daily export of raw events and visits to an S3-compatible bucket, the raw events API, loading into warehouses |
| [BI tools](bi-tools.md) | Grafana, Metabase and Looker Studio recipes; direct read-only ClickHouse access |

## Privacy and access

| Page | Contents |
|---|---|
| [Privacy and compliance](privacy-and-compliance.md) | Privacy defaults, compliance presets (Standard, CNIL exemption, Strict EU), consent, GDPR tools, recognizing visitors across websites and apps |
| [Data inventory](privacy/data-inventory.md) | What the tracker reads and stores on the device per mode, every stored field, legal basis per mode |
| [Privacy templates](privacy/templates.md) | Needs legal review: privacy notice wording per mode, an Art. 30 record entry, a processor (DPA) checklist, data-subject requests across websites and apps |
| [Users, roles and SSO](sso-and-users.md) | First administrator, roles, two-step verification, API tokens, single sign-on (OIDC, SAML) |

## Contributing

[Developing adnek](development/README.md): architecture, project structure, conventions and UI guidelines for
contributors.

## Project

[Contributing](../CONTRIBUTING.md) · [Security policy](../SECURITY.md) · [Support](../SUPPORT.md) ·
[Changelog](../CHANGELOG.md) · [Code of conduct](../CODE_OF_CONDUCT.md)
