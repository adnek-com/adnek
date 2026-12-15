# Coolify

Run adnek as a Docker Compose resource on [Coolify](https://coolify.io) v4. Coolify's proxy (Traefik or Caddy)
terminates TLS and gets the certificates; the stack is adnek (all roles in one process), PostgreSQL and ClickHouse,
from [`deploy/coolify/docker-compose.yml`](../../deploy/coolify/docker-compose.yml). Coolify generates the secrets.

This guide is for adnek **0.0.1** and Coolify **v4.7** (older v4 releases name some pages differently).
[What has been verified](#what-has-been-verified) says what was run and what is documented only.

> **Names used in this guide:** admin host `analytics.example.com` (UI, API, MCP; you sign in here), website
> `www.example.org`, its first-party tracking host `analytics.example.org`. Replace them with your own.

## Before you start

- A server managed by Coolify with ports 80 and 443 reachable, and Coolify's proxy running.
- **Sizing:** [Sizing](README.md#sizing) (tier S), plus about 1 GB RAM for Coolify itself. More, or high
  availability: [Kubernetes (Helm)](kubernetes-helm.md).
- **Host names**, each with an `A` (and `AAAA`) record pointing at the Coolify server:
  - the **admin host**, e.g. `analytics.example.com`: web UI, API, MCP. You sign in here; tracking from it works too.
  - optional **tracking hosts**, one per website on the website's own domain, e.g. `analytics.example.org` for
    `www.example.org`. A tracking host serves only the tracker script and the collector (`/adnek.js`,
    `/api/event` and the other collector paths) and answers 404 for everything else. Because the requests stay
    on the website's own domain, browsers treat them as first-party and content blockers that block known
    analytics domains do not match them. See [Multi-domain tracking](../tracking/multi-domain.md).

**Difference to the [VPS guide](docker-compose-vps.md):** there, Caddy issues a certificate for a new tracking host
automatically the first time it is used. Coolify's proxy only serves host names listed in the resource, so **every
tracking host is added as a domain in Coolify** (step 4) and the resource is redeployed.

## 1. Create the resource

1. In your project, **+ New** › **Docker Compose Empty**.
2. Paste the content of [`deploy/coolify/docker-compose.yml`](../../deploy/coolify/docker-compose.yml) (from the
   `v0.0.1` tag) and save.

Alternatively deploy from Git: **+ New** › **Public Repository**, `https://github.com/adnek-com/adnek`, branch or tag
`v0.0.1`, build pack **Docker Compose**, base directory `/deploy/coolify`, compose file `/docker-compose.yml`.

Coolify shows three components: `adnek`, `postgres` and `clickhouse`. adnek downloads the DB-IP City Lite location
database itself, in the background.

## 2. Domain of the admin host

On **Domains**, add a domain for the service `adnek`: `https://analytics.example.com:8080`. The `:8080` is the port
inside the container, not a public port; visitors use `https://analytics.example.com`. (In older v4 releases, set it in
the **Domains** field of the `adnek` card.)

Coolify passes the **first** domain of the service to adnek as `ADNEK_BASE_URL` (via `SERVICE_URL_ADNEK`). Keep the
admin host first when you add tracking hosts later.

## 3. Environment variables

Open **Environment Variables**. Coolify generated these on save and keeps them across deployments:

| Variable | Generated value | Used as |
|---|---|---|
| `SERVICE_HEX_64_DB` | 64 hex characters (32 random bytes) | Postgres and ClickHouse password |
| `SERVICE_REALBASE64_32_SECRET` | base64 of 32 random bytes | `ADNEK_SECRET_KEY` |
| `SERVICE_URL_ADNEK` | `https://` + first domain of `adnek` | `ADNEK_BASE_URL` |

**Copy `SERVICE_REALBASE64_32_SECRET` into your password manager now.** It encrypts 2FA secrets and passkeys;
database backups are useless for those without it. Never change it or `SERVICE_HEX_64_DB` after the first deploy (the
databases keep the old password; for the key see [Rotating the secret key](../configuration.md#rotating-the-secret-key)).

Optional variables (leave empty to keep the default):

| Variable | Default | Notes |
|---|---|---|
| `ADNEK_VERSION` | `0.0.1` | Image tag `ghcr.io/adnek-com/adnek:<version>`. Change it to upgrade. |
| `ADNEK_PUBLIC_IPS` | empty | The server's public IPv4/IPv6, comma separated: Settings shows them as the DNS target of tracking hosts and the check verifies them. |
| `ADNEK_SMTP_URL`, `ADNEK_SMTP_PASSWORD`, `ADNEK_MAIL_FROM` | empty | Mail for invitations, password resets, alerts and scheduled reports: `smtp://user@host:587` or `smtps://user@host:465`. |
| `ADNEK_STRICT_HOSTS` | `false` | `true`: 404 for every host name that is neither the admin host nor a configured tracking host. |
| `ADNEK_GEOIP_PATH` | `/data/dbip-city-lite.mmdb` | Set it to an empty value to run without locations (and without the download). |
| `ADNEK_TRUSTED_PROXIES` | private ranges | CIDRs whose `X-Forwarded-For` adnek trusts. The default (`10.0.0.0/8,172.16.0.0/12,192.168.0.0/16`) covers Coolify's proxy on the Docker networks; adnek is not reachable any other way. Add your CDN's ranges if one sits in front of Coolify. |
| `ADNEK_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

Any other `ADNEK_*` setting ([environment reference](../configuration.md#environment-reference)) goes into the
compose file's `environment:` list of `adnek` (**Edit Compose File**).

## 4. Deploy and create the administrator

Click **Deploy**. The first start pulls the images, creates the databases, runs the migrations and starts adnek,
which downloads the GeoIP database in the background; then `adnek`, `postgres` and `clickhouse` report healthy and
the proxy gets the certificate.

While no user exists, adnek logs a one-time setup URL. Open the **Logs** of the `adnek` component and look for
`no user exists yet`; the `setup_url` field holds `https://analytics.example.com/setup?token=…`. Open it: a wizard
creates your administrator account, the organization and the first website. The URL is single use, a new one is logged
at every start, and all of them stop working once a user exists.

Alternatively, on the server via SSH (the adnek image has no shell, so Coolify's terminal cannot open it):

```sh
docker ps --format '{{.Names}}' | grep '^adnek-'        # adnek-<resource id>
docker exec adnek-<resource id> /adnek bootstrap --admin-email you@example.com \
  --org "My Org" --site "My Site" --domain example.org --timezone Europe/Berlin
```

It prints a one-time link (24 h) to set the password, the website's id (`site_id`) and the snippet.

## 5. Add the snippet

Copy the snippet from **Settings › Tracking & snippets** in adnek into the `<head>` of every page of your website:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

Open the website, then **Realtime** in adnek. Frameworks, events, consent and CSP: [Tracking](../tracking/README.md).

## 6. Tracking hosts (optional)

For each website, e.g. `www.example.org` with tracking host `analytics.example.org`:

1. In adnek, **Settings › Tracking & snippets › Tracking domain** of the website: enter `analytics.example.org`, save.
2. Create the `A`/`AAAA` records for `analytics.example.org` pointing at the Coolify server.
3. In Coolify, add a second domain to the service `adnek`: `https://analytics.example.org:8080` (keep
   `https://analytics.example.com:8080` first), then **Redeploy**.
4. In adnek, click **Check**: DNS, HTTPS certificate and "Reaches this instance" should pass. Then replace the
   snippet on the website with the one shown in the pane.

The stored domain list then reads `https://analytics.example.com:8080,https://analytics.example.org:8080`. adnek serves
only the collector on `analytics.example.org`; the UI stays on the admin host.

## Updates

Read the release notes in the [CHANGELOG](../../CHANGELOG.md) (before 1.0 any release may break things) and take a
[backup](#backups). Then set `ADNEK_VERSION` to the new version and **Redeploy**. adnek runs the database migrations
when it starts and reports healthy only when they are done; the health check allows 10 minutes for a long migration,
so do not restart it in between. If the release notes mention changes to the compose file, update it via
**Edit Compose File** first. Migrations are forward-only: going back means restoring the backup.

## Backups

Coolify can schedule backups of the `postgres` component itself (its **Backups** tab, optionally to S3), but not of
ClickHouse, which holds all events. The commands below back up both; run them on the server via SSH or from cron.
Coolify names the containers `<component>-<resource id>`; the resource id is the random string in the resource's
URL and in `docker ps`:

```sh
id=<resource id>
pg=postgres-$id; ch=clickhouse-$id
d=$(date +%F)
docker exec "$pg" pg_dump -U adnek -d adnek -Fc > adnek-pg-$d.dump
docker exec "$ch" sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --query \"BACKUP DATABASE adnek TO File('adnek-ch-$d.zip')\""
docker cp "$ch:/var/lib/clickhouse/backups/adnek-ch-$d.zip" .
docker exec "$ch" rm "/var/lib/clickhouse/backups/adnek-ch-$d.zip"
```

Copy the files off the server, and keep `SERVICE_REALBASE64_32_SECRET` separately.

Restore (with the same `id`, `pg` and `ch`):

```sh
docker stop adnek-$id                # nothing may write while the databases are replaced
docker cp adnek-ch-2026-12-10.zip "$ch:/var/lib/clickhouse/backups/"
docker exec "$ch" chown clickhouse:clickhouse /var/lib/clickhouse/backups/adnek-ch-2026-12-10.zip
docker exec "$ch" sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --multiquery --query \"DROP DATABASE IF EXISTS adnek SYNC; RESTORE DATABASE adnek FROM File('adnek-ch-2026-12-10.zip')\""
docker exec "$pg" dropdb -U adnek --force adnek
docker exec "$pg" createdb -U adnek adnek
docker exec -i "$pg" pg_restore -U adnek -d adnek --no-owner < adnek-pg-2026-12-10.dump
```

Then start adnek again (`docker start adnek-$id`, or **Restart** in Coolify). Test a restore now and then; more on backups (S3, incremental):
[Upgrading and backup](../upgrading-and-backup.md#backups-and-restore).

## Logs and metrics

The **Logs** page shows each component's output (adnek logs JSON lines). The Prometheus endpoint `/metrics` is on
port 9090 inside the Docker network and is not routed by the proxy; never add a public domain for it. A quick look
from the server: `docker exec postgres-$id wget -qO- http://adnek:9090/metrics | grep adnek_collector_events_total`.
For Prometheus, run it in the same Docker network. What to monitor: [Operations](../operations.md#monitoring).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `adnek` stays unhealthy, logs show `ADNEK_SECRET_KEY must be 32 random bytes, base64` | The variable was edited by hand. On a new install, delete it and let Coolify regenerate it (re-save the compose file), or paste the output of `openssl rand -base64 32`. |
| `adnek` stays unhealthy, logs show `password authentication failed` | `SERVICE_HEX_64_DB` changed after the databases were created. Set it back to the old value, or delete the stack's volumes on a new install. |
| `ADNEK_BASE_URL must be an absolute http(s) URL` | No domain on the `adnek` service. Add one (step 2) and redeploy. |
| Snippets and links show an `sslip.io` host | Coolify generated a domain before you set yours. Replace it (step 2) and redeploy. |
| Certificate error in the browser | DNS does not point at the server yet, or ports 80/443 are closed. Check the proxy logs in Coolify (**Servers › Proxy**). |
| Tracking host check fails on "HTTPS certificate" or "Reaches this instance" | The host is not in the `adnek` service's domains, or the resource was not redeployed after adding it. |
| No country, region or city; the log shows `geoip: download failed` | The server cannot reach `download.db-ip.com`. adnek runs without locations and retries every hour; fix outbound HTTPS, or set `ADNEK_GEOIP_PATH` to an empty value to turn geo off. |
| All visitors in one location / one visitor | A CDN in front of Coolify: add its ranges to `ADNEK_TRUSTED_PROXIES` and let Coolify's proxy trust them. |
| No data in reports | [Tracking › Troubleshooting](../tracking/README.md#troubleshooting). |

## Notes on the compose file

- No service publishes a port; Coolify's proxy reaches adnek on the Docker network. `/metrics` and the internal
  endpoints on port 9090 stay internal.
- For plain Docker use the [VPS guide](docker-compose-vps.md).
- adnek runs read-only, non-root, without capabilities; data lives in the named volumes `adnek-data` (queue,
  GeoIP file), `postgres-data` and `clickhouse-data` (Coolify prefixes them with the resource id). Deleting the resource
  with its volumes deletes all data.
- ClickHouse writes backups to its default backup path (`/var/lib/clickhouse/backups/`, inside its volume); no extra
  configuration file is needed.

## What is not covered

- Coolify's one-click service catalog: the compose file carries the template header, but adnek is not listed there.
- High availability or more than one server: [Kubernetes (Helm)](kubernetes-helm.md).
- Coolify's own installation and server setup: [coolify.io/docs](https://coolify.io/docs).

## What has been verified

On 2026-12-12, with an image built from the repository (before 0.0.1 was published) and Docker Desktop
(Compose 2.23):

- The variable names and generators were checked against the Coolify documentation and the Coolify source
  (`SERVICE_REALBASE64_32_*` is base64 of 32 random bytes, `SERVICE_HEX_64_*` is 32 random bytes as hex,
  `SERVICE_URL_*` takes the first domain of the service without its port).
- The compose file was run with plain Docker as project `adnek-coolifytest`, with the Coolify-only line
  (`exclude_from_hc`) removed, the three `SERVICE_*` variables set by hand (`openssl rand -hex 32`,
  `openssl rand -base64 32`, a local URL) and a loopback port added for the test: all services healthy in 20 s,
  GeoIP downloaded, `bootstrap` worked, `/readyz` ok; a pageview sent with `Host: analytics.example.org` (a
  configured tracking host) and an `X-Forwarded-For` was accepted with the right country (the private ranges were
  trusted); the UI answered 404 on the tracking host; `adnek migrate` ran; a `pg_dump` and a ClickHouse
  `BACKUP … TO File(…)` were restored with the commands above (events and websites back, adnek ready). Torn down
  with `down -v`.

**Not tested:** a real Coolify instance (the UI steps follow the Coolify documentation), Coolify's proxy and
Let's Encrypt, the Git-based variant, tracking hosts as extra Coolify domains.
