# adnek

**Privacy-first, self-hosted web analytics with an API and an MCP server built in.**

[Website](https://adnek.com) · [Documentation](docs/README.md) · [Install](docs/install/README.md) · [Changelog](CHANGELOG.md)

adnek counts visitors without cookies, keeps every event on your own infrastructure, and answers questions about your
traffic through one semantic layer, whether they come from the web UI, the REST API, the `adnek` CLI or an AI
assistant over MCP. It runs as one binary with PostgreSQL and ClickHouse, from a single VM to a Kubernetes cluster.

> **Status: 0.0.2, early release.** adnek works and is tested, but it is young: expect breaking changes before 1.0.
> Pin the version you run and read the [changelog](CHANGELOG.md) before upgrading.

## Features

- **Cookieless tracking by default.** A tracker of about 3.6 KB gzipped (`/adnek.js`) with single-page-app support, custom events
  with properties, outlinks, downloads, 404s, campaigns, ecommerce and an opt-out. The visitor id is a daily-rotating
  hash; the raw IP is never stored. Consent mode, Do Not Track and Global Privacy Control are honoured. Also works
  with [existing tracking code and SDKs](docs/tracking/compatibility.md) by changing only the tracker URL.
- **Websites and apps.** App SDKs for [Flutter, Android, iOS and React Native](docs/tracking/mobile-apps.md) with crash
  reports and store notifications, [error tracking](docs/tracking/errors.md) for browsers and backends,
  [heatmaps](docs/tracking/heatmaps.md) and [session recordings](docs/tracking/recordings.md) of consented visits.
- **Reports without archiving.** Overview, pages, sources and channels (including AI assistants), locations, devices,
  events, goals, funnels, transitions, ecommerce, a visits log, realtime, custom dimensions, an explorer for any
  metric by up to two dimensions, dashboards, comparisons and CSV/Excel export. Segments and goals apply
  retroactively.
- **MCP for AI clients.** A built-in MCP server lets Claude, ChatGPT and other MCP clients query your analytics
  through OAuth 2.1, with the same permissions as the UI. Riskier changes over MCP wait for a confirmation or a
  person's approval in adnek, and owners decide which data AI clients may see.
- **API and automation.** REST API with an OpenAPI 3.1 spec, a command-line client, server-side tracking, alerts,
  scheduled email and PDF reports, signed webhooks, Slack and Teams notification channels, embeddable public dashboards.
- **Privacy and compliance tools.** Presets for common rule sets, retention, IP and parameter exclusions, consent
  modes and GDPR tools to find, export and delete a person's data.
- **Teams and security.** Organizations, roles and access per website or app, passkeys, authenticator apps, single sign-on
  (OIDC and SAML), scoped API tokens and an audit log.
- **One server or a cluster.** One container image for every role, Docker Compose with automatic HTTPS for one
  server, compose files for Coolify and Dokploy, a Helm chart for high availability, Prometheus metrics, multi-arch
  signed releases.

## Quickstart

Needs Docker with the compose plugin, `git` and `openssl`:

```sh
git clone https://github.com/adnek-com/adnek.git && cd adnek/deploy/compose
echo "ADNEK_VERSION=0.0.2" > .env
echo "ADNEK_DB_PASSWORD=$(openssl rand -hex 24)" >> .env
echo "ADNEK_DB_READER_PASSWORD=$(openssl rand -hex 24)" >> .env
echo "ADNEK_SECRET_KEY=$(openssl rand -base64 32)" >> .env
docker compose pull adnek && docker compose up -d --wait
docker compose exec adnek /adnek bootstrap --admin-email you@example.com \
  --org "My Org" --site "My Site" --domain example.com
```

This runs `ghcr.io/adnek-com/adnek:0.0.2` with PostgreSQL and ClickHouse. `bootstrap` prints a one-time link to set
your password and the tracking snippet for your website:

```html
<script defer src="http://localhost:8080/adnek.js" data-site="1"></script>
```

Then open <http://localhost:8080/>. The full walkthrough, with troubleshooting, is in
[Getting started](docs/getting-started.md).

**For production:** [Docker Compose on a VPS](docs/install/docker-compose-vps.md) with automatic HTTPS,
[Coolify](docs/install/coolify.md), [Dokploy](docs/install/dokploy.md), [k3s](docs/install/k3s.md) or
[Kubernetes with Helm](docs/install/kubernetes-helm.md). [Installing adnek](docs/install/README.md) helps you choose.

## Documentation

| | |
|---|---|
| [Getting started](docs/getting-started.md) | Run adnek locally and send a first pageview |
| [Installing](docs/install/README.md) | Production installs, sizing, configuration, upgrades and backups, operations |
| [Tracking](docs/tracking/README.md) | Snippet, single-page apps, events, ecommerce, consent, first-party serving, server-side tracking |
| [Mobile and desktop apps](docs/tracking/mobile-apps.md) | App SDKs for Flutter, Android, iOS and React Native |
| [Connect AI clients (MCP)](docs/mcp.md) | Connect Claude, ChatGPT and other AI clients; control what they may do |
| [AI agents, changes and approvals](docs/ai-agents.md) | Agents with limited access, confirmations and approvals |
| [Embed adnek in your app](docs/mcp-embed.md) | Let the users of your product ask about their own data |
| [REST API and command-line client](docs/api.md) | Automate with the REST API and the CLI, exports, public dashboards |
| [Alerts and webhooks](docs/alerts-and-webhooks.md) | Alerts, event webhooks and signature checks |
| [Privacy and compliance](docs/privacy-and-compliance.md) | Defaults, presets, consent, GDPR tools |
| [Users, roles and SSO](docs/sso-and-users.md) | Roles and permissions, two-step verification, tokens, single sign-on |
| [Developing adnek](docs/development/README.md) | Architecture, project structure, conventions for contributors |

Everything is indexed in [docs/](docs/README.md).

## Contributing

Bug reports, documentation fixes and code are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development
setup and the pull request rules, and [SUPPORT.md](SUPPORT.md) for where to ask questions. Please report security
problems privately as described in [SECURITY.md](SECURITY.md). Everyone taking part follows the
[code of conduct](CODE_OF_CONDUCT.md).

## Licence

adnek is licensed under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0-only). If you run a modified
adnek as a network service, offer its source to your users: set `ADNEK_SOURCE_URL`, which Settings › About links to.
Third-party licences: [NOTICE](NOTICE) and [web/public/third-party-licenses.txt](web/public/third-party-licenses.txt).
