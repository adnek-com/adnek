# Configuration

adnek reads its configuration from `ADNEK_*` environment variables. It never writes configuration files.

Where you set them:

| Install | Where |
|---|---|
| Docker Compose | `deploy/compose/.env` ([compose guide](install/docker-compose-vps.md#environment-and-secrets)) |
| Coolify, Dokploy | The resource's environment variables; other settings go into the compose file's `environment:` list |
| Helm | `config` (plain values, rendered into a ConfigMap) and `secrets` (credentials) in your values ([`values.yaml`](../deploy/helm/adnek/values.yaml)) |

[`.env.example`](../.env.example) is a commented template of every variable.

**Contents:** [Environment reference](#environment-reference) · [Abuse limits](#abuse-limits) · [Memory](#memory) ·
[Read-only ClickHouse user](#read-only-clickhouse-user) · [Row policies](#row-policies) ·
[Without a secret key](#without-a-secret-key) · [Rotating the secret key](#rotating-the-secret-key) ·
[GeoIP](#geoip-db-ip-lite)

## Environment reference

Every variable the server reads, grouped by topic. The source is
[`internal/config/config.go`](../internal/config/config.go).

- Durations use Go syntax (`30s`, `5m`). Lists are comma separated. An empty value means unset.
- A `*_FILE` variable reads the value from a mounted file (Docker or Kubernetes secrets). It never overrides a value
  you set directly.
- adnek checks the configuration at start and refuses to start with a message that names the variable.

### Server

| Variable | Default | Description |
|---|---|---|
| `ADNEK_ROLES` | `all` | Roles of this process: `all`, or a comma list of `collector`, `worker`, `api`, `mcp`, `web`. |
| `ADNEK_BASE_URL` | `http://localhost:8080` | Required in production. Public URL without a trailing slash. Used for snippets, links in emails, passkey defaults, HSTS (with `https`) and the OAuth issuer. OAuth for MCP clients runs only when it is `https` or loopback `http`. |
| `ADNEK_HTTP_ADDR` | `:8080` | Listen address of the public port: tracker, UI, REST, MCP, OAuth, health. |
| `ADNEK_METRICS_ADDR` | `127.0.0.1:9090` | Internal port without authentication: Prometheus `/metrics`, Caddy's on-demand TLS check `/internal/tls-allowed` and, for loopback callers only, `/internal/dead-letters` (`adnek dead-letters` with embedded NATS). Never publish it. The compose files and the Helm chart set `:9090` so Prometheus or Caddy can reach it. Empty turns it off. |
| `ADNEK_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `ADNEK_LOG_FORMAT` | `json` | `json` (one object per line) or `text`. |
| `ADNEK_MIGRATE_ON_START` | `true` | Run the Postgres and ClickHouse migrations at start. The Helm chart sets `false` and runs them in a Job. |
| `ADNEK_SHUTDOWN_TIMEOUT` | `20s` | Time to finish open HTTP requests on shutdown. The worker stops at the same time and gets up to 10s for its last ingest batch (a batch still running then is redelivered and deduplicated). Allow the longer of the two in the stop grace period. |
| `ADNEK_SOURCE_URL` | `https://github.com/adnek-com/adnek` | Where `/source` (Settings › About › Source code) redirects. The AGPL-3.0 (§13) asks you to offer the source of the version you run: if you run a modified adnek, point it at your source, for example your fork's tag. The image also ships `/licenses` and serves `/third-party-licenses.txt`. |

### Databases

| Variable | Default | Description |
|---|---|---|
| `ADNEK_POSTGRES_URL` | – | Required for the roles collector, worker, api and mcp. PostgreSQL for metadata, users and settings, for example `postgres://adnek:PASSWORD@localhost:5432/adnek?sslmode=disable`. |
| `ADNEK_CLICKHOUSE_URL` | – | Required for the roles worker, api and mcp. ClickHouse for events, for example `clickhouse://adnek:PASSWORD@localhost:9000/adnek`. This user runs inserts, migrations, rollups and deletions. |
| `ADNEK_CLICKHOUSE_READ_URL` | `ADNEK_CLICKHOUSE_URL` | A read-only ClickHouse user for the analytics queries of REST, MCP, reports and exports ([Read-only ClickHouse user](#read-only-clickhouse-user)). The compose files set it. |
| `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES` | `false` | Recommended in production. `true`: the api and mcp roles refuse to start unless the read user's [row policies](#row-policies) are in place. Needs `ADNEK_CLICKHOUSE_READ_URL`. `false`: they start with a warning, and tenant isolation rests on adnek's own query filters. The production compose file and the Coolify file set `true`. |

### Queue and visits

| Variable | Default | Description |
|---|---|---|
| `ADNEK_NATS_URL` | – | External NATS JetStream. Required when collector and worker run in separate processes. Empty: adnek embeds NATS, which works only when collector and worker share one process; the embedded server opens no network port. When it is set, api and mcp processes connect to it too, so changes reach the MCP resource subscriptions of every replica. |
| `ADNEK_NATS_DATA_DIR` | `./data/nats` | Store of the embedded NATS server, the only disk state adnek keeps. |
| `ADNEK_NATS_REPLICAS` | `1` | Stream replicas on an external NATS cluster (3 for high availability; 1 to 5). |
| `ADNEK_QUEUE_MAX_BYTES` | `0` (automatic) | Byte limit of the event queue; dead letters get a tenth of it on top. When it is full, the collector rejects new events until the worker catches up. `0`: 10 GiB with external NATS. With embedded NATS: half the free disk space at `ADNEK_NATS_DATA_DIR` at start, at most 10 GiB (logged at start). Below 1 GiB free, adnek refuses to start; free space, move the data dir, or set a value. Explicit values start at 1 MiB. A value smaller than the current backlog applies once the backlog drains; nothing is deleted. |
| `ADNEK_VALKEY_URL` | – | Valkey or Redis for visit sessions (`redis://`, `rediss://`). Required with more than one worker process. Empty: sessions stay in memory, and every worker restart (each deploy) ends all open visits; their next action starts a new visit. A restart with 300 live visitors adds about 300 visits. Use Valkey from tier M, or where you deploy during traffic. It also shares the sign-in limits and the collector rate limit across processes ([Abuse limits](#abuse-limits)). |
| `ADNEK_SESSION_TIMEOUT` | `30m` | Inactivity after which a visit ends. |
| `ADNEK_SESSION_MAX_BYTES` | 25 % of the container memory limit, else 256 MiB | Heap budget of the in-memory session store in bytes ([Memory](#memory)). |
| `ADNEK_INGEST_BATCH_SIZE` | `5000` | Events per ClickHouse insert (worker). |
| `ADNEK_INGEST_FLUSH_INTERVAL` | `1s` | Longest wait before the worker inserts a partial batch. |
| `ADNEK_SITE_REFRESH_INTERVAL` | `30s` | How often collector and worker reload the list of websites and apps. |

### Hosts and proxies

| Variable | Default | Description |
|---|---|---|
| `ADNEK_TRUSTED_PROXIES` | – | Comma list of CIDRs whose `X-Forwarded-For` (client address) and `X-Forwarded-Host` (host separation) adnek trusts. Empty: the headers are ignored, and behind a proxy every client then shares its address (one client's failed sign-ins rate-limit everyone); adnek logs a warning once when a private or loopback peer sends `X-Forwarded-For` while the list is empty. Of `X-Forwarded-Host` adnek uses the last value. List only your own proxies. |
| `ADNEK_ADMIN_HOSTS` | – | Extra host names that serve the full surface (UI, API, MCP, OAuth) besides the host of `ADNEK_BASE_URL`, for example `localhost` or an internal name. Tracking hosts of websites and apps serve only the collector paths ([multi-domain tracking](tracking/multi-domain.md)). |
| `ADNEK_STRICT_HOSTS` | `false` | `true`: 404 for every request whose host is neither an admin host nor a configured tracking host. `/healthz` and `/readyz` still answer on IP addresses and `localhost`, for probes. `false` keeps single-host installs reachable under any name. |
| `ADNEK_PUBLIC_IPS` | – | The instance's public IPv4 and IPv6 addresses. Settings shows them as the A/AAAA target of a tracking host, and its check verifies them. Empty: Settings explains how to find them. |

### Keys

| Variable | Default | Description |
|---|---|---|
| `ADNEK_SECRET_KEY` | – | Recommended. 32 random bytes, base64 (`openssl rand -base64 32`). Encrypts TOTP secrets, passkey state, SSO client secrets, notification channel URLs, webhook secrets and export credentials, and is the default key of user-id pseudonyms and visit links. Set it before the first event: without it user ids are dropped and several features are off ([Without a secret key](#without-a-secret-key)). `ADNEK_SECRET_KEY_FILE` reads it from a file. |
| `ADNEK_SECRET_KEY_PREVIOUS` | – | The old key during a rotation. It opens secrets sealed with it until `adnek secrets rotate` has re-sealed them, and verifies [embed tokens](mcp-embed.md) signed before the rotation (they live at most 60 minutes). `ADNEK_SECRET_KEY_PREVIOUS_FILE` reads it from a file. |
| `ADNEK_SECRET_KEY_PREVIOUS_UNTIL` | – | Rotation time for embed tokens (RFC 3339, for example `2026-12-15T10:00:00Z`): tokens signed with the previous key verify only if issued before it. Unset: the time a server first ran with the current key, stored in Postgres so a restart does not move it. Set it when servers with the old key keep minting tokens for a while, for example during a slow rollout. |
| `ADNEK_PSEUDONYM_KEY` | `ADNEK_SECRET_KEY` | Key of user-id pseudonyms, audit id hashes and visit links. Pin it to the current secret key before the first rotation, so stored pseudonyms keep matching (GDPR lookups by user id). `ADNEK_PSEUDONYM_KEY_FILE` reads it from a file. |

### Sign-in, organizations and audit

| Variable | Default | Description |
|---|---|---|
| `ADNEK_PASSKEY_RP_ID` | host of `ADNEK_BASE_URL` | WebAuthn relying party id. Passkeys need a domain, not an IP address. |
| `ADNEK_PASSKEY_ORIGINS` | origin of `ADNEK_BASE_URL` | Comma list of allowed WebAuthn origins. |
| `ADNEK_OAUTH_DCR` | `true` | Dynamic Client Registration (`/oauth/register`) for MCP clients without a metadata document. The default stays on until 2027-07. |
| `ADNEK_ALLOW_ORG_CREATE` | `true` | Every signed-in user may create organizations (account menu › Create organization…, `POST /api/v1/orgs`) and becomes their owner. `false`: only instance administrators may, for example on a shared instance where an operator hands out organizations. |
| `ADNEK_SSO_PRIVATE_ISSUERS` | `false` | Single sign-on may reach identity providers and SAML metadata URLs on private addresses (RFC 1918, IPv6 ULA) and over `http`, for example an internal Keycloak or ADFS. Loopback, link-local and cloud metadata addresses stay blocked. Off: identity provider requests go through the same SSRF guard as webhooks (public addresses, `https`). See [single sign-on](sso-and-users.md#single-sign-on-oidc-and-saml). |
| `ADNEK_AUDIT_RETENTION_MONTHS` | `13` | How long the audit log keeps events (1–1200; `0` keeps everything). A daily job deletes older ones. Requests can only add events: the database refuses to change or delete them for the request role (`adnek_app`), so only that job and an operator can. GDPR requests (`gdpr.*`) and instance-admin actions (`instance.*`) stay at least 36 months (GDPR Art. 5(2)). Instance admins read the log of every organization under Settings › Instance › Audit log; the first user is one, `adnek user instance-admin --email E --grant` adds more. |

#### Audit log integrity

Every audit event is a link in a hash chain: one chain per organization and one for instance-level events. Each
event stores its position, the hash of the event before it and its own SHA-256 hash over that previous hash and its
fields (the IP address as its /24 or /48 network, so the 30-day shortening keeps the chain intact). The database
writes these columns itself when the event is inserted. Changing an event, deleting one or reordering them breaks
the chain at that event. The retention job records on each chain which events it removed (how many, and the highest
position among them), in the same transaction; only those gaps are not breaks.

- Settings › Organization › Audit log shows the result of the check under the table, with the time of the broken
  event and a link to it. Settings › Instance › Audit log checks the selected organization's chain, or the chain of
  the instance-level events. A result is reused for up to 5 minutes, since the check reads every chained event. The
  API is `GET /api/v1/orgs/{org_id}/audit-events/verify` and `GET /api/v1/instance/audit-events/verify[?org_id=N]`.
- `adnek audit verify [--org N]` runs the same check from the command line, for every chain without `--org`, and
  prints each chain's head hash.
- The chains start with the first event after the upgrade that introduced them. Older events are not chained and
  not checked.
- The hash has no secret key. Someone who may write to the database directly can rewrite a whole chain including
  its head. To detect that, keep the head hashes `adnek audit verify` prints somewhere else (a ticket, a log
  archive) with their position (`head seq`) and compare later: the event at that position must still have that hash
  (`audit_events.seq` and `hash`).
- If a long-kept event (`gdpr.*`, `instance.*`) among events the retention job removed is deleted, the check reports
  it as missing at the first gap of the chain, since it cannot tell which gap held it.
- An audit event that cannot be written does not block the action. It is counted in
  `adnek_audit_write_failures_total` and logged as `audit write failed` ([Operations](operations.md#metrics)).

### First administrator and website

These create the first account and website at start, so you need no shell or setup link. They seed once and never
reconcile: later changes in the UI stick.

| Variable | Default | Description |
|---|---|---|
| `ADNEK_ADMIN_EMAIL` | – | Email of the first administrator, created at start while no user exists. Needs `ADNEK_ADMIN_PASSWORD`. |
| `ADNEK_ADMIN_PASSWORD` | – | Password of that administrator. Change it after the first sign-in and remove the variable: adnek logs a warning at every start while it still opens that account. Ignored without `ADNEK_ADMIN_EMAIL`. `ADNEK_ADMIN_PASSWORD_FILE` reads it from a file. |
| `ADNEK_ADMIN_ORG` | `Default` | Name of the organization created with that administrator when no organization exists. |
| `ADNEK_BOOTSTRAP_SITE_DOMAIN` | – | Domain of the first website. adnek creates it at start while the instance has exactly one organization and that organization has no website or app, also none in the trash. With no organization yet, it creates one named `ADNEK_ADMIN_ORG`. Ignored with more than one organization. Details: [GitOps](install/gitops.md#first-administrator-and-website-without-kubectl-exec). |
| `ADNEK_BOOTSTRAP_SITE_NAME` | the domain | Display name of that website. |
| `ADNEK_BOOTSTRAP_SITE_TRACKING_HOST` | – | Its [tracking host](tracking/multi-domain.md), for example `t.example.com`. Counts as verified (no DNS TXT record needed). |
| `ADNEK_BOOTSTRAP_SITE_ALLOWED_HOSTS` | – | Comma list of further hosts whose pages may send events for it (privacy setting "allowed hosts"). |
| `ADNEK_BOOTSTRAP_SITE_TIMEZONE` | `UTC` | IANA time zone of its reports. |
| `ADNEK_BOOTSTRAP_SITE_CURRENCY` | `EUR` | ISO 4217 currency of its revenue. |

The other `ADNEK_BOOTSTRAP_SITE_*` variables need `ADNEK_BOOTSTRAP_SITE_DOMAIN`.

### Email

| Variable | Default | Description |
|---|---|---|
| `ADNEK_SMTP_URL` | – | Mail server: `smtp://user@host:587` (STARTTLS) or `smtps://user@host:465`. Without it, invitation links are shown to the inviter, reset links come from `adnek user reset-password`, and alert and report emails fail (logged as failed deliveries). |
| `ADNEK_SMTP_PASSWORD` | – | SMTP password. `ADNEK_SMTP_PASSWORD_FILE` reads it from a file. |
| `ADNEK_MAIL_FROM` | – | Sender address. Required with `ADNEK_SMTP_URL`. |

### Queries and limits

Short descriptions; the details are in [Abuse limits](#abuse-limits).

| Variable | Default | Description |
|---|---|---|
| `ADNEK_QUERY_TIMEOUT` | `30s` | Upper bound of one analytics query (must be > 0). |
| `ADNEK_MCP_QUERY_TIMEOUT` | `20s` | Upper bound of each ClickHouse query of an MCP tool call (`max_execution_time`, never above `ADNEK_QUERY_TIMEOUT`). `0`: `ADNEK_QUERY_TIMEOUT` ([limits per query](mcp.md#cost-budget-and-query-limits)). |
| `ADNEK_MCP_MAX_BYTES_PER_QUERY` | `10737418240` (10 GiB) | Uncompressed bytes each ClickHouse query of an MCP tool call may read (`max_bytes_to_read`). `0`: no bound. |
| `ADNEK_HTTP_READ_TIMEOUT` | `15s` | Read deadline for request headers and body. |
| `ADNEK_COLLECTOR_RATE`, `ADNEK_COLLECTOR_BURST` | `50`, `200` | Events per second and burst per client address on the collector. `0` turns the limit off. |
| `ADNEK_INGEST_RATE`, `ADNEK_INGEST_BURST` | `200`, `2000` | Events per second and burst per ingest token on `/api/v1/ingest/events`. `0` turns the limit off. |
| `ADNEK_EXCEPTION_RATE`, `ADNEK_EXCEPTION_BURST` | `50`, `500` | Exception events per second and burst per website or app. `0` turns the limit off. |
| `ADNEK_QUERY_CONCURRENCY_PER_ORG` | `4` | Analytics queries running at once per organization. `0` turns the limit off. |
| `ADNEK_QUERY_CONCURRENCY_TOTAL` | `32` | Analytics queries running at once in one process, all organizations together. `0` turns the limit off. |
| `ADNEK_WEBHOOK_MAX_PER_HOUR` | `500` | Deliveries of one event webhook in any hour. `0` turns the limit off. |

### Locations, exchange rates and exports

| Variable | Default | Description |
|---|---|---|
| `ADNEK_GEOIP_PATH` | – | MMDB file (DB-IP Lite or MaxMind) for country, region and city. Empty: no locations. |
| `ADNEK_GEOIP_URL` | – | Download URL of the MMDB (`{month}` becomes `YYYY-MM`, `.gz` is unpacked). The worker downloads it into `ADNEK_GEOIP_PATH` in the background and refreshes it monthly ([GeoIP](#geoip-db-ip-lite)). Ignored without `ADNEK_GEOIP_PATH`. |
| `ADNEK_FX_RATES_URL` | `https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml` | ECB daily euro reference rates. The worker downloads them once per working day (through the outbound guard, at most 256 KiB) to convert amounts to a website's or app's currency ([currencies](tracking/README.md#currencies-and-conversion)). `off`: no outbound request, for air-gapped instances. adnek then uses the rates built into the binary (the 90 days before its release), and orders after that get the last built-in rate. |
| `ADNEK_EXPORT_ALLOWED_ENDPOINTS` | – | Comma-separated hosts (`host` or `host:port`, e.g. `minio.storage.svc:9000`) the [raw data export](data-export.md) may write to on private addresses (RFC 1918, IPv6 ULA) and over `http`, for example an in-cluster MinIO. Loopback, link-local and cloud metadata addresses stay blocked. Every other export endpoint must be `https` on a public address. Set it on the worker (uploads) and the api role (checks the endpoint). |
| `ADNEK_EXPORT_PRIVATE_ENDPOINTS` | `false` | Deprecated: allows every export endpoint on private addresses and over `http`, so any organization admin can point the export at internal services. Use `ADNEK_EXPORT_ALLOWED_ENDPOINTS`; the worker logs a warning while it is set. |

### Session recordings

| Variable | Default | Description |
|---|---|---|
| `ADNEK_RECORDINGS_S3_ENDPOINT` | – | S3-compatible endpoint for [session recording](tracking/recordings.md) data (`https://host[:port]`, no path; path-style addressing). Private addresses and `http` are allowed. Empty: recordings are stored in ClickHouse. Set it on the worker (writes, expires) and the api role (plays, erases). |
| `ADNEK_RECORDINGS_S3_BUCKET` | – | Required with an endpoint. Bucket of the recordings (keys `recordings/<org>/<site>/<recording>/<upload>-<part>`). |
| `ADNEK_RECORDINGS_S3_REGION` | `us-east-1` | Region for request signing. Most S3-compatible stores accept any value. |
| `ADNEK_RECORDINGS_S3_ACCESS_KEY`, `ADNEK_RECORDINGS_S3_SECRET_KEY` | – | Required with an endpoint. Credentials with put, get and delete on the bucket. `ADNEK_RECORDINGS_S3_SECRET_KEY_FILE` reads the secret key from a file. |
| `ADNEK_RECORDINGS_RETENTION_DAYS` | `30` | Days recordings are kept (1–180). The worker deletes older ones hourly. |
| `ADNEK_RECORDINGS_MAX_MB` | `10` | Cap of one recording in MB of compressed data; later uploads are dropped. `0`: no cap. |
| `ADNEK_RECORDINGS_SITE_DAY_MB` | `1024` | Cap of the recordings of one website per UTC day in MB of compressed data. `0`: no cap. One client address uploads at most 64 KB per second (2 MB at once), so a single source cannot use up the cap in minutes; beyond that the upload gets `429` and the recorder stops. |

### Variables of the deployment files

The compose files read these to build adnek's settings. adnek itself does not read them.

| Variable | File | Description |
|---|---|---|
| `ADNEK_DOMAIN` | compose (prod), Dokploy | Admin host. `ADNEK_BASE_URL` becomes `https://$ADNEK_DOMAIN`. |
| `ADNEK_VERSION` | compose, Coolify, Dokploy | Image tag of `ghcr.io/adnek-com/adnek`. Channels: [Upgrading › Release channels](upgrading-and-backup.md#release-channels). |
| `ADNEK_DB_PASSWORD` | compose, Dokploy | Password of the Postgres and ClickHouse user `adnek`. Hex only: it is part of the connection URLs. |
| `ADNEK_DB_READER_PASSWORD` | compose, Dokploy | Password of the read-only ClickHouse user `adnek_reader`. Required: a leaked read URL then gives no write access. |
| `ADNEK_SUBNET` | compose (prod) | Docker network of the stack, default `172.30.53.0/24`; also the default of `ADNEK_TRUSTED_PROXIES`. |
| `ADNEK_PORT` | compose | Loopback port of adnek without the prod override, default `8080`. |
| `CADDY_HTTP_PORT`, `CADDY_HTTPS_PORT` | compose (prod) | Host ports of Caddy, default `80` and `443`. |
| `ADNEK_MEMORY_LIMIT`, `POSTGRES_MEMORY_LIMIT`, `CLICKHOUSE_MEMORY_LIMIT` | Coolify | Memory limit per container, default `1g`, `512m`, `3g`. |

### Command-line client

| Variable | Description |
|---|---|
| `ADNEK_URL`, `ADNEK_TOKEN` | Instance URL and API token for the client commands (`adnek query`, `sites`, `export`, …). They override the login saved by `adnek login`. `adnek mcp --stdio` takes its caller from `ADNEK_TOKEN` ([command-line client](api.md#command-line-client-adnek-cli)). |

## Abuse limits

The public port accepts unauthenticated tracking requests, and analytics queries are expensive, so adnek bounds both.
The defaults suit the [sizing tiers](install/README.md#sizing) and the chart's pod limits.

| Variable or setting | Default | What it bounds |
|---|---|---|
| `ADNEK_HTTP_READ_TIMEOUT` | `15s` | Read deadline for request headers and body on the main port (slowloris). It is lifted once the body is read, so `/live` (SSE) and `/mcp` keep streaming. Writing a response has a fixed per-write limit of 1 minute: a client that stops reading loses the connection, while streams and downloads run as long as the client reads. |
| `ADNEK_SESSION_MAX_BYTES` | 25 % of the container memory limit; 256 MiB without one | Estimated heap of the in-process session store (worker without Valkey). Unset or `0` follows the limit ([Memory](#memory)), so a smaller pod gets a smaller store instead of an OOM kill. When full, the visitors idle the longest are evicted; their next event starts a new visit. Metrics `adnek_session_store_bytes`, `adnek_session_evicted_total`. |
| `ADNEK_COLLECTOR_RATE`, `ADNEK_COLLECTOR_BURST` | `50`, `200` | Token bucket per client address (IPv4 address, IPv6 /64) on the tracking endpoints, in events per second. Beyond it: `429`. The tracker ignores responses; log importers and SDKs retry. Visitors behind one corporate or carrier-grade NAT share a bucket: raise it for large single-NAT audiences and for bulk imports from one host. App events with a `vid` count per install (address and `vid`), and together against 20 times the rate per address ([mobile apps](tracking/mobile-apps.md#retries-and-duplicates)). Counted per collector process; with `ADNEK_VALKEY_URL` across all of them (a fixed window of burst ÷ rate seconds, at least 1 s). Needs a correct `ADNEK_TRUSTED_PROXIES`, otherwise all visitors share the proxy's bucket. |
| `ADNEK_INGEST_RATE`, `ADNEK_INGEST_BURST` | `200`, `2000` | Token bucket per ingest token (`Authorization: Bearer adks_…` on [`/api/v1/ingest/events`](tracking/server-side.md#credentials)), instead of the per-address bucket, because one backend forwards many visitors. Beyond it: `429` with `Retry-After`. Requests with a publishable key count per key and client address against `ADNEK_COLLECTOR_RATE`, and all requests of one key together against 20 times it. Shared through `ADNEK_VALKEY_URL` like the collector bucket. |
| `ADNEK_EXCEPTION_RATE`, `ADNEK_EXCEPTION_BURST` | `50`, `500` | Exception events per second per website or app, after the other checks, so an error loop or forged events cannot flood the database. Requests with an ingest token have their own bucket, so forged anonymous exceptions cannot crowd out a backend's, and one client address gets at most a fifth of the others' bucket. Exceptions over the limit are dropped (`202`, reason `exception_rate` in Settings › Tracking & snippets › Status and in `adnek_collector_dropped_total`). |
| `ADNEK_QUERY_CONCURRENCY_PER_ORG` | `4` | Analytics queries running at once per organization (REST `/api/v1/query`, goals, realtime, MCP `query`). Up to 8 more wait up to 2 s, then get `429` with `Retry-After` (`adnek_query_rejected_total`). Public dashboards (share links) use a slot of their own per organization; each link is built once at a time and its answer is reused for 60 s (10 s when a widget was busy). |
| `ADNEK_QUERY_CONCURRENCY_TOTAL` | `32` | Analytics queries running at once in one process across all organizations, on top of the per-organization limit (same 2 s wait and `429`). Keep it at or below what ClickHouse should run for adnek per api or mcp pod; with the read-only user, ClickHouse also enforces `max_concurrent_queries_for_user`. |
| `ADNEK_WEBHOOK_MAX_PER_HOUR` | `500` | Deliveries of one event webhook (goal reached, orders) within any hour. Visitors' browsers trigger goal and order events, so anybody can. Events over the limit are dropped, counted in `adnek_notify_event_deliveries_dropped_total` and shown as one failed row per webhook and hour in its delivery log ("Dropped N events in this hour"). The notifications job sends round robin across organizations, at most 2 posts per organization at once. |
| Sign-in limits (built in) | see right | Failed passwords: 5 per account and client address and 30 per client address (IPv6 /64) in 15 min. Second factor: 5 tries per sign-in and 10 failures per account and hour. Reset and verification mails: 3 per address and 20 per client address per hour. Invalid bearer tokens: 100 per client address in 5 min. Invitations: 50 per organization per day. OAuth client registration: 10 per client address per hour. Also bounded: public dashboards, organization creation. Answer: `429` with `Retry-After` (reset mails are dropped silently). The account owner gets an email after 10 failed passwords in an hour and when the second factor locks out a sign-in after a correct password. Failures from one address never lock the owner out at another. After 10 failed passwords for one account in 15 min from any addresses, password sign-in and reset requests for it need a proof of work (`428 pow_required`, solved by the browser in a few seconds at most; see [Sign-in protection](sso-and-users.md#sign-in-protection)); it never locks anyone out. With `ADNEK_VALKEY_URL` all api and mcp processes share the counts (hashed keys, no addresses or emails in Valkey); without it each process counts alone, so N replicas allow N times the limit. If Valkey is unreachable, the limits fall back to per-process counts and a warning is logged. |
| Allowed hosts (Settings › Privacy, per website or app) | its domain | Events are accepted only when the page's host is the domain of the website or app, a subdomain of it, or listed in its allowed hosts (for example a staging host). Loopback hosts (`localhost`, `127.0.0.1`, `::1`) count only when the domain is `localhost` or they are listed. Other events are dropped (`adnek_collector_dropped_total{reason="host"}`). |

## Memory

At start adnek reads the container's memory limit (cgroup v2 `memory.max` or v1 `memory.limit_in_bytes`) and sets the
Go runtime's soft memory limit to 90 % of it. The garbage collector then works harder near the limit, instead of the
pod being OOM-killed. A `GOMEMLIMIT` you set yourself wins.

Unless `ADNEK_SESSION_MAX_BYTES` is set, the in-memory session store gets 25 % of the limit (256 MiB when no limit is
found, for example outside a container). adnek logs the values once at start: `msg=memory` with
`container_limit_bytes`, `go_memory_limit_bytes` and `session_max_bytes` (`0` means no limit). Set
`ADNEK_SESSION_MAX_BYTES` only to give the session store a different share, for example on a worker pod that does
little else.

## Read-only ClickHouse user

With `ADNEK_CLICKHOUSE_READ_URL`, the analytics queries (REST, MCP, reports, exports, realtime) run as a ClickHouse
user that can only read the adnek database, under limits it cannot lift. The user of `ADNEK_CLICKHOUSE_URL` keeps
inserts, migrations, rollups and deletions. A bug or a crafted query in the read path then cannot write, drop tables
or run unbounded. `/readyz` checks the read user (`clickhouse-read`). Its [row policies](#row-policies) also limit it to
the organization each query names.

**Docker Compose, Coolify, Dokploy and k3s** set it up: [`deploy/compose/clickhouse-reader.xml`](../deploy/compose/clickhouse-reader.xml)
is mounted into ClickHouse's `users.d` and creates `adnek_reader` with the password `ADNEK_DB_READER_PASSWORD` (required,
so a leaked read URL gives no write access; Coolify generates `SERVICE_HEX_64_READER`; on k3s it is the key `clickhouse-reader-password`
of the Secret `adnek-db`, with the file in the ConfigMap `clickhouse-reader`, see [k3s › Secrets](install/k3s.md#4-secrets)). Existing compose installs pick it up with
`docker compose up -d`; ClickHouse restarts with the new mount. Existing k3s installs add the Secret key and the
ConfigMap, apply `deps.yaml` again, then add `ADNEK_CLICKHOUSE_READ_URL` and `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true`
to `adnek-env` and restart adnek.

**Helm, the ClickHouse operator or a managed service:** create the user with an administrator account, then put its
URL into `secrets.clickhouseReadURL` (or the key `ADNEK_CLICKHOUSE_READ_URL` of `secrets.existingSecret`):

```sql
CREATE SETTINGS PROFILE adnek_reader SETTINGS
  readonly = 2 CONST,                                  -- SELECT and SET only, cannot be lifted
  max_execution_time = 60 MAX 300,                     -- adnek sends ADNEK_QUERY_TIMEOUT: keep it <= 300 s
  max_memory_usage = 4294967296 MAX 4294967296,        -- adnek sends 4 GiB per query
  max_result_rows = 100000000 MAX 100000000,           -- also checked for subqueries
  max_concurrent_queries_for_user = 64 CONST;
CREATE USER adnek_reader IDENTIFIED BY 'PASSWORD' SETTINGS PROFILE adnek_reader;
GRANT SELECT ON adnek.* TO adnek_reader;
```

With the Altinity operator, the same goes into the `ClickHouseInstallation` under `spec.configuration.profiles` and
`users` (the keys of `clickhouse-reader.xml`). `max_concurrent_queries_for_user` counts every adnek pod together. Keep
it above `ADNEK_QUERY_CONCURRENCY_TOTAL` × the number of api and mcp pods, or ClickHouse answers some queries with an
error instead of adnek answering with `429`.

## Row policies

Every analytics query adnek compiles filters on the organization (`org_id`), the websites and apps it may read, and an
embed token's subject. ClickHouse row policies on the read user enforce the same filters in the database. If a bug
drops one of these filters from a query, the query still cannot read another organization's rows.

adnek sends the tenant of each query as custom settings: `SQL_adnek_org`, `SQL_adnek_sites` (the authorized websites
and apps of report, funnel, path, retention, experiment and property-key queries; empty: all of the organization's),
and for embed tokens `SQL_adnek_subject_key` (the trusted property) and `SQL_adnek_subject`. The policies show the read
user only matching rows. A query without `SQL_adnek_org` reads nothing, and adnek refuses to send one: it would report
no data instead of failing.

With a subject, no event that carries another subject's value is visible. Events without the property stay, because
the visits of the subject's actions include them. Tables that cannot carry a subject show nothing except visit rows.
To find the visits a subject shares with another subject, which an embed token's queries leave out, adnek reads their
ids as the organization, without the subject.

The user of `ADNEK_CLICKHOUSE_URL` has no policies: inserts, migrations, rollups, deletions, retention and the data
export are unaffected. ClickHouse lets users without a policy read all rows
(`access_control_improvements.users_without_row_policies_can_read_rows`, `true` by default); keep it that way.

The policies guard against mistakes in adnek's SQL. They do not guard against someone who controls the adnek process
or knows the read user's password: that person can name any organization. Give BI tools
[users of their own](bi-tools.md#direct-read-only-clickhouse-access).

**Check at start.** The api and mcp roles check the read user against the table `row_policy_probe` (one row of no
organization). If its policy is in place, they check every table with an `org_id` column too: without an organization
named it must show no row, and with the probe's organization named no row of another one. A table that fails lacks its
policy or has a permissive extra policy that lets rows through. Each check reads at most one row and filters on
`org_id`, the first column of every table's sorting key, so it stays cheap on large tables. An empty table passes
until it has rows. The start log names the result:

| Found | Result |
|---|---|
| Policies in place on every table, settings accepted | Info: `clickhouse row policies are active for the read user` |
| No `ADNEK_CLICKHOUSE_READ_URL`, no policies, ClickHouse refuses custom settings, or tables whose rows the checks see | Warning: `clickhouse row policies are not in place`, with the reason and the tables. adnek runs on its own filters there. With `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true` the start fails instead |
| Policies in place, but ClickHouse refuses custom settings or the policies hide rows of the named organization | The start fails: the read user could read nothing adnek can use |

**Requirements.** ClickHouse 24.10 or later (`getSettingOrDefault`; adnek ships and tests 25.8). Custom settings need
the prefix `SQL_` in the server's `custom_settings_prefixes`. The official image's `config.xml` sets it; a server
configuration of your own needs `<custom_settings_prefixes>SQL_</custom_settings_prefixes>` in a `config.d` file. Set
`ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true` wherever the policies are in place, so a lost policy stops adnek instead of
going unnoticed.

**Docker Compose and Coolify:** `clickhouse-reader.xml` defines the policies next to the user. Existing compose
installs: update adnek first, then restart ClickHouse so it reads the new file (`dc restart clickhouse`; a running
container keeps the old file). In the other order, reports run against policies the running adnek does not know yet
and show no data.

**Helm, the ClickHouse operator or a managed service:** create them with an administrator account, after the read
user (the same expressions as in `clickhouse-reader.xml`):

```sql
CREATE ROW POLICY adnek_tenant ON adnek.events FOR SELECT USING
  org_id = toUInt32OrZero(getSettingOrDefault('SQL_adnek_org', ''))
  AND (getSettingOrDefault('SQL_adnek_sites', '') = ''
    OR has(arrayMap(x -> toUInt32OrZero(x), splitByChar(',', getSettingOrDefault('SQL_adnek_sites', ''))), site_id))
  AND (getSettingOrDefault('SQL_adnek_subject_key', '') = ''
    OR props[getSettingOrDefault('SQL_adnek_subject_key', '')] IN (getSettingOrDefault('SQL_adnek_subject', ''), ''))
  TO adnek_reader;
CREATE ROW POLICY adnek_tenant ON adnek.visits FOR SELECT USING
  org_id = toUInt32OrZero(getSettingOrDefault('SQL_adnek_org', ''))
  AND (getSettingOrDefault('SQL_adnek_sites', '') = ''
    OR has(arrayMap(x -> toUInt32OrZero(x), splitByChar(',', getSettingOrDefault('SQL_adnek_sites', ''))), site_id))
  TO adnek_reader;
CREATE ROW POLICY adnek_tenant ON adnek.app_exception_stacks, adnek.bot_hits, adnek.ecommerce_items, adnek.event_days,
    adnek.heatmaps, adnek.recording_chunks, adnek.rollup_days, adnek.rollup_state, adnek.row_policy_probe FOR SELECT USING
  org_id = toUInt32OrZero(getSettingOrDefault('SQL_adnek_org', ''))
  AND (getSettingOrDefault('SQL_adnek_sites', '') = ''
    OR has(arrayMap(x -> toUInt32OrZero(x), splitByChar(',', getSettingOrDefault('SQL_adnek_sites', ''))), site_id))
  AND getSettingOrDefault('SQL_adnek_subject_key', '') = ''
  TO adnek_reader;
```

Then restart the api and mcp pods; the start log names the result. A release that adds a table with an `org_id`
names its policy in the changelog. To remove the policies, drop them (`DROP ROW POLICY adnek_tenant ON …`) or remove
the `<databases>` block of the file, and unset `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES`.

## Without a secret key

adnek starts without `ADNEK_SECRET_KEY` (and without `ADNEK_PSEUDONYM_KEY`), but then:

- **User ids are dropped.** The collector discards every user id (`uid`) it receives, because it can only store
  pseudonyms of them; the events are kept without it. Ids dropped this way cannot be recovered. They are counted in
  `adnek_collector_dropped_total{reason="user_id_no_key"}`.
- **Single sign-on** (OIDC, SAML) is off: its endpoints answer `503`, because client secrets are stored encrypted.
- **Notification channels** (Slack, Teams, webhooks) cannot be created or used. Email alerts and reports work with SMTP.
- **The raw data export** to a bucket is unavailable (its secret access key is stored encrypted). The raw events API
  works.
- **Authenticator apps (TOTP) and passkeys** are off. Password sign-in works.
- **OAuth clients for agents** cannot be created.
- **Embed tokens** ([embed adnek in your app](mcp-embed.md)) cannot be minted (`503`), because
  they are signed with a key derived from it. Embed profiles can still be set up.
- **Links to visits and visitors** stop working after every restart (their key is random per process), and audit log
  id hashes cannot be compared across restarts, so GDPR lookups do not find older audit rows.

adnek logs one warning at start that lists what is off. API tokens and passwords do not depend on the key; they are
stored as hashes. Generate a key with `openssl rand -base64 32` and keep a copy outside the server. Adding it later
turns these features on from then on. The Helm chart refuses to create its Secret without `secrets.secretKey` unless
`secrets.allowMissingSecretKey: true`.

## Rotating the secret key

`ADNEK_SECRET_KEY` seals TOTP secrets, SSO client secrets and SAML SP keys, notification channel URLs and webhook
secrets, and the secret access keys of data export buckets. Each sealed value names the key that sealed it (a 4-byte
key id; values from before 2026-12 have none and still open). Values sealed since this release are also bound to their
user or organization and column, so a value copied to another row does not open; `adnek secrets rotate` binds older
values too. Versions before this one cannot open bound values: while several replicas run both versions, a TOTP
enrolled, an SSO secret saved or a channel saved on a new replica fails to open on an old one until the rollout
finishes, and going back to an older version after such writes needs the backup from before the upgrade
([Upgrades](upgrading-and-backup.md#upgrades)). The key also keyed the pseudonyms (user ids, audit ids,
visit links). Those move to `ADNEK_PSEUDONYM_KEY` and are never rotated, because ClickHouse stores them.

1. Pin the pseudonyms: `ADNEK_PSEUDONYM_KEY=<current ADNEK_SECRET_KEY>`. Do this once; skip it if already set. adnek refuses to start with
   `ADNEK_SECRET_KEY_PREVIOUS` but without `ADNEK_PSEUDONYM_KEY`.
2. Set `ADNEK_SECRET_KEY_PREVIOUS=<current key>` and `ADNEK_SECRET_KEY=$(openssl rand -base64 32)`, then restart every
   process. New values are sealed with the new key; old ones still open.
3. Run `adnek secrets rotate` with the same environment (in Kubernetes as a Job or with `kubectl exec`). It re-seals
   every stored secret with the new key in one transaction and prints how many it changed.
4. Remove `ADNEK_SECRET_KEY_PREVIOUS` and restart. Back up the new key. Keep the old one until a database backup that
   contains the re-sealed values has replaced the older backups.

Embed tokens (`adke_…`) are signed with a key derived from `ADNEK_SECRET_KEY`. While `ADNEK_SECRET_KEY_PREVIOUS` is
set, tokens signed with the old key keep working if they were issued before the rotation: the time a server first ran
with the new key, recorded in Postgres, so a restart does not extend it. Tokens live at most 60 minutes, so an hour
after the rotation no token of the old key works, even if the old key leaked. Servers that still run with the old key
during a rollout mint tokens the new ones refuse; set `ADNEK_SECRET_KEY_PREVIOUS_UNTIL` to the end of the rollout to
accept those too.

Helm: set the keys as `secrets.pseudonymKey` and `secrets.secretKeyPrevious` (or the keys `ADNEK_PSEUDONYM_KEY` and
`ADNEK_SECRET_KEY_PREVIOUS` in your `existingSecret`), never under `config:`, which renders a plaintext ConfigMap.

## GeoIP (DB-IP Lite)

`ADNEK_GEOIP_PATH` points at an MMDB file. Without one, reports have no country, region or city.

With `ADNEK_GEOIP_URL=https://download.db-ip.com/free/dbip-city-lite-{month}.mmdb.gz` and `ADNEK_GEOIP_PATH` set to a
writable file, adnek keeps DB-IP's free [IP to City Lite](https://db-ip.com/db/download/ip-to-city-lite) database
current:

- The worker starts at once without locations, downloads this month's file (else last month's) in the background,
  checks that it opens as an MMDB and switches to it without a restart. Events enriched before that have no location.
- A failed download is retried every hour.
- A file is dated the first of its month. Once it is 32 days old (the 2nd or 3rd of the next month), the next month's
  file replaces it, again without a restart.
- Each worker process downloads its own copy (about 130 MB on disk). It needs HTTPS to `download.db-ip.com`.

The compose files (VPS override, Coolify, Dokploy) set both variables, with the file in the `adnek-data` volume
(`/data/dbip-city-lite.mmdb`); `ADNEK_GEOIP_PATH=` (empty) in `.env` turns locations off. The Helm chart sets both with
`geoip.download.enabled=true` ([Helm guide](install/kubernetes-helm.md#what-the-chart-does)), with the file in an
`emptyDir`.

**Attribution is required.** DB-IP Lite is licensed [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/): show
"IP Geolocation by DB-IP (https://db-ip.com)" wherever location data is displayed, for example in your instance's
imprint or dashboard footer.

MaxMind GeoLite2 or GeoIP2 City files work as well: mount the `.mmdb`, point `ADNEK_GEOIP_PATH` at it and leave
`ADNEK_GEOIP_URL` empty. In compose, set it to an empty value in a further override file; the same file can point it
at a mirror instead.

`adnek geoip download --out FILE` does the same download once with the binary alone (the image has no shell). It keeps
a file younger than 32 days, tries this month's file, then last month's, keeps an existing file when both fail, and
checks that the result opens as an MMDB (`--url` for a mirror). From a checkout, `make geoip` saves
`data/geoip/dbip-city-lite.mmdb`; mount the file where `ADNEK_GEOIP_PATH` points.
