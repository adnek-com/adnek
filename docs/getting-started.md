# Getting started

Run adnek on your machine with Docker Compose, add the first website and send a pageview. This takes a few minutes
and needs Docker with the compose plugin, `git` and `openssl`. For a production server, continue with
[Installing adnek](install/README.md) afterwards.

## 1. Start the stack

The stack is adnek (all roles in one process), PostgreSQL and ClickHouse:

```sh
git clone https://github.com/adnek-com/adnek.git && cd adnek/deploy/compose
echo "ADNEK_VERSION=0.0.2" > .env
echo "ADNEK_DB_PASSWORD=$(openssl rand -hex 24)" >> .env
echo "ADNEK_DB_READER_PASSWORD=$(openssl rand -hex 24)" >> .env
echo "ADNEK_SECRET_KEY=$(openssl rand -base64 32)" >> .env   # user ids, SSO, 2FA, passkeys, channels: docs/configuration.md
docker compose pull adnek
docker compose up -d --wait
```

This runs the released image `ghcr.io/adnek-com/adnek:0.0.2`. To build from your checkout instead, run
`docker compose up -d --build`.

## 2. Create the administrator and the first website

```sh
docker compose exec adnek /adnek bootstrap --admin-email you@example.com \
  --org "My Org" --site "My website" --domain example.com --timezone Europe/Berlin
```

`bootstrap` creates the organization, the website (`--site`) and you as the first administrator (owner and instance
administrator). It prints a one-time link (valid 24 hours) where you set your password, the website's id
(`site_id`) and the tracking snippet. Add `--with-token` for a 30-day API token (shown once).

Open the link, set a password and sign in at <http://localhost:8080/>.

Other ways to create the first administrator (setup wizard, headless environment variables):
[Users, roles and SSO](sso-and-users.md#the-first-administrator).

## 3. Add the snippet to a website

```html
<script defer src="http://localhost:8080/adnek.js" data-site="1"></script>
```

Settings › Tracking & snippets shows the snippet for your website, with short guides for HTML, React and Next.js,
WordPress, tag managers and existing tracking code. Events from hosts other than the website's domain (and its
subdomains) are dropped: for a local test page, add `localhost` under Settings › Privacy › Allowed hosts. Everything
about tracking a website, including Vue, Nuxt and Astro: [Tracking](tracking/README.md). For an iOS, Android,
Flutter or React Native app, choose **Add app…** in the switcher instead: [mobile and desktop apps](tracking/mobile-apps.md).

To check the pipeline without a website, send an event by hand (a browser user agent is needed: `curl`'s own counts as
a bot and is dropped):

```sh
curl -A 'Mozilla/5.0 Chrome/131' -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"pageview","url":"https://example.com/"}' http://localhost:8080/api/event
```

The visit appears in Realtime within seconds.

## Troubleshooting

- **Port 8080 taken?** Add `ADNEK_PORT=18080` and `ADNEK_BASE_URL=http://localhost:18080` to `.env` (the base URL
  feeds the snippet and links).
- **Git Bash on Windows** rewrites `/adnek` to a Windows path: prefix the `exec` line with `MSYS_NO_PATHCONV=1`.
- **`202` but nothing in reports:** requests with `DNT: 1` / `Sec-GPC: 1`, a bot user agent (`curl`, HTTP libraries,
  `HeadlessChrome`, `bot`, …) or a host that is not the website's are accepted with `202` and dropped. The reason is
  counted in `adnek_collector_dropped_total` on the internal metrics port; more in
  [Tracking › Troubleshooting](tracking/README.md#troubleshooting).
- A running server picks up websites and apps created later by `bootstrap` on their first event; other changes within 30 s
  (`ADNEK_SITE_REFRESH_INTERVAL`).

## Next steps

- [Install for production](install/README.md): Docker Compose on a VPS with automatic HTTPS, Coolify, Dokploy, k3s or
  Kubernetes.
- [Connect an AI client over MCP](mcp.md).
- [Privacy and compliance](privacy-and-compliance.md): defaults and presets.
