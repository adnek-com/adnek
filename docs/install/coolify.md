# Coolify

Run adnek as a Docker Compose resource on [Coolify](https://coolify.io) v4. Coolify's proxy (Traefik or Caddy)
terminates TLS and gets the certificates; the stack is adnek (all roles in one process), PostgreSQL and ClickHouse,
from [`deploy/coolify/docker-compose.yml`](../../deploy/coolify/docker-compose.yml). Coolify generates the secrets.

This guide is for the `develop` channel of adnek and Coolify **v4.7** (older v4 releases name some pages
differently). It was run end to end on a real Coolify 4.7.10 server: [What has been verified](#what-has-been-verified).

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

1. Optional but recommended: give adnek its own Docker network. **Servers** › your server › **Destinations** ›
   **+ Add**, name `adnek`. Only adnek's containers and Coolify's proxy join it.
2. In your project, **+ New** › **Public Repository**: `https://github.com/adnek-com/adnek`, branch `develop`, build
   pack **Docker Compose**, base directory `/deploy/coolify`, compose file `/docker-compose.yml`, destination `adnek`.
   Coolify reads the compose file from the repository at every deploy, so fixes to it arrive with the next
   **Redeploy**.

   Alternative: **+ New** › **Docker Compose Empty** and paste
   [`deploy/coolify/docker-compose.yml`](../../deploy/coolify/docker-compose.yml). You then update that copy yourself.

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
| `SERVICE_HEX_64_DB` | 64 hex characters (32 random bytes) | Postgres and ClickHouse password of the `adnek` user |
| `SERVICE_HEX_64_READER` | 64 hex characters | Password of the read-only ClickHouse user `adnek_reader` |
| `SERVICE_REALBASE64_32_SECRET` | base64 of 32 random bytes | `ADNEK_SECRET_KEY` |
| `SERVICE_PASSWORD_64_ADMIN` | 64-character password | Password of the first administrator (step 4) |
| `SERVICE_URL_ADNEK` | `https://` + first domain of `adnek` | `ADNEK_BASE_URL` |

**Copy `SERVICE_REALBASE64_32_SECRET` into your password manager now.** It encrypts 2FA secrets and passkeys;
database backups cannot restore those without it. Never change it, `SERVICE_HEX_64_DB` or `SERVICE_HEX_64_READER`
after the first deploy (the databases keep the old passwords; for the key see
[Rotating the secret key](../configuration.md#rotating-the-secret-key)).

**Before the first deploy**, add `ADNEK_ADMIN_EMAIL` with your email address: adnek then creates the first
administrator itself (step 4). Optional variables (leave empty to keep the default):

| Variable | Default | Notes |
|---|---|---|
| `ADNEK_ADMIN_EMAIL` | empty | Email of the first administrator, created at the first start while no user exists. Its password is `SERVICE_PASSWORD_64_ADMIN`. |
| `ADNEK_ADMIN_ORG` | `Default` | Name of the organization created with that administrator. |
| `ADNEK_VERSION` | `develop` | Image tag `ghcr.io/adnek-com/adnek:<tag>`. `develop` follows the develop branch: **Redeploy** pulls the newest build. For production, pin a release ([release channels](../upgrading-and-backup.md#release-channels)). 0.0.2 predates the read-only ClickHouse user and runs its queries as the `adnek` user. |
| `ADNEK_MEMORY_LIMIT`, `POSTGRES_MEMORY_LIMIT`, `CLICKHOUSE_MEMORY_LIMIT` | `1g`, `512m`, `3g` | Memory limit per container. adnek sizes its Go heap from its limit. |
| `ADNEK_PUBLIC_IPS` | empty | The server's public IPv4/IPv6, comma separated: Settings shows them as the DNS target of tracking hosts and the check verifies them. |
| `ADNEK_SMTP_URL`, `ADNEK_SMTP_PASSWORD`, `ADNEK_MAIL_FROM` | empty | Mail for invitations, password resets, alerts and scheduled reports: `smtp://user@host:587` or `smtps://user@host:465`. |
| `ADNEK_STRICT_HOSTS` | `false` | `true`: 404 for every host name that is neither the admin host nor a configured tracking host. |
| `ADNEK_GEOIP_PATH` | `/data/dbip-city-lite.mmdb` | Set it to an empty value to run without locations (and without the download). |
| `ADNEK_TRUSTED_PROXIES` | private ranges | CIDRs whose `X-Forwarded-For` and `X-Forwarded-Host` adnek trusts. The default (`10.0.0.0/8,172.16.0.0/12,192.168.0.0/16`) covers Coolify's proxy on the Docker networks, but also every other container on a network adnek shares: narrow it, see [Trusted proxies](#trusted-proxies). Add your CDN's ranges if one sits in front of Coolify. |
| `ADNEK_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

Any other `ADNEK_*` setting ([environment reference](../configuration.md#environment-reference)) goes into the
compose file's `environment:` list of `adnek` (**Edit Compose File**).

### Trusted proxies

adnek believes the client address in `X-Forwarded-For` (rate limits, audit log, an agent's allowed networks) and
the host in `X-Forwarded-Host` only from `ADNEK_TRUSTED_PROXIES`. The default trusts all private ranges, so any
container that can reach adnek, not only Coolify's proxy, could forge them. That includes every app on the shared
`coolify` network once **Connect To Predefined Network** is on (needed for an [existing PostgreSQL](#existing-postgresql)).
After the first deploy, narrow it to the stack's own network, which only this stack and the proxy join:

```sh
docker network ls | grep <resource uuid>                      # the network Coolify created for this resource
docker network inspect <network> -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}'
```

Set `ADNEK_TRUSTED_PROXIES` to that subnet (plus your CDN's ranges, if any) and **Redeploy**. With **Connect To
Predefined Network** on, use the proxy's address on that network instead
(`docker inspect coolify-proxy -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}'`), and check it after a
proxy restart: if it changed, every visitor shares one address until you update it.

## 4. Deploy and create the administrator

Click **Deploy**. The first start pulls the images, creates the databases, runs the migrations and starts adnek,
which downloads the GeoIP database in the background; then `adnek`, `postgres` and `clickhouse` report healthy and
the proxy gets the certificate.

With `ADNEK_ADMIN_EMAIL` set, sign in at `https://analytics.example.com` with that email and the value of
`SERVICE_PASSWORD_64_ADMIN` (**Environment Variables**, click the eye icon). Then change the password under your
account (until you do, adnek logs a warning at every start: the generated password stays readable to everyone with
access to the Coolify project), add a second factor, and create your first website under **Settings › Websites & apps**. adnek creates the
administrator only while no user exists; later deploys leave accounts alone.

Without `ADNEK_ADMIN_EMAIL`, adnek logs a one-time setup URL instead (`no user exists yet`, field `setup_url`).
Coolify hides tokens in its log viewer, so the URL shows as `…/setup?token=<REDACTED>` there; read it on the server
(`docker logs <adnek container> 2>&1 | grep setup_url`), or set `ADNEK_ADMIN_EMAIL` and **Redeploy**.

Or, on the server via SSH (the adnek image has no shell, so Coolify's terminal cannot open it):

```sh
a=$(docker ps --filter 'name=^adnek-<resource id>' --format '{{.Names}}')   # adnek-<resource id>-<timestamp>
docker exec "$a" /adnek bootstrap --admin-email you@example.com \
  --org "My Org" --site "My Site" --domain example.org --timezone Europe/Berlin
```

It prints a one-time link (24 h) to set the password, the website's id (`site_id`) and the snippet.

**Verify.** All three components show healthy, `https://analytics.example.com/readyz` answers `{"status":"ok",…}`,
and the `adnek` log shows `clickhouse row policies are active for the read user` (and `first administrator created`
with `ADNEK_ADMIN_EMAIL`).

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

## Existing PostgreSQL

If Coolify already runs a PostgreSQL (16 or newer) that several applications share, one database and one user each,
use [`deploy/coolify/docker-compose.external-postgres.yml`](../../deploy/coolify/docker-compose.external-postgres.yml)
instead: the same stack without the `postgres` service.

1. On that PostgreSQL, as a superuser (e.g. Coolify's **Terminal** of the database, `psql -U postgres`):

   ```sql
   CREATE ROLE adnek LOGIN CREATEROLE PASSWORD '<password>';
   CREATE DATABASE adnek OWNER adnek;
   REVOKE CONNECT, TEMPORARY ON DATABASE adnek FROM PUBLIC;   -- the other applications' users stay out
   ```

   `CREATEROLE` lets adnek's migrations create the roles `adnek_app` and `adnek_system` (no login) for row-level
   security ([Row policies](../configuration.md#row-policies) covers ClickHouse; the Postgres side needs no setup). Do
   not make `adnek` a superuser: superusers skip row-level security, and they can read the other applications'
   databases.
2. Put the adnek resource on the same Destination (Docker network) as the PostgreSQL and turn on **Connect To
   Predefined Network** (**Advanced**): Coolify otherwise keeps a Docker Compose resource on a network of its own.
   adnek then reaches the database by its container name, the resource id of the database in Coolify.
3. Create the resource as in [step 1](#1-create-the-resource) with the compose file
   `/docker-compose.external-postgres.yml`, and set `ADNEK_POSTGRES_URL` before the first deploy:
   `postgres://adnek:<password>@<database resource id>:5432/adnek?sslmode=disable`. `SERVICE_HEX_64_DB` is then
   only the ClickHouse password, and backups of PostgreSQL are those of the shared database (its **Backups** tab).

**Moving an existing install** onto the shared PostgreSQL, with the names from [Backups](#backups):

```sh
docker stop "$a"                                   # nothing may write while the data moves
docker exec "$pg" pg_dump -U adnek -d adnek -Fc > adnek-pg.dump
# on the shared PostgreSQL, as a superuser: the role and database from step 1 with the old password, plus
#   CREATE ROLE adnek_app NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
#   CREATE ROLE adnek_system NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
#   GRANT adnek_app, adnek_system TO adnek;
docker exec -i <shared postgres container> pg_restore -U postgres -d adnek --exit-on-error < adnek-pg.dump
```

The restore runs as the superuser so the objects keep their owners (`adnek`, and `adnek_system` for the lookup
functions). Then switch the resource's compose file to `/docker-compose.external-postgres.yml`, set
`ADNEK_POSTGRES_URL`, move the resource to the database's Destination with **Connect To Predefined Network** on, and **Redeploy**. The old `postgres-data`
volume stays until you delete it.

## Updates

Read the release notes in the [CHANGELOG](../../CHANGELOG.md) (before 1.0 any release may break things) and take a
[backup](#backups). On the `develop` channel, **Redeploy** pulls the newest build and the newest compose file; with a
pinned release, set `ADNEK_VERSION` to the new version first. adnek runs the database migrations
when it starts and reports healthy only when they are done; the health check allows 10 minutes for a long migration,
so do not restart it in between. If the release notes mention changes to the compose file, update it via
**Edit Compose File** first. Migrations are forward-only: going back means restoring the backup.

## Backups

Coolify can schedule backups of the `postgres` component itself (its **Backups** tab, optionally to S3), but not of
ClickHouse, which holds all events. The commands below back up both; run them on the server via SSH or from cron.
Coolify 4.7 names the containers `<component>-<resource id>-<deploy timestamp>`; the resource id is the random string
in the resource's URL. The first lines look the current names up:

```sh
id=<resource id>
pg=$(docker ps --filter "name=^postgres-$id" --format '{{.Names}}')
ch=$(docker ps --filter "name=^clickhouse-$id" --format '{{.Names}}')
d=$(date +%F)
docker exec "$pg" pg_dump -U adnek -d adnek -Fc > adnek-pg-$d.dump
docker exec "$ch" sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --query \"BACKUP DATABASE adnek TO File('adnek-ch-$d.zip')\""
docker cp "$ch:/var/lib/clickhouse/backups/adnek-ch-$d.zip" .
docker exec "$ch" rm "/var/lib/clickhouse/backups/adnek-ch-$d.zip"
```

Copy the files off the server, and keep `SERVICE_REALBASE64_32_SECRET` separately.

Restore (with the same `id`, `pg` and `ch`):

```sh
a=$(docker ps --filter "name=^adnek-$id" --format '{{.Names}}')
docker stop "$a"                     # nothing may write while the databases are replaced
docker cp adnek-ch-2026-12-10.zip "$ch:/var/lib/clickhouse/backups/"
docker exec "$ch" chown clickhouse:clickhouse /var/lib/clickhouse/backups/adnek-ch-2026-12-10.zip
docker exec "$ch" sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --multiquery --query \"DROP DATABASE IF EXISTS adnek SYNC; RESTORE DATABASE adnek FROM File('adnek-ch-2026-12-10.zip')\""
docker exec "$pg" dropdb -U adnek --force adnek
docker exec "$pg" createdb -U adnek adnek
docker exec -i "$pg" pg_restore -U adnek -d adnek --no-owner < adnek-pg-2026-12-10.dump
```

Then start adnek again (`docker start "$a"`, or **Restart** in Coolify). Test a restore now and then; more on backups (S3, incremental):
[Upgrading and backup](../upgrading-and-backup.md#backups-and-restore).

## Logs and metrics

The **Logs** page shows each component's output (adnek logs JSON lines). The Prometheus endpoint `/metrics` is on
port 9090 inside the Docker network and is not routed by the proxy; never add a public domain for it. A quick look
from the server: `docker exec "$pg" wget -qO- http://adnek:9090/metrics | grep adnek_collector_events_total`.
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
- Analytics queries run as the read-only ClickHouse user `adnek_reader`, whose row policies keep organizations apart
  in the database itself ([Row policies](../configuration.md#row-policies)). Coolify writes its definition from the
  compose file's `content` block; adnek refuses to start without it (`ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES`).
- Memory limits per container are set (see the variables in step 3); the server needs their sum plus about 1 GB for
  Coolify.

## What is not covered

- Coolify's one-click service catalog: the compose file carries the template header, but adnek is not listed there.
- High availability or more than one server: [Kubernetes (Helm)](kubernetes-helm.md).
- Coolify's own installation and server setup: [coolify.io/docs](https://coolify.io/docs).

## What has been verified

On 2026-12-15, on a real **Coolify 4.7.10** server (Docker 29.8, Traefik proxy), through Coolify's API:

- A Destination `adnek` (own Docker network), a project, and the Git-based resource (branch `develop`, base directory
  `/deploy/coolify`) with the domain `https://<host>:8080` on the `adnek` service.
- First deploy: all three containers healthy, Let's Encrypt certificate issued, `/readyz` ok, security headers
  (HSTS, CSP, `nosniff`) present, `/adnek.js` served, a pageview accepted (202), HTTP redirected to HTTPS, `/metrics`
  not reachable from outside.
- Coolify generated every `SERVICE_*` variable, including `SERVICE_HEX_64_READER` and `SERVICE_PASSWORD_64_ADMIN` on
  a later deploy. With `ADNEK_ADMIN_EMAIL` set, adnek logged `first administrator created` and
  `clickhouse row policies are active for the read user`; `/readyz` checked the read user too. adnek read its 1 GB
  memory limit and sized its heap from it.
- Found and fixed on the way: the setup URL's token is hidden by Coolify's log viewer (hence `ADNEK_ADMIN_EMAIL`), the
  container names carry a deploy timestamp (hence the `docker ps --filter` lookups), and `ADNEK_VERSION` was not
  offered as a variable.

On 2026-12-16, on **Coolify 4.7.11**: an existing install moved onto a shared PostgreSQL 17 with the steps in
[Existing PostgreSQL](#existing-postgresql) (`adnek` without superuser, `CREATEROLE`): row counts equal after the
restore, owners kept, `/readyz` ok with `postgres` checked, row policies active.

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

**Not tested yet:** tracking hosts as extra Coolify domains, the **Docker Compose Empty** (pasted) variant, the
backup and restore commands on Coolify (they were run on plain Docker), and the clicks in Coolify's web UI (the
resource was created through its API; the pages named in this guide are those of Coolify 4.7).
