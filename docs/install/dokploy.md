# Dokploy

Run adnek as a Docker Compose service on [Dokploy](https://dokploy.com). Dokploy's Traefik terminates TLS with
Let's Encrypt certificates; the stack is adnek (all roles in one process), PostgreSQL and ClickHouse, from
[`deploy/dokploy/docker-compose.yml`](../../deploy/dokploy/docker-compose.yml).

This guide is for adnek **0.0.2**; the Dokploy steps follow the Dokploy documentation (Docker Compose service,
Domains tab). [What has been verified](#what-has-been-verified) says what was run and what is documented only.

> **Names used in this guide:** admin host `analytics.example.com` (UI, API, MCP; you sign in here), website
> `www.example.org`, its first-party tracking host `analytics.example.org`. Replace them with your own.

## Before you start

- A server managed by Dokploy with ports 80 and 443 reachable.
- **Sizing:** [Sizing](README.md#sizing) (tier S), plus about 1 GB RAM for Dokploy itself. More, or high
  availability: [Kubernetes (Helm)](kubernetes-helm.md).
- **Host names**, each with an `A` (and `AAAA`) record pointing at the Dokploy server:
  - the **admin host**, e.g. `analytics.example.com`: web UI, API, MCP. You sign in here; tracking from it works too.
  - optional **tracking hosts**, one per website on the website's own domain, e.g. `analytics.example.org` for
    `www.example.org`. A tracking host serves only the tracker script and the collector (`/adnek.js`,
    `/api/event` and the other collector paths) and answers 404 for everything else. Because the requests stay on
    the website's own domain, browsers treat them as first-party and content blockers that block known analytics
    domains do not match them. See [Multi-domain tracking](../tracking/multi-domain.md).
- `openssl` on any machine, to generate two secrets.

**Difference to the [VPS guide](docker-compose-vps.md):** there, Caddy issues a certificate for a new tracking host
automatically the first time it is used. Dokploy's Traefik only serves host names listed in the Domains tab, so
**every tracking host is added as a domain** (step 6) and the service is redeployed.

## 1. Create the service

1. In a project, **Create Service** › **Compose**, compose type **Docker Compose**.
2. Source: **Raw**, paste the content of [`deploy/dokploy/docker-compose.yml`](../../deploy/dokploy/docker-compose.yml)
   (from the `v0.0.2` tag) and save. Or **Git**: repository `https://github.com/adnek-com/adnek.git`, branch
   `v0.0.2`, compose path `./deploy/dokploy/docker-compose.yml`.
3. Under **Advanced**, turn on **Isolated Deployments**. The stack's service names (`postgres`, `clickhouse`) are
   common; without isolation another app on the shared Dokploy network could answer to them.

## 2. Environment

Generate the secrets on any machine:

```sh
openssl rand -hex 32        # ADNEK_DB_PASSWORD (hex only: it is embedded in connection URLs)
openssl rand -hex 32        # ADNEK_DB_READER_PASSWORD (a second, different value)
openssl rand -base64 32     # ADNEK_SECRET_KEY
```

In the **Environment** tab enter (Dokploy writes them to the `.env` file next to the compose file):

```sh
ADNEK_DOMAIN=analytics.example.com
ADNEK_DB_PASSWORD=<64 hex characters>
ADNEK_DB_READER_PASSWORD=<64 other hex characters>
ADNEK_SECRET_KEY=<base64 of 32 bytes>
ADNEK_VERSION=0.0.2
```

**Keep `ADNEK_SECRET_KEY` in your password manager.** It encrypts 2FA, passkey, SSO and channel secrets and keys user-id
pseudonyms ([what it is needed for](../configuration.md#without-a-secret-key)); database backups cannot restore those
without it. Never change it or `ADNEK_DB_PASSWORD` after the first deploy (the databases keep the
old password; for the key see [Rotating the secret key](../configuration.md#rotating-the-secret-key)).
`ADNEK_DB_READER_PASSWORD` is the password of the read-only ClickHouse user whose [row policies](../configuration.md#row-policies)
keep organizations apart; it can change at any redeploy (ClickHouse and adnek read it at start). An install from before
it was required adds it and redeploys.

Optional variables:

| Variable | Default | Notes |
|---|---|---|
| `ADNEK_ADMIN_EMAIL`, `ADNEK_ADMIN_PASSWORD` | empty | First administrator without a shell or setup link: created at start while no user exists. Change the password after the first sign-in. `ADNEK_ADMIN_ORG` names the organization (default `Default`). |
| `ADNEK_PUBLIC_IPS` | empty | The server's public IPv4/IPv6, comma separated: Settings shows them as the DNS target of tracking hosts and the check verifies them. |
| `ADNEK_SMTP_URL`, `ADNEK_SMTP_PASSWORD`, `ADNEK_MAIL_FROM` | empty | Mail for invitations, password resets, alerts and scheduled reports: `smtp://user@host:587` or `smtps://user@host:465`. |
| `ADNEK_STRICT_HOSTS` | `false` | `true`: 404 for every host name that is neither the admin host nor a configured tracking host. |
| `ADNEK_GEOIP_PATH` | `/data/dbip-city-lite.mmdb` | `ADNEK_GEOIP_PATH=` (empty) runs without locations and skips the download. |
| `ADNEK_TRUSTED_PROXIES` | private ranges | CIDRs whose `X-Forwarded-For` and `X-Forwarded-Host` adnek trusts. The default (`10.0.0.0/8,172.16.0.0/12,192.168.0.0/16`) covers Traefik on the Docker networks, but also every other container on a network adnek shares (rate-limit bypass, forged audit addresses). After the first deploy narrow it to the stack's own network: `docker network inspect <network of this compose> -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}'` (with **Isolated Deployments** only this stack and Traefik join it). Add your CDN's ranges if one sits in front of Dokploy. |
| `ADNEK_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

Any other `ADNEK_*` setting ([environment reference](../configuration.md#environment-reference)) goes into the
compose file's `environment:` list of `adnek`.

## 3. Domain of the admin host

In the **Domains** tab, **Add Domain**:

| Field | Value |
|---|---|
| Service Name | `adnek` |
| Host | `analytics.example.com` (the same as `ADNEK_DOMAIN`) |
| Path | `/` |
| Container Port | `8080` |
| HTTPS | on |
| Certificate Provider | Let's Encrypt |

Dokploy adds the Traefik labels and its network to the `adnek` service at deploy time (**Preview Compose** shows the
result). Do not add `ports:` to the compose file.

## 4. Deploy and create the administrator

Click **Deploy**. The first start pulls the images, creates the databases, runs the migrations and starts adnek,
which downloads the GeoIP database in the background; Traefik gets the certificate within a few seconds after that.

While no user exists, adnek logs a one-time setup URL. Open the **Logs** tab, pick the `adnek` container and look
for `no user exists yet`; the `setup_url` field holds `https://analytics.example.com/setup?token=…`. Open it: a wizard
creates your administrator account, the organization and the first website. The URL is single use, a new one is logged
at every start, and all of them stop working once a user exists.

Alternatively, on the server via SSH (the adnek image has no shell, so a container terminal cannot open it):

```sh
docker ps --format '{{.Names}}' | grep -- '-adnek-1$'     # <app name>-adnek-1
docker exec <app name>-adnek-1 /adnek bootstrap --admin-email you@example.com \
  --org "My Org" --site "My Site" --domain example.org --timezone Europe/Berlin
```

It prints a one-time link (24 h) to set the password, the website's id (`site_id`) and the snippet.

**Verify.** All three containers are healthy, and `https://analytics.example.com/readyz` answers
`{"status":"ok",…}`.

## 5. Add the snippet

Copy the snippet from **Settings › Tracking & snippets** in adnek into the `<head>` of every page of your website:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

Open the website, then **Realtime** in adnek. Frameworks, events, consent and CSP: [Tracking](../tracking/README.md).

## 6. Tracking hosts (optional)

For each website, e.g. `www.example.org` with tracking host `analytics.example.org`:

1. In adnek, **Settings › Tracking & snippets › Tracking domain** of the website: enter `analytics.example.org`, save.
2. Create the `A`/`AAAA` records for `analytics.example.org` pointing at the Dokploy server.
3. In Dokploy, **Domains** › **Add Domain**: service `adnek`, host `analytics.example.org`, container port `8080`,
   HTTPS on, Let's Encrypt. **Redeploy** (domain changes of a Compose service take effect only after a deploy).
4. In adnek, click **Check**: DNS, HTTPS certificate and "Reaches this instance" should pass. Then replace the
   snippet on the website with the one shown in the pane.

`ADNEK_DOMAIN` stays the admin host; adnek serves only the collector on `analytics.example.org`.

## Updates

Read the release notes in the [CHANGELOG](../../CHANGELOG.md) (before 1.0 any release may break things) and take a
[backup](#backups). Then change `ADNEK_VERSION` in the **Environment** tab and **Deploy**. adnek runs the database
migrations when it starts and reports healthy only when they are done; the health check allows 10 minutes for a long
migration, so do not restart it in between. With the Raw source, paste the compose file of the new release if its
release notes mention changes. Migrations are forward-only: going back means restoring the backup.

## Backups

ClickHouse holds all events, Postgres the accounts, websites, apps and settings. Back up both with the commands below, on the
server via SSH or from cron. Containers are named `<app name>-<service>-1`; the app name is shown in the service's
**General** tab and in `docker ps`:

```sh
app=<app name>
pg=$app-postgres-1; ch=$app-clickhouse-1
d=$(date +%F)
docker exec "$pg" pg_dump -U adnek -d adnek -Fc > adnek-pg-$d.dump
docker exec "$ch" sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --query \"BACKUP DATABASE adnek TO File('adnek-ch-$d.zip')\""
docker cp "$ch:/var/lib/clickhouse/backups/adnek-ch-$d.zip" .
docker exec "$ch" rm "/var/lib/clickhouse/backups/adnek-ch-$d.zip"
```

Copy the files off the server, and keep `ADNEK_SECRET_KEY` separately. Dokploy's **Volume Backups** (named volumes
to S3) are a useful extra, but a copy of a running database volume is only crash-consistent; keep the dumps as the
primary backup.

Restore (with the same `app`, `pg` and `ch`):

```sh
docker stop $app-adnek-1             # nothing may write while the databases are replaced
docker cp adnek-ch-2026-12-10.zip "$ch:/var/lib/clickhouse/backups/"
docker exec "$ch" chown clickhouse:clickhouse /var/lib/clickhouse/backups/adnek-ch-2026-12-10.zip
docker exec "$ch" sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --multiquery --query \"DROP DATABASE IF EXISTS adnek SYNC; RESTORE DATABASE adnek FROM File('adnek-ch-2026-12-10.zip')\""
docker exec "$pg" dropdb -U adnek --force adnek
docker exec "$pg" createdb -U adnek adnek
docker exec -i "$pg" pg_restore -U adnek -d adnek --no-owner < adnek-pg-2026-12-10.dump
docker start $app-adnek-1
```

Test a restore now and then; more on backups (S3, incremental):
[Upgrading and backup](../upgrading-and-backup.md#backups-and-restore).

## Logs and metrics

The **Logs** tab shows each container's output (adnek logs JSON lines); **Monitoring** shows CPU and memory. The
Prometheus endpoint `/metrics` is on port 9090 inside the Docker network and has no domain; never add one. A quick
look from the server: `docker exec $app-postgres-1 wget -qO- http://adnek:9090/metrics | grep adnek_collector_events_total`.
For Prometheus, run it in the same Docker network. What to monitor: [Operations](../operations.md#monitoring).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Deploy fails with `required variable ADNEK_… is missing a value` | Set it in the **Environment** tab and deploy again. |
| `adnek` unhealthy, logs show `ADNEK_SECRET_KEY must be 32 random bytes, base64` | Use the output of `openssl rand -base64 32` (44 characters ending in `=`). |
| `adnek` unhealthy, logs show `password authentication failed` | `ADNEK_DB_PASSWORD` changed after the databases were created. Set it back, or on a new install delete the service with its volumes and start over. |
| 404 from Traefik, or certificate error | The domain is missing or points to the wrong service/port (service `adnek`, port `8080`), the service was not redeployed after a domain change, or DNS does not point at the server yet. |
| adnek cannot reach Postgres or ClickHouse, or reaches the wrong one | Turn on **Isolated Deployments** and redeploy. |
| No country, region or city; the log shows `geoip: download failed` | The server cannot reach `download.db-ip.com`. adnek runs without locations and retries every hour; fix outbound HTTPS, or set `ADNEK_GEOIP_PATH=` (empty) to turn geo off. |
| All visitors in one location / one visitor | A CDN in front of Dokploy: add its ranges to `ADNEK_TRUSTED_PROXIES` and let Traefik trust its forwarded headers. |
| No data in reports | [Tracking › Troubleshooting](../tracking/README.md#troubleshooting). |

## Notes on the compose file

- It is plain Docker Compose: no service publishes a port, Dokploy adds the routing. It also works behind any other
  reverse proxy that shares a Docker network with the `adnek` service and routes to port 8080.
- adnek downloads the DB-IP City Lite database (CC BY 4.0) into `adnek-data` in the background and refreshes it
  monthly; it starts without waiting for it.
- adnek runs read-only, non-root, without capabilities; data lives in the named volumes `adnek-data`,
  `postgres-data` and `clickhouse-data`. Deleting the service with **Delete volumes** deletes all data.
- Analytics queries run as the read-only ClickHouse user `adnek_reader` with row policies, defined inline under
  `configs:` (needs Docker Compose 2.23.1 or later); adnek refuses to start if the policies are missing
  ([Row policies](../configuration.md#row-policies)).
- ClickHouse writes backups to its default backup path (`/var/lib/clickhouse/backups/`, inside its volume); no extra
  configuration file is needed.

## What is not covered

- Docker Stack (Swarm) mode, Dokploy templates, more than one server.
- High availability: [Kubernetes (Helm)](kubernetes-helm.md).
- Dokploy's own installation: [docs.dokploy.com](https://docs.dokploy.com).

## What has been verified

On 2026-12-12, with an image built from the repository (before 0.0.1 was published) and Docker Desktop
(Compose 2.23):

- `docker compose config` fails with the documented message when `ADNEK_DOMAIN` is missing.
- With the four variables of step 2 in an env file (`ADNEK_DOMAIN=localhost`) and a loopback port added for the
  test, the compose file ran as project `adnek-dokploytest`: all services healthy, GeoIP downloaded, `bootstrap`
  printed the snippet with `https://localhost/adnek.js`, a pageview with an `X-Forwarded-For` header was stored with
  the right country. Torn down with `down -v`.
- The backup and restore commands were run against the same compose stack under its Coolify variant (identical
  services; see [Coolify › What has been verified](coolify.md#what-has-been-verified)).

**Not tested:** a real Dokploy instance (the UI steps follow the Dokploy documentation), Traefik and Let's Encrypt,
Isolated Deployments, the Git source, Volume Backups.
