# adnek documentation

Documentation for people who install, run, track with, integrate and develop adnek.

## Start here

- [Getting started](getting-started.md): run adnek on your machine, add a website and send a first pageview.
- [Installing adnek](install/README.md): pick an install path for production, sizing and requirements.
- [Tracking](tracking/README.md): put the snippet on your website.

## Install

| Page | Contents |
|---|---|
| [Installing adnek](install/README.md) | Which path to take, sizing, requirements, versions |
| [Docker Compose on a VPS](install/docker-compose-vps.md) | One server with Caddy and automatic HTTPS |
| [Coolify](install/coolify.md) | Docker Compose resource on Coolify, with a headless first administrator |
| [Dokploy](install/dokploy.md) | Docker Compose service on Dokploy |
| [k3s](install/k3s.md) | Kubernetes on one server with Traefik and cert-manager |
| [Kubernetes (Helm)](install/kubernetes-helm.md) | Role split, high availability, datastores on operators, network policies, backups on Kubernetes |
| [GitOps (Argo CD, Flux)](install/gitops.md) | The Helm chart from Git: sync order, Secrets, first administrator and website without `kubectl exec` |

## Run and maintain

| Page | Contents |
|---|---|
| [Configuration](configuration.md) | Every `ADNEK_*` variable, abuse limits, memory, read-only ClickHouse user and row policies, secret key rotation, GeoIP |
| [Upgrading and backup](upgrading-and-backup.md) | Backups and restores of PostgreSQL and ClickHouse, upgrades and migrations, release channels |
| [Operations](operations.md) | Health checks, metrics and alerts, command reference, HTTP surface, security checklist and headers |
| [Performance](performance.md) | Measured ingest and query numbers, and what is not measured yet |

## Track websites and apps

| Page | Contents |
|---|---|
| [Tracking](tracking/README.md) | The snippet, single-page apps, custom events, ecommerce, outlinks, consent, CSP, extensions, troubleshooting |
| [Consent managers](tracking/consent-managers.md) | Callbacks for common consent tools and Google Consent Mode v2 |
| [First-party serving](tracking/first-party.md) | Serve the tracker from your own domain through nginx, Caddy, Traefik or a Cloudflare Worker |
| [Multi-domain tracking](tracking/multi-domain.md) | One instance, many websites, each with a tracking host on its own domain |
| [Mobile and desktop apps](tracking/mobile-apps.md) | App SDKs for Flutter, Android, iOS and React Native, apps in adnek, crash reports, store notifications, the app wire protocol |
| [Server-side tracking](tracking/server-side.md) | The tracking API with ingest tokens and publishable keys, examples in curl, Node.js, Python and PHP |
| [Error tracking](tracking/errors.md) | Browser and backend errors grouped by cause, with releases, alerts, REST and MCP |
| [Heatmaps](tracking/heatmaps.md) | Click, move and scroll heatmaps on the live page |
| [Session recordings](tracking/recordings.md) | Replays of consented visits: masking, storage in S3 or ClickHouse, limits and retention |
| [Form and media analytics](tracking/forms-and-media.md) | Form starts, submissions and drop-off fields; plays, completion and time watched |
| [Subscriptions](tracking/subscriptions.md) | Subscription and in-app purchase events, refunds and the Subscriptions report |
| [Server log import](tracking/server-logs.md) | nginx, Apache and CloudFront access logs with `adnek import-logs` |
| [Cloudflare](tracking/cloudflare.md) | Logpush and a Worker that forward what Cloudflare sees |
| [Bots and AI traffic](tracking/bots-and-ai.md) | The Bots and AI traffic reports, their sources and what can be detected |
| [Compatibility with existing tracking code](tracking/compatibility.md) | Existing tracking code and SDKs send to adnek after changing the tracker URL |

## AI clients and agents

| Page | Contents |
|---|---|
| [Connect AI clients (MCP)](mcp.md) | Connect Claude, ChatGPT and other AI clients; the organization MCP policy, data classes, restrictions, cost budget, tools, resources, charts and exports |
| [AI agents, changes and approvals](ai-agents.md) | Agents with their own identity and limited access, OAuth client credentials, ID-JAG, confirmations, approvals and proposals |
| [Embed adnek in your app](mcp-embed.md) | Let the users of your product ask about their own data with short-lived embed tokens |

## Use the data elsewhere

| Page | Contents |
|---|---|
| [REST API and command-line client](api.md) | Tokens, endpoints, deleting and restoring websites and apps, file exports, public dashboards, the `adnek` CLI |
| [Alerts and webhooks](alerts-and-webhooks.md) | Alert conditions, delivery, payloads and signatures, event webhooks for goals, orders, refunds and errors |
| [Raw data export](data-export.md) | Daily export of raw events and visits to an S3-compatible bucket, the raw events API, loading into warehouses |
| [BI tools](bi-tools.md) | Grafana, Metabase and Looker Studio recipes; direct read-only ClickHouse access |

## Privacy and access

| Page | Contents |
|---|---|
| [Privacy and compliance](privacy-and-compliance.md) | Privacy defaults, compliance presets, consent, GDPR tools, recognizing visitors across websites and apps |
| [Data inventory](privacy/data-inventory.md) | What the tracker reads and stores per mode, every stored field, legal basis per mode |
| [Privacy templates](privacy/templates.md) | Starting points that need legal review: privacy notice wording, an Art. 30 record entry, a processor (DPA) checklist, data-subject requests |
| [Users, roles and SSO](sso-and-users.md) | First administrator, roles, two-step verification, API tokens, single sign-on (OIDC, SAML) |

## Develop adnek

| Page | Contents |
|---|---|
| [Developing adnek](development/README.md) | Where to start as a contributor |
| [Architecture overview](development/architecture.md) | Roles, data flow, principles, stack |
| [Project structure](development/project-structure.md) | Directory tree, import rules, request flow, recipes for common changes |
| [Conventions](development/conventions.md) | Binding code rules |
| [UI guidelines](development/ui-guidelines.md) | Tokens, number formatting, i18n, layout, accessibility |

## Project

[Contributing](../CONTRIBUTING.md) · [Security policy](../SECURITY.md) · [Support](../SUPPORT.md) ·
[Changelog](../CHANGELOG.md) · [Code of conduct](../CODE_OF_CONDUCT.md)
