# Docker Compose on a VPS

One server runs the whole stack: adnek (all roles in one process, embedded queue), PostgreSQL, ClickHouse and Caddy
with automatic HTTPS. This is the simplest production setup and fits up to roughly 50M events per month
([sizing](README.md#sizing)). It works on any VPS or dedicated server (Hetzner, DigitalOcean, OVH, Scaleway, a
machine in your rack). To try adnek on your laptop first, see [Getting started](../getting-started.md).

The commands below are written for **Ubuntu 24.04 LTS** and **Debian 12** and adnek **0.0.2**
(`ghcr.io/adnek-com/adnek:0.0.2`). [What has been verified](#what-has-been-verified) lists what was run end to end
and what is documented only.

> **Names used in this guide:** admin host `analytics.example.com` (UI, API, MCP; you sign in here), website
> `www.example.org`, its first-party tracking host `analytics.example.org`. Replace them with your own.

## Before you start

**A server.** 64-bit Linux (`amd64` or `arm64`), SSD storage, a public IPv4 address (IPv6 optional). CPU, RAM and
disk by traffic (tier S, up to ~50M events/month on one server): [Sizing](README.md#sizing). ClickHouse is the main
consumer of RAM and disk. More, or high availability: [k3s](k3s.md) or [Kubernetes (Helm)](kubernetes-helm.md).

**Host names.** adnek uses two kinds of host names, both pointing at the same server:

- the **admin host** (`ADNEK_DOMAIN`, e.g. `analytics.example.com`): the web UI, the REST API and the MCP endpoint. You
  sign in here. Tracking from this host works too.
- optional **tracking hosts**, one per website, on the website's own domain (e.g. `analytics.example.org` for
  `www.example.org`). A tracking host serves only the tracker script and the collector (`/adnek.js`, `/api/event`
  and the other collector paths) and answers 404 for everything else. Because the requests stay on the website's own
  domain, they count as first-party for the browser, and content blockers that block known analytics domains do
  not match them. Caddy gets a certificate for each tracking host automatically once you add it in Settings. You
  can add tracking hosts at any time; see [Multi-domain tracking](../tracking/multi-domain.md).

**Email (optional).** An SMTP account for invitations, password resets, alerts and scheduled reports. Without it,
everything else works; you set passwords through one-time links that adnek prints.

## Files

Files in [`deploy/compose`](../../deploy/compose):

| File | Purpose |
|---|---|
| `docker-compose.yml` | adnek (all roles, embedded NATS), Postgres 17, ClickHouse 25.8, healthchecks |
| `docker-compose.prod.yml` | Override: Caddy (ports 80/443, Let's Encrypt), adnek not published, trusted proxy network, GeoIP download, ClickHouse backup disk, required secrets |
| `Caddyfile` | `{$ADNEK_DOMAIN} { reverse_proxy adnek:8080 }` with compression, plus on-demand TLS for the websites' tracking domains ([multi-domain tracking](../tracking/multi-domain.md)) |
| `clickhouse-backup.xml` | `backups` disk for `BACKUP`/`RESTORE` |
| `clickhouse-reader.xml` | Read-only ClickHouse user `adnek_reader` with its [row policies](../configuration.md#row-policies), for the analytics queries (not in 0.0.1) |
| `prod.env.example` | Template for `.env` |

## Production setup

Requirements: a Linux VM with Docker Engine 24+ and the compose plugin 2.20+, a DNS `A`/`AAAA` record for the
admin host name pointing at it, ports 80 and 443 open (80 is needed for the ACME HTTP challenge and redirects).
Steps 1–3 prepare a fresh server; skip what you already have.

### 1. Install Docker

Log in as a user with `sudo` and install Docker Engine with the compose plugin from Docker's own repository
(the distribution packages are often too old). Docker's convenience script does this for Ubuntu and Debian:

```sh
sudo apt-get update && sudo apt-get -y upgrade
curl -fsSL https://get.docker.com -o get-docker.sh
less get-docker.sh                   # read it before running it
sudo sh get-docker.sh
docker --version && docker compose version   # Docker 24+ and Compose 2.20+
```

If you prefer the manual way, follow Docker's install guide for
[Ubuntu](https://docs.docker.com/engine/install/ubuntu/) or [Debian](https://docs.docker.com/engine/install/debian/).
The commands below use `sudo docker`; to drop the `sudo`, add your user to the `docker` group
(`sudo usermod -aG docker $USER`, then log in again; that group is equivalent to root).

### 2. Firewall

Allow SSH, HTTP and HTTPS, nothing else:

```sh
sudo apt-get install -y ufw
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow OpenSSH               # port 22; allow your custom SSH port instead if you changed it
sudo ufw allow 80/tcp                # ACME HTTP challenge, redirect to HTTPS
sudo ufw allow 443/tcp
sudo ufw allow 443/udp               # HTTP/3
sudo ufw enable
sudo ufw status verbose
```

Ports that Docker publishes bypass ufw (Docker writes its own iptables rules). In this stack only Caddy publishes
ports (80 and 443); adnek, Postgres and ClickHouse publish none, and `/metrics` on port 9090 stays on the internal
Docker network. Keep it that way: do not add `ports:` to the other services. If your provider has a cloud firewall
(Hetzner, DigitalOcean), open the same ports there.

### 3. DNS

At your DNS provider, point the admin host at the server (use the server's addresses):

```
analytics.example.com.      A     203.0.113.10
analytics.example.com.      AAAA  2001:db8::10      ; only if the server has IPv6
```

Tracking hosts get the same records later, when you add them (step 8). Check that the record resolves before you
start the stack (`dig +short analytics.example.com`), otherwise the first certificate request fails and Caddy retries
with a delay.

### 4. Get the compose files

Either download the files of the release:

```sh
sudo mkdir -p /opt/adnek && sudo chown $USER /opt/adnek && cd /opt/adnek
base=https://raw.githubusercontent.com/adnek-com/adnek/v0.0.2/deploy/compose
for f in docker-compose.yml docker-compose.prod.yml Caddyfile clickhouse-backup.xml clickhouse-reader.xml prod.env.example; do
  curl -fsSLO "$base/$f"
done
```

or clone the tagged release (also gives you the docs and the examples):

```sh
git clone --depth 1 --branch v0.0.2 https://github.com/adnek-com/adnek.git /opt/adnek-src
cd /opt/adnek-src/deploy/compose
```

Run every following command in that directory. The project name is `adnek` (set in `docker-compose.yml`), so
containers and volumes are called `adnek-…` wherever the files live.

### 5. Secrets and `.env`

```sh
cp prod.env.example .env && chmod 600 .env
sed -i "s|^ADNEK_DB_PASSWORD=.*|ADNEK_DB_PASSWORD=$(openssl rand -hex 32)|" .env
sed -i "s|^ADNEK_DB_READER_PASSWORD=.*|ADNEK_DB_READER_PASSWORD=$(openssl rand -hex 32)|" .env
sed -i "s|^ADNEK_SECRET_KEY=.*|ADNEK_SECRET_KEY=$(openssl rand -base64 32)|" .env
sed -i "s|^ADNEK_DOMAIN=.*|ADNEK_DOMAIN=analytics.example.com|" .env      # your admin host
grep ADNEK_VERSION .env                                              # 0.0.2
nano .env                            # optional: ADNEK_PUBLIC_IPS, SMTP (see the table below)
```

Copy `ADNEK_SECRET_KEY` into your password manager now. It encrypts 2FA secrets and passkeys; database backups
cannot restore those without it. `ADNEK_PUBLIC_IPS` (the server's public IPv4 and IPv6, comma separated) lets Settings
show the DNS target and check tracking hosts. All variables: [Environment and secrets](#environment-and-secrets).

### 6. Start

```sh
alias dc='sudo docker compose -f docker-compose.yml -f docker-compose.prod.yml'
dc config -q                         # validates the files and that every required variable is set
dc up -d --wait                      # pulls ghcr.io/adnek-com/adnek:$ADNEK_VERSION, waits until healthy
dc ps
curl -fsS https://analytics.example.com/readyz
```

Put the `alias` line into `~/.bashrc` so `dc` works in new shells; the rest of this guide uses it. The first start
downloads the images, creates the databases, runs the migrations and starts adnek, which then downloads the GeoIP
database (DB-IP City Lite) in the background. Caddy requests the certificate for the admin host on the first HTTPS
request; that takes a few seconds.

### 7. Create the first administrator

```sh
dc exec adnek /adnek bootstrap --admin-email you@example.com --org "My Org" --site "My Site" --domain example.org --timezone Europe/Berlin
```

`bootstrap` creates the first administrator, the organization and the website, and prints a one-time link (valid
24 h) to set the admin password, the website's id (`site_id`) and the snippet with `https://$ADNEK_DOMAIN/adnek.js`. Add `--with-token` for
an admin API token (shown once). Until a user exists, adnek also logs a setup URL at start (`dc logs adnek`, level INFO: needs
`ADNEK_LOG_LEVEL` `info` or lower). The link is single use, a new one is logged at every start, and all of them stop
working once any user exists; claim the instance promptly if your logs leave the host.

Open the link, set your password and sign in at `https://analytics.example.com`. Under **Settings › Sign-in &
security** you can add a passkey or an authenticator app.

Without a shell: put `ADNEK_ADMIN_EMAIL`, `ADNEK_ADMIN_PASSWORD` and optionally `ADNEK_ADMIN_ORG` into `.env` before
the first start. adnek then creates that administrator while no user exists. Sign in, change the password, remove it
from `.env`, and add the first website under **Settings › Websites & apps**.

### Verify

```sh
dc ps                                                        # every service healthy
curl -fsS https://analytics.example.com/readyz               # {"status":"ok",…}
curl -sI https://analytics.example.com/adnek.js | head -1    # HTTP/2 200
dc logs adnek | grep 'row policies'
```

From 0.0.2 on, the last command shows `clickhouse row policies are active for the read user`.

### 8. Add the snippet (and a tracking host)

Put the snippet that `bootstrap` printed into the `<head>` of every page of your website:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

Open the website, then **Realtime** in adnek: the visit shows up within seconds. Frameworks, events, consent and
CSP: [Tracking](../tracking/README.md). More websites: **Add website…** in the switcher, then use that website's snippet.

To serve the tracker from the website's own domain instead: in **Settings › Tracking & snippets ›
Tracking domain** enter e.g. `analytics.example.org`, create the `A`/`AAAA` records the pane shows, click
**Check** (Caddy gets the certificate on that first request), then replace the snippet with the one in the pane.
Details: [Multi-domain tracking](../tracking/multi-domain.md).

### What the production override does

- **Only Caddy is reachable from outside.** `ports: !reset []` removes adnek's loopback port; Postgres and
  ClickHouse never publish ports. `/metrics` (`:9090`) stays on the internal network.
- **Client IPs are correct.** Caddy replaces `X-Forwarded-For` with the visitor address; adnek trusts that header
  only from the compose network (`ADNEK_TRUSTED_PROXIES` = `ADNEK_SUBNET`, default `172.30.53.0/24`). Change
  `ADNEK_SUBNET` if it collides with another Docker network (`docker network ls`). If a CDN or a first-party proxy
  sits in front of Caddy, set `ADNEK_TRUSTED_PROXIES=<subnet>,<proxy CIDRs>` and uncomment `trusted_proxies` in the
  Caddyfile, see [first-party serving](../tracking/first-party.md).
- **TLS.** Caddy obtains and renews certificates automatically and stores them in the `caddy-data` volume (keep it:
  Let's Encrypt rate-limits re-issuing). HTTP/3 is enabled on 443/udp. adnek sends HSTS (`max-age=31536000`,
  no `includeSubDomains`, no preload) because `ADNEK_BASE_URL` is `https://…`. For certificate expiry notices,
  uncomment `email` in the `Caddyfile`.
- **Tracking domains.** Websites can send their data to a subdomain of their own domain (`analytics.example.org`)
  instead of `ADNEK_DOMAIN`: Caddy's catch-all `https://` block gets a certificate for such a host on demand, after
  adnek confirms it on the internal endpoint `http://adnek:9090/internal/tls-allowed`. Host names that are not
  configured get no certificate. Set `ADNEK_PUBLIC_IPS` so Settings shows the DNS target. Step by step:
  [multi-domain tracking](../tracking/multi-domain.md).
- Containers restart `unless-stopped`; adnek runs read-only, non-root, with all capabilities dropped.

### Environment and secrets

| Variable | Required | Notes |
|---|---|---|
| `ADNEK_DOMAIN` | yes | Public host name. `ADNEK_BASE_URL` becomes `https://$ADNEK_DOMAIN` (snippets, passkeys, HSTS). |
| `ADNEK_VERSION` | yes | Image tag, e.g. `0.0.2`. Pin it so upgrades are explicit. Before 1.0 only exact versions are published (`0.0.2`); from 1.0 also `1.2` and `1`. `latest` is the rolling `main` build, not a release: never use it in production ([deploy/README.md › Versioning](../../deploy/README.md#versioning)). `dc build adnek` builds the image from your checkout under this tag instead. |
| `ADNEK_DB_PASSWORD` | yes | Postgres and ClickHouse password. Hex only (it is embedded in connection URLs); 32 random bytes. Changing it later needs `ALTER USER` in both databases. |
| `ADNEK_DB_READER_PASSWORD` | yes | Password of the read-only ClickHouse user `adnek_reader` that runs the analytics queries ([Read-only ClickHouse user](../configuration.md#read-only-clickhouse-user)); hex only. Its own value, so a leaked read URL gives no write access. Required by `docker-compose.prod.yml`; an install from before adds it to `.env` with the `sed` line below and runs `dc up -d` (ClickHouse and adnek pick it up). |
| `ADNEK_SECRET_KEY` | yes | 32 random bytes, base64. Seals TOTP secrets, passkey state, SSO secrets and notification channel URLs, and keys user-id pseudonyms and visit links ([what is off without it](../configuration.md#without-a-secret-key)). Back it up separately from the database backups; losing it invalidates enrolled 2FA. To rotate it, do not replace the value; see [Rotating the secret key](../configuration.md#rotating-the-secret-key). `ADNEK_SECRET_KEY_FILE` reads it from a file instead. |
| `ADNEK_PUBLIC_IPS` | for tracking hosts | Public IPv4/IPv6 address(es) of the server, comma separated. Settings shows them as the DNS target of each tracking host, and the check verifies them. |
| `ADNEK_STRICT_HOSTS` | no | `true`: 404 for every host name that is neither the admin host nor a configured tracking host. |
| `ADNEK_ADMIN_HOSTS` | no | Extra host names that serve the UI and API besides `ADNEK_DOMAIN`. |
| `ADNEK_ADMIN_EMAIL`, `ADNEK_ADMIN_PASSWORD`, `ADNEK_ADMIN_ORG` | no | First administrator without a shell ([step 7](#7-create-the-first-administrator)). |
| `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES` | no | `true` in the production override: adnek refuses to start without the read user's [row policies](../configuration.md#row-policies). |
| `ADNEK_SMTP_URL`, `ADNEK_SMTP_PASSWORD`, `ADNEK_MAIL_FROM` | for email alerts and reports | Mail for invitations, password resets, **alert emails and scheduled reports**: `smtp://user@host:587` (STARTTLS) or `smtps://user@host:465`. `ADNEK_MAIL_FROM` is required with `ADNEK_SMTP_URL`. Without SMTP, alert and report emails fail with "email is not configured" in the delivery log; Slack, Teams and webhook channels still work. |
| `ADNEK_GEOIP_PATH` | no | Default `/data/dbip-city-lite.mmdb` (downloaded by adnek in the background, see [GeoIP](../configuration.md#geoip-db-ip-lite)). Set it empty to disable geo. |
| `ADNEK_SUBNET`, `ADNEK_TRUSTED_PROXIES` | no | Compose network (default `172.30.53.0/24`) and the CIDRs whose `X-Forwarded-For` adnek trusts (default: that network). |
| `ADNEK_LOG_LEVEL` | no | `debug`, `info` (default), `warn`, `error`. |

All other settings are listed in the [environment reference](../configuration.md#environment-reference); add them under
`services.adnek.environment` in your own override file rather than editing the shipped ones.

`.env` holds secrets: `chmod 600`, never commit it. With Docker secrets or a vault, mount files and use
`ADNEK_SECRET_KEY_FILE`, `ADNEK_SMTP_PASSWORD_FILE`, `ADNEK_ADMIN_PASSWORD_FILE`.

## Updates

Read the release notes in the [CHANGELOG](../../CHANGELOG.md) (before 1.0 any release may contain breaking
changes), take a [backup](#backups), then:

```sh
sed -i 's/^ADNEK_VERSION=.*/ADNEK_VERSION=0.0.2/' .env    # the new version
dc pull adnek
dc run --rm adnek migrate            # migrations in the foreground; the running version keeps serving meanwhile
dc up -d --wait
dc logs --since 5m adnek | grep -i -E 'migrat|error'
```

If you downloaded the compose files (step 4), download them again from the new tag first and compare them with your
copies (`diff`), keeping your `.env`. Migrations are forward-only: to go back to the old version, restore the backup
taken before the upgrade. Details: [Upgrading and backup › Upgrades](../upgrading-and-backup.md#upgrades).

Update the base images (Postgres, ClickHouse, Caddy) and the OS from time to time: `dc pull && dc up -d --wait`
and `sudo apt-get update && sudo apt-get -y upgrade`. Postgres and ClickHouse stay on their major versions
(17 and 25.8) until a release of adnek changes them.

## Backups

Three things to back up: the Postgres database (accounts, websites and apps, settings), the ClickHouse database (all events)
and `.env` (above all `ADNEK_SECRET_KEY`). A daily script, saved as `/opt/adnek/adnek-backup.sh` next to the
compose files:

```sh
#!/bin/sh
# Daily adnek backup: Postgres dump + ClickHouse archive into ./backups, 14 days kept.
set -eu
cd "$(dirname "$0")"
dc="docker compose -f docker-compose.yml -f docker-compose.prod.yml"
d=$(date +%F)
mkdir -p backups
$dc exec -T postgres pg_dump -U adnek -d adnek -Fc > "backups/adnek-pg-$d.dump"
$dc exec -T clickhouse sh -c "clickhouse-client --user adnek --password \"\$CLICKHOUSE_PASSWORD\" --query \"BACKUP DATABASE adnek TO Disk('backups', 'adnek-ch-$d.zip')\"" > /dev/null
$dc cp "clickhouse:/var/lib/clickhouse/backups/adnek-ch-$d.zip" backups/
$dc exec -T clickhouse rm "/var/lib/clickhouse/backups/adnek-ch-$d.zip"
find backups -name 'adnek-*' -mtime +14 -delete
```

```sh
chmod 700 adnek-backup.sh
echo "15 3 * * * root /opt/adnek/adnek-backup.sh" | sudo tee /etc/cron.d/adnek-backup
```

Copy `backups/` off the server (object storage, another machine: `rclone`, `restic`, `rsync`), and keep a copy of
`.env` in a separate place. The restore commands and S3 / incremental ClickHouse backups are in
[Upgrading and backup › Backups and restore](../upgrading-and-backup.md#backups-and-restore).

**Restore drill.** Once a month, restore the latest backup into a throwaway copy of the stack on another machine
(or with another project name, `docker compose -p adnek-restoretest …`, and without the Caddy ports), then compare
`SELECT count() FROM adnek.events` and the list of websites and apps with production.

**Volume snapshots.** Provider snapshots of the whole server (Hetzner, DigitalOcean) are a useful extra, but a
snapshot of running databases is only crash-consistent. Keep the dumps above as the primary backup.

## Logs and metrics

```sh
dc ps                                # state and health of every container
dc logs -f --tail 100 adnek          # JSON lines; ADNEK_LOG_LEVEL=debug for more
dc logs caddy | grep -i -E 'error|certificate'
dc exec caddy wget -qO- http://adnek:9090/metrics | grep adnek_collector_events_total
sudo docker stats --no-stream        # CPU and memory per container
df -h /var/lib/docker                # disk
```

Container logs use Docker's default `json-file` driver without rotation. Limit them in `/etc/docker/daemon.json`
(`{"log-driver": "local", "log-opts": {"max-size": "20m", "max-file": "5"}}`, then `sudo systemctl restart docker`;
applies to containers created afterwards, so run `dc up -d --force-recreate`). To scrape `/metrics` with Prometheus,
run it in the same compose network or add an internal-only service; never publish port 9090. What to alert on:
[Operations › Monitoring](../operations.md#monitoring).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `dc config` fails with `required variable ADNEK_… is missing a value` | `.env` is missing that value, or you are not in the directory with `.env`. |
| `dc up` fails with `unable to prepare context: path "…" not found` | The image `ghcr.io/adnek-com/adnek:$ADNEK_VERSION` could not be pulled (typo in `ADNEK_VERSION`, no network, or a version that does not exist), so Compose tried to build it from source. Check `ADNEK_VERSION` and `dc pull adnek`. |
| Browser shows a certificate error, `dc logs caddy` shows errors obtaining the certificate | DNS does not point at the server yet, or ports 80/443 are blocked (ufw, cloud firewall). Fix it; Caddy retries on its own. Too many failed attempts hit Let's Encrypt rate limits for an hour. |
| `dc up --wait` ends with `adnek … unhealthy` or keeps waiting | `dc logs adnek`. Common: `ADNEK_SECRET_KEY must be 32 random bytes, base64` (regenerate it with `openssl rand -base64 32`, only on a new install); database password changed after the first start (the databases keep the old one); ClickHouse still initialising on a slow disk (wait). |
| No country, region or city; the log shows `geoip: download failed` | The server cannot reach `download.db-ip.com`. adnek runs without locations and retries every hour; fix outbound HTTPS, or set `ADNEK_GEOIP_PATH=` (empty) in `.env` to turn geo off. |
| `Pool overlaps with other one on this address space` | `ADNEK_SUBNET` collides with another Docker network. Pick a free one in `.env`, e.g. `ADNEK_SUBNET=172.31.53.0/24`. |
| All visitors have the same location or count as one visitor | A proxy or CDN in front of Caddy: add its addresses to `ADNEK_TRUSTED_PROXIES` and to `trusted_proxies` in the `Caddyfile` ([first-party serving](../tracking/first-party.md)). |
| No data in reports | Check the snippet's `data-site` and host, the browser's network tab (`/api/event` should answer `202`), and [Tracking › Troubleshooting](../tracking/README.md#troubleshooting). |
| Tracking host check fails on "HTTPS certificate" | DNS of the tracking host does not point at the server yet, or the host is not saved in Settings (Caddy only gets certificates for configured hosts). |
| Lost the one-time setup link, or forgot the password without SMTP | `dc exec adnek /adnek user reset-password --email you@example.com` prints a new one-time link. |

## Portainer

Portainer stacks run the same compose files, but the stack mounts the `Caddyfile` and `clickhouse-backup.xml` from
relative paths, which a Portainer stack does not provide unless the files exist on the host. Copy the five files to
the server (step 4) and deploy them there with `docker compose`, or use the proxy-less
[Dokploy compose file](../../deploy/dokploy/docker-compose.yml) behind the reverse proxy you already run.
Neither variant has been tested with Portainer.

## Uninstall

```sh
dc down                              # stops and removes the containers; data volumes stay
dc down -v                           # also deletes all data: Postgres, ClickHouse, certificates
sudo docker image prune -a           # removes unused images
```

`dc down -v` cannot be undone; take a backup first if you might need the data. Then remove the DNS records and
the compose directory.

## What is not covered

- High availability, more than one server, more than ~50M events/month: [k3s](k3s.md) or
  [Kubernetes (Helm)](kubernetes-helm.md).
- An existing reverse proxy (nginx, Traefik) instead of Caddy: run `docker-compose.yml` alone (adnek on
  `127.0.0.1:8080`), proxy to it with TLS and set `ADNEK_BASE_URL` and `ADNEK_TRUSTED_PROXIES`; on-demand
  certificates for tracking hosts are then up to your proxy.
- Hardening the server itself (SSH keys only, unattended upgrades, fail2ban): follow your provider's guide.
- Managed PostgreSQL or ClickHouse: possible via `ADNEK_POSTGRES_URL` / `ADNEK_CLICKHOUSE_URL` in an override file,
  not covered here (a managed ClickHouse over TLS: [ClickHouse on a hardened cluster](kubernetes-helm.md#clickhouse-on-a-hardened-cluster)).

## What has been verified

Tested on 2026-12-12 with an image built from the repository (before 0.0.1 was published), on Docker Desktop
(Compose 2.23) as an isolated project (`docker compose -p adnek-vpstest -f docker-compose.yml -f docker-compose.prod.yml`,
`ADNEK_DOMAIN=localhost` so Caddy used its internal CA, Caddy on ports 18580/18543, subnet `10.99.54.0/24`), torn
down with `down -v` afterwards:

- Steps 5–7 as written: `.env` from `prod.env.example` with the `sed` lines, `config -q`, `up -d --wait` healthy in
  25 s (incl. GeoIP download), `bootstrap --with-token` printed the setup link and the snippet with
  `https://$ADNEK_DOMAIN/adnek.js`. `http://` redirected to `https://` (308), `/readyz` via Caddy ok, HSTS present,
  only Caddy published ports.
- The on-demand TLS check endpoint answered 200 for the admin host and a configured tracking host, 404 for an
  unknown host name (asked from the Caddy container).
- Update flow with a second image tag: `sed` on `ADNEK_VERSION`, `run --rm adnek migrate`, `up -d --wait`: the new
  tag running and healthy, no errors in the log. (`dc pull` was not run: the tags existed only locally.)
- The backup script above produced a Postgres dump and a ClickHouse archive in `backups/`.
- An image tag that cannot be pulled makes `up` fall back to building and fail with `unable to prepare context`
  (troubleshooting table).

Earlier run (2026-12-10, same method, project `adnek-prodtest`):

- `docker compose … config -q` passes; missing `ADNEK_DOMAIN`, `ADNEK_DB_PASSWORD` or `ADNEK_SECRET_KEY` fail with a message.
- `up -d --wait` brought all services to healthy in 38 s (first run, incl. the GeoIP download
  `dbip-city-lite-2026-12`). adnek published no port; `http://` redirected to `https://` (308); `/readyz` via Caddy
  reported `clickhouse`, `nats`, `postgres` ok; every response carried the [security headers](../operations.md#security-headers), including
  HSTS.
- `bootstrap --admin-email … --with-token` created admin, org, website and token; the demo website e2e test
  ([examples/website](../../examples/website)) passed against it.
- In a real browser (Chromium via Playwright) the UI had **0 CSP violations** on login, Overview (with an ECharts
  tooltip), the Pages report, Realtime (SSE, 7 s of updates), Settings › Privacy and › Appearance, and the command
  palette dialog. With `style-src 'self'` instead, the same walk produced 5 `style-src-attr` violations (ECharts
  tooltip) and 1 `style-src-elem` violation (Radix dialog scroll lock), which is why `'unsafe-inline'` stays for styles.
  The external `/theme-init.js` sets the `dark` class before the app bundle runs.
- Backups and restores with the commands in [Upgrading and backup](../upgrading-and-backup.md#backups-and-restore): `pg_dump` (84 KB) and `BACKUP DATABASE … TO Disk` (16 KB zip)
  were copied off, a goal created afterwards was gone after the Postgres restore, ClickHouse had the same 12 events
  after `DROP DATABASE` + `RESTORE`, and adnek came back ready with the restored token accepted.

**Documented only, not run:** steps 1–4 on a real Ubuntu 24.04 / Debian 12 server (Docker install script, ufw,
DNS, downloading the files from the `v0.0.2` tag), pulling the published `0.0.2` image, Let's Encrypt certificates for real
host names (admin and tracking hosts), the cron entry, log rotation, Portainer.

## Next steps

- [Configuration](../configuration.md): abuse limits, key rotation, GeoIP, every `ADNEK_*` variable.
- [Upgrading and backup](../upgrading-and-backup.md): daily backups, tested restores, upgrades.
- [Operations](../operations.md): monitoring, alerts, security checklist.
