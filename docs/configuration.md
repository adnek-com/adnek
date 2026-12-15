# Configuration

adnek reads all configuration from `ADNEK_*` environment variables; nothing is written to config files at runtime.
With Docker Compose they go into `deploy/compose/.env` ([compose guide](install/docker-compose-vps.md#environment-and-secrets));
in the Helm chart under `config` (plain values) and `secrets` ([Helm guide](install/kubernetes-helm.md)). A commented
template of every variable is [`.env.example`](../.env.example).

## Environment reference

Every `ADNEK_*` variable the server reads (generated from the struct tags in
[`internal/config/config.go`](../internal/config/config.go); keep it in sync). Durations use Go syntax (`30s`, `5m`),
lists are comma separated, an empty value means unset. "Required" says when you have to set it yourself: the database
URLs have no default (the Makefile sets the ones of `make deps-up` for local development), and the default base URL
only fits local development. In the Helm chart,
non-secret variables go under `config` and secrets under `secrets` (see [`values.yaml`](../deploy/helm/adnek/values.yaml));
`*_FILE` variables read the value from a mounted file and never override an explicitly set value.

| Variable | Default | Required | Description |
|---|---|---|---|
| `ADNEK_ROLES` | `all` | no | Roles of this process: `all` or a comma list of `collector`, `worker`, `api`, `mcp`, `web`. |
| `ADNEK_HTTP_ADDR` | `:8080` | no | Listen address of the public port (tracker, UI, REST, MCP, OAuth, health). |
| `ADNEK_METRICS_ADDR` | `127.0.0.1:9090` | in containers | Internal port, unauthenticated: Prometheus `/metrics` and Caddy's on-demand TLS check `/internal/tls-allowed`; never publish it. The default listens on loopback only; the compose files and the Helm chart set `:9090` so Prometheus or Caddy can reach it. Empty disables. |
| `ADNEK_BASE_URL` | `http://localhost:8080` | yes (production) | Public URL without trailing slash: snippets, links in emails, passkey defaults, HSTS (https), OAuth issuer (OAuth runs only when it is https or loopback http). |
| `ADNEK_LOG_LEVEL` | `info` | no | `debug`, `info`, `warn`, `error`. |
| `ADNEK_LOG_FORMAT` | `json` | no | `json` (one object per line) or `text`. |
| `ADNEK_POSTGRES_URL` | – | yes (roles collector, worker, api, mcp) | PostgreSQL connection URL (metadata, users, settings), e.g. `postgres://adnek:PASSWORD@localhost:5432/adnek?sslmode=disable`. adnek refuses to start without it. |
| `ADNEK_CLICKHOUSE_URL` | – | yes (roles worker, api, mcp) | ClickHouse connection URL (events), e.g. `clickhouse://adnek:PASSWORD@localhost:9000/adnek`: inserts, migrations, rollups, deletions. adnek refuses to start without it. |
| `ADNEK_CLICKHOUSE_READ_URL` | – (`ADNEK_CLICKHOUSE_URL`) | no | A read-only ClickHouse user for the analytics queries of REST, MCP, reports and exports ([Read-only ClickHouse user](#read-only-clickhouse-user)). The compose files set it. |
| `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES` | `false` | recommended (production) | `true`: the api and mcp roles refuse to start unless the read user's [row policies](#row-policies) are in place (needs `ADNEK_CLICKHOUSE_READ_URL`). `false`: they start with a warning and tenant isolation rests on adnek's own query filters. The production compose file sets `true`. |
| `ADNEK_NATS_URL` | – | when collector and worker run in separate processes | External NATS JetStream. Empty = embedded NATS (only when collector and worker share one process). |
| `ADNEK_NATS_DATA_DIR` | `./data/nats` | no | Store of the embedded NATS server (the only runtime disk state). |
| `ADNEK_NATS_REPLICAS` | `1` | no | JetStream stream replicas on an external NATS cluster (3 for HA). |
| `ADNEK_QUEUE_MAX_BYTES` | `0` (automatic) | no | Byte limit of the event queue; dead letters get a tenth of it on top. When full, the collector rejects new events until the worker catches up. `0`: 10 GiB with external NATS; with embedded NATS half the free disk space at `ADNEK_NATS_DATA_DIR` when adnek starts, at most 10 GiB (logged at start). Below 1 GiB free adnek refuses to start and says so: free disk space, move the data dir, or set this explicitly. A smaller value than a stream already holds is not applied until the backlog drains (nothing is deleted). |
| `ADNEK_VALKEY_URL` | – | with more than one worker process | Valkey/Redis for visitor sessions (`redis://`, `rediss://`). Empty = in-memory (single worker): every restart of the worker (each deploy) ends all open visits, and their next actions start new visits (mid-page entry, channel `direct`), so a restart with 300 live visitors adds about 300 visits. Use Valkey from tier M, or where deploys happen during traffic. Also shares the sign-in and abuse limits and the collector rate limit across processes (see Abuse limits). |
| `ADNEK_GEOIP_PATH` | – | no | MMDB file (DB-IP Lite or MaxMind) for country/region/city. Empty = no geo. |
| `ADNEK_GEOIP_URL` | – | no | Download URL of the MMDB (`{month}` = `YYYY-MM`, `.gz` is unpacked). Set: the worker downloads it into `ADNEK_GEOIP_PATH` in the background, runs without geo until then and refreshes it monthly ([GeoIP](#geoip-db-ip-lite)). Ignored without `ADNEK_GEOIP_PATH`. |
| `ADNEK_FX_RATES_URL` | `https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml` | no | ECB daily euro reference rates, downloaded by the worker once per working day (through the outbound guard, at most 256 KiB) to convert amounts in other currencies to a website's or app's currency ([currencies](tracking/README.md#currencies-and-conversion)). `off` = no outbound request (air-gapped instances); the rates embedded in the binary (the 90 days before its release) are used, and orders after them get the last embedded rate. |
| `ADNEK_TRUSTED_PROXIES` | – | no | Comma list of CIDRs whose `X-Forwarded-For` (client IP) and `X-Forwarded-Host` (host separation) are trusted. Empty = headers ignored. |
| `ADNEK_ADMIN_HOSTS` | – | no | Comma list of extra host names that serve the full surface (UI, API, MCP, OAuth) besides the host of `ADNEK_BASE_URL`, e.g. `localhost` or an internal name. Websites' tracking hosts serve only the collector paths ([multi-domain tracking](tracking/multi-domain.md)). |
| `ADNEK_STRICT_HOSTS` | `false` | no | `true`: 404 for every request whose host is neither an admin host nor a configured tracking host (except `/healthz` and `/readyz` on IP addresses and `localhost`, for probes). `false` keeps single-host installs reachable under any name. |
| `ADNEK_PUBLIC_IPS` | – | no | Comma list of the instance's public IPv4/IPv6 addresses: shown in Settings as the A/AAAA target of a website's tracking host and verified by its check. Empty = Settings explains how to find them. |
| `ADNEK_SESSION_TIMEOUT` | `30m` | no | Inactivity after which a visit ends. |
| `ADNEK_INGEST_BATCH_SIZE` | `5000` | no | Events per ClickHouse insert (worker). |
| `ADNEK_INGEST_FLUSH_INTERVAL` | `1s` | no | Longest wait before a partial batch is inserted. |
| `ADNEK_QUERY_TIMEOUT` | `30s` | no | Upper bound of one analytics query. |
| `ADNEK_MCP_QUERY_TIMEOUT` | `20s` | no | Upper bound of each ClickHouse query of an MCP tool call (`max_execution_time`, never above `ADNEK_QUERY_TIMEOUT`); `0` = `ADNEK_QUERY_TIMEOUT` ([limits per query](api-and-mcp.md#mcp-connect-claude-chatgpt-and-other-ai-clients)). |
| `ADNEK_MCP_MAX_BYTES_PER_QUERY` | `10737418240` (10 GiB) | no | Uncompressed bytes each ClickHouse query of an MCP tool call may read (`max_bytes_to_read`); `0` = no bound. |
| `ADNEK_SITE_REFRESH_INTERVAL` | `30s` | no | How often collector and worker reload the list of websites and apps. |
| `ADNEK_MIGRATE_ON_START` | `true` | no | Run Postgres and ClickHouse migrations at start (the Helm chart sets `false` and uses a hook Job). |
| `ADNEK_SHUTDOWN_TIMEOUT` | `20s` | no | Graceful drain time for HTTP requests and batches. |
| `ADNEK_HTTP_READ_TIMEOUT` | `15s` | no | Read deadline for request headers and body (see Abuse limits). |
| `ADNEK_SESSION_MAX_BYTES` | 25 % of the container memory limit, else `268435456` | no | Heap budget of the in-memory session store in bytes (see [Memory](#memory)). |
| `ADNEK_COLLECTOR_RATE` | `50` | no | Events per second per client address on the collector; `0` disables. |
| `ADNEK_COLLECTOR_BURST` | `200` | no | Burst of the collector token bucket. |
| `ADNEK_INGEST_RATE` | `200` | no | Events per second per ingest token on `/api/v1/ingest/events`; `0` disables (see Abuse limits). |
| `ADNEK_INGEST_BURST` | `2000` | no | Burst of the ingest token bucket. |
| `ADNEK_EXCEPTION_RATE` | `50` | no | Exception events per second per website or app on the collector, once for ingest token requests and once for all others; `0` disables (see Abuse limits). |
| `ADNEK_EXCEPTION_BURST` | `500` | no | Burst of each exception bucket. |
| `ADNEK_QUERY_CONCURRENCY_PER_ORG` | `4` | no | Analytics queries running at once per organization; `0` disables. |
| `ADNEK_QUERY_CONCURRENCY_TOTAL` | `32` | no | Analytics queries running at once in one process, all organizations together; `0` disables. |
| `ADNEK_WEBHOOK_MAX_PER_HOUR` | `500` | no | Deliveries of one event webhook in any hour; `0` disables (see Abuse limits). |
| `ADNEK_SECRET_KEY` | – | recommended | 32 random bytes, base64 (`openssl rand -base64 32`): key-encryption key for TOTP secrets, passkey state, SSO client secrets, notification channel URLs and webhook secrets, and the default key of user-id pseudonyms and visit links. Set it before the first event: without it user ids are dropped and several features are off ([Without a secret key](#without-a-secret-key)). |
| `ADNEK_SECRET_KEY_FILE` | – | no | Read `ADNEK_SECRET_KEY` from this file (Docker/Kubernetes secrets). |
| `ADNEK_SECRET_KEY_PREVIOUS` | – | no | During a key rotation: the old key. It opens secrets sealed with it, until `adnek secrets rotate` has re-sealed them, and verifies the [embed tokens](api-and-mcp.md#embed-adnek-in-your-app) it signed before the rotation (until they expire, at most 60 minutes). `ADNEK_SECRET_KEY_PREVIOUS_FILE` reads it from a file. |
| `ADNEK_SECRET_KEY_PREVIOUS_UNTIL` | – | no | The rotation time of embed tokens (RFC 3339, e.g. `2026-12-15T10:00:00Z`): tokens signed with `ADNEK_SECRET_KEY_PREVIOUS` verify only if issued before it. Unset: when a server first ran with the current `ADNEK_SECRET_KEY` (stored in Postgres, so a restart does not move it). Set it when servers with the old key keep minting for a while, e.g. during a slow rollout. |
| `ADNEK_PSEUDONYM_KEY` | `ADNEK_SECRET_KEY` | no | Key of user-id pseudonyms, audit id hashes and visit links. Pin it to the current secret key before the first rotation, so stored pseudonyms keep matching (GDPR lookups by user id). `ADNEK_PSEUDONYM_KEY_FILE` reads it from a file. |
| `ADNEK_PASSKEY_RP_ID` | – | no | WebAuthn relying party id. Empty = host of `ADNEK_BASE_URL` (passkeys need a domain, not an IP). |
| `ADNEK_PASSKEY_ORIGINS` | – | no | Comma list of allowed WebAuthn origins. Empty = origin of `ADNEK_BASE_URL`. |
| `ADNEK_SMTP_URL` | – | for email alerts and reports | Optional mail server: `smtp://user@host:587` (STARTTLS) or `smtps://user@host:465`. Without it invitation links are shown to the inviter, reset links come from `adnek user reset-password`, and alert and report emails are not sent (logged as failed deliveries). |
| `ADNEK_SMTP_PASSWORD` | – | no | SMTP password. |
| `ADNEK_SMTP_PASSWORD_FILE` | – | no | Read `ADNEK_SMTP_PASSWORD` from this file. |
| `ADNEK_MAIL_FROM` | – | with ADNEK_SMTP_URL | Sender address of emails. |
| `ADNEK_ADMIN_EMAIL` | – | no | Headless first administrator, created at start only while no user exists. |
| `ADNEK_ADMIN_PASSWORD` | – | with ADNEK_ADMIN_EMAIL | Password of that administrator. |
| `ADNEK_ADMIN_PASSWORD_FILE` | – | no | Read `ADNEK_ADMIN_PASSWORD` from this file. |
| `ADNEK_ADMIN_ORG` | – | no | Name of the organization created with that administrator when no organization exists (empty = `Default`). |
| `ADNEK_BOOTSTRAP_SITE_DOMAIN` | – | no | Headless first website ([GitOps](install/gitops.md#first-administrator-and-website-without-kubectl-exec)): created at start while the instance's one organization has no website or app, also none in the trash (no organization yet: one named `ADNEK_ADMIN_ORG` is created). Ignored with more than one organization. |
| `ADNEK_BOOTSTRAP_SITE_NAME` | the domain | no | Display name of that website. |
| `ADNEK_BOOTSTRAP_SITE_TRACKING_HOST` | – | no | Its [tracking host](tracking/multi-domain.md), e.g. `t.example.com`. |
| `ADNEK_BOOTSTRAP_SITE_ALLOWED_HOSTS` | – | no | Comma list of further hosts whose pages may send events for it (privacy setting "allowed hosts"). |
| `ADNEK_BOOTSTRAP_SITE_TIMEZONE` | `UTC` | no | IANA time zone of its reports. |
| `ADNEK_BOOTSTRAP_SITE_CURRENCY` | `EUR` | no | ISO 4217 currency of its revenue. |
| `ADNEK_OAUTH_DCR` | `true` | no | Dynamic Client Registration (`/oauth/register`) for MCP clients without a metadata document; default on until 2027-07. |
| `ADNEK_ALLOW_ORG_CREATE` | `true` | no | Every signed-in user may create organizations (account menu › Create organization…, `POST /api/v1/orgs`) and becomes their owner. `false`: instance administrators only (the first user), e.g. for a shared instance where an operator hands out organizations. |
| `ADNEK_SSO_PRIVATE_ISSUERS` | `false` | no | Single sign-on may reach identity providers on private addresses (RFC 1918, IPv6 ULA) and over `http` (an internal Keycloak or ADFS); loopback, link-local and cloud metadata addresses stay blocked. Also covers SAML metadata URLs. Off, IdP requests go through the same SSRF guard as webhooks (public addresses, `https`). See [single sign-on](sso-and-users.md#single-sign-on-oidc-and-saml). |
| `ADNEK_EXPORT_PRIVATE_ENDPOINTS` | `false` | no | The [raw data export](data-export.md) may write to buckets on private addresses (RFC 1918, IPv6 ULA) and over `http` (an in-cluster MinIO); loopback, link-local and cloud metadata addresses stay blocked. Off, export endpoints must be `https` on public addresses. Set it on the worker (which uploads) and the api role (which validates the endpoint). |
| `ADNEK_RECORDINGS_S3_ENDPOINT` | – | no | S3-compatible endpoint (`https://host[:port]`, no path; path-style addressing) for [session recording](tracking/recordings.md) data. Empty: the data is stored in ClickHouse. Set it on the worker (writes, expires) and the api role (plays, erases). The operator's own endpoint: private addresses and `http` are allowed. |
| `ADNEK_RECORDINGS_S3_BUCKET` | – | with an endpoint | Bucket of the recording objects (keys `recordings/<org>/<site>/<recording>/<upload>-<part>`). |
| `ADNEK_RECORDINGS_S3_REGION` | `us-east-1` | no | Region used to sign requests (any value for most S3-compatible stores). |
| `ADNEK_RECORDINGS_S3_ACCESS_KEY`, `ADNEK_RECORDINGS_S3_SECRET_KEY` (or `_SECRET_KEY_FILE`) | – | with an endpoint | Credentials with put, get and delete on the bucket. |
| `ADNEK_RECORDINGS_RETENTION_DAYS` | `30` | no | Days session recordings are kept (1–180); the worker's retention job deletes older ones hourly. |
| `ADNEK_RECORDINGS_MAX_MB` | `10` | no | Cap of one recording, MB of compressed data; later uploads are dropped. `0`: no cap. |
| `ADNEK_RECORDINGS_SITE_DAY_MB` | `1024` | no | Cap of the recordings of one website per UTC day, MB of compressed data. `0`: no cap. |
| `ADNEK_SOURCE_URL` | `https://github.com/adnek-com/adnek` | no | Where `/source` (Settings › About › Source code) redirects: the source code of the running version (AGPL-3.0 §13). If you run a modified adnek, point it at your modified source (e.g. your fork's tag). The image also ships `/licenses` (LICENSE, NOTICE, third-party licences; served at `/third-party-licenses.txt`). |
| `ADNEK_AUDIT_RETENTION_MONTHS` | `13` | no | How long the audit log keeps events; a daily job (one pod at a time) deletes older ones and drops whole monthly partitions. GDPR requests (`gdpr.*`) and instance-admin actions (`instance.*`) stay at least 36 months (GDPR Art. 5(2) accountability). `0` keeps everything. Instance admins (the first user; more via `adnek user instance-admin --email E --grant`) read the log of every organization under Settings › Instance › Audit log. |

## Abuse limits

The public port is unauthenticated (tracker) and the query API is expensive, so adnek bounds both. The defaults suit
the [sizing tiers](install/README.md#sizing) and the chart's pod limits; tune them like any other env var.

| Variable / setting | Default | What it bounds |
|---|---|---|
| `ADNEK_HTTP_READ_TIMEOUT` | `15s` | Read deadline for request headers and body on the main port (slowloris). Lifted once the body is read, so `/live` (SSE) and `/mcp` keep streaming. |
| `ADNEK_SESSION_MAX_BYTES` | 25 % of the container memory limit; 256 MiB without one | Estimated heap of the in-process session store, in bytes (worker without Valkey). Unset or `0` follows the limit ([Memory](#memory)), so a smaller pod gets a smaller store instead of an OOM kill. When full, the visitors idle the longest are evicted (their next event starts a new visit). Metrics `adnek_session_store_bytes`, `adnek_session_evicted_total`. |
| `ADNEK_COLLECTOR_RATE`, `ADNEK_COLLECTOR_BURST` | `50`, `200` | Token bucket per client address (IPv4 address, IPv6 /64) on the tracking endpoints, in events per second; beyond it `429` (the tracker ignores responses; log importers and SDKs should retry). Visitors behind one corporate NAT or carrier-grade NAT share a bucket: raise it for large single-NAT audiences and for bulk imports from one host, `0` disables it. Events of apps with a `vid` count per install (address and `vid`) with this limit, and together against 20 times it per address ([mobile apps](tracking/mobile-apps.md#retries-and-duplicates)). Counted per collector process; with `ADNEK_VALKEY_URL` across all of them (a fixed window of burst ÷ rate seconds, at least 1 s, holding rate × window events). Needs a correct `ADNEK_TRUSTED_PROXIES`, otherwise all visitors share the proxy's bucket. |
| `ADNEK_INGEST_RATE`, `ADNEK_INGEST_BURST` | `200`, `2000` | Token bucket per ingest token (`Authorization: Bearer adks_…` on [`/api/v1/ingest/events`](tracking/server-side.md#credentials)), in events per second, instead of the per-address bucket: one backend forwards many visitors. Beyond it `429` with `Retry-After`. Requests with a publishable key count per key and client address with `ADNEK_COLLECTOR_RATE`, and all requests of one key together against 20 times it. `0` disables it. Shared through `ADNEK_VALKEY_URL` like the collector bucket. |
| `ADNEK_EXCEPTION_RATE`, `ADNEK_EXCEPTION_BURST` | `50`, `500` | Exception events per second per website or app, after the other checks: a loop on a large site or forged events cannot flood the database. Requests with an ingest token have a bucket of their own, so forged anonymous or publishable-key exceptions cannot crowd out a backend's. Exceptions over it are dropped (`202`, reason `exception_rate` in Settings › Tracking & snippets › Status and `adnek_collector_dropped_total`). `0` disables it. |
| `ADNEK_QUERY_CONCURRENCY_PER_ORG` | `4` | Analytics queries running at once per organization (REST `/api/v1/query`, goals, realtime, MCP `query`). Up to 8 more wait up to 2 s, then get `429` with `Retry-After` (`adnek_query_rejected_total`). `0` disables it. Public dashboards (share links) do not use these slots: all links of an organization share one slot of their own, each link is built once at a time, and its answer is reused for 60 s (10 s when a widget was busy). |
| `ADNEK_QUERY_CONCURRENCY_TOTAL` | `32` | Analytics queries running at once in one process across all organizations, on top of the per-organization limit (same 2 s wait and `429`). Keep it at or below what ClickHouse should run for adnek per api/mcp pod; with the read-only user ClickHouse also enforces `max_concurrent_queries_for_user`. `0` disables it. |
| `ADNEK_WEBHOOK_MAX_PER_HOUR` | `500` | Deliveries of one event webhook (goal reached, orders) within any hour. Goal and order events come from visitors' browsers, so anybody can trigger them; events over the limit are dropped, counted in `adnek_notify_event_deliveries_dropped_total` and shown as one failed row per webhook and hour in its delivery log ("Dropped N events in this hour"). The notifications job sends the outbox round robin across organizations, up to 2 posts per organization at once. `0` disables the limit. |
| Sign-in and abuse limits (built in) | Failed passwords: 5 per account and client address and 30 per client address (IPv6 /64) in 15 min; second factor: 5 tries per sign-in and 10 failures per account and hour; reset and verification mails: 3 per address and 20 per client address per hour; invalid bearer tokens: 100 per client address in 5 min; invitations: 50 per organization per day; OAuth client registration: 10 per client address per hour; public dashboards, organization creation | `429` with `Retry-After` (reset mails: dropped silently). The account owner is emailed after 10 failed passwords in an hour and when the second factor locks a sign-in out after a correct password. Failures from one address never lock the owner out at another. **With `ADNEK_VALKEY_URL`** all api and mcp processes share the counts (hashed keys, no addresses or emails in Valkey); without it each process counts on its own, so N replicas allow N times the value. If Valkey becomes unreachable, the limits fall back to per-process counts (a warning is logged) rather than refusing sign-ins. |
| Allowed hosts (Settings › Privacy, per website or app) | its domain | Events are accepted only when the page URL's host is the domain of the website or app, a subdomain of it, or listed in its allowed hosts (e.g. a staging host). Loopback hosts (`localhost`, `127.0.0.1`, `::1`) are not implicit: they count only when the domain is `localhost` or they are listed. Other events are dropped (`adnek_collector_dropped_total{reason="host"}`). |

## Memory

At start adnek reads the container's memory limit (cgroup v2 `memory.max` or v1 `memory.limit_in_bytes`) and sets the
Go runtime's soft memory limit to 90 % of it, so the garbage collector works harder near the limit instead of the pod
being OOM-killed. A `GOMEMLIMIT` you set yourself wins. Unless `ADNEK_SESSION_MAX_BYTES` is set, the in-memory session
store gets 25 % of the limit (256 MiB when no limit is found, e.g. outside a container). adnek logs the values once at
start (`msg=memory` with `container_limit_bytes`, `go_memory_limit_bytes` and `session_max_bytes`; `0` means no
limit). Set `ADNEK_SESSION_MAX_BYTES` only when the session store should get a different share, e.g. on a worker pod
that does little else.

## Read-only ClickHouse user

With `ADNEK_CLICKHOUSE_READ_URL` the analytics queries (REST, MCP, reports, exports, realtime) run as a ClickHouse user
that can only read the adnek database, under limits it cannot lift; the user of `ADNEK_CLICKHOUSE_URL` keeps inserts,
migrations, rollups and deletions. A bug or a crafted query in the read path then cannot write, drop tables or run
unbounded. adnek checks the read user in `/readyz` (`clickhouse-read`). Its [row policies](#row-policies) also limit
it to the organization each query names.

**Docker Compose** sets it up by default: [`deploy/compose/clickhouse-reader.xml`](../deploy/compose/clickhouse-reader.xml)
is mounted into ClickHouse's `users.d` and creates `adnek_reader` with the password `ADNEK_DB_READER_PASSWORD` (falls
back to `ADNEK_DB_PASSWORD`). Existing installs pick it up with `docker compose up -d` (ClickHouse restarts with the
new mount).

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
`users` (the keys of `clickhouse-reader.xml`). `max_concurrent_queries_for_user` counts every adnek pod together; keep
it above `ADNEK_QUERY_CONCURRENCY_TOTAL` × the number of api/mcp pods, or ClickHouse answers some queries with an error
instead of adnek with `429`.

## Row policies

Every analytics query adnek compiles filters on the organization (`org_id`), the websites and apps it may read, and an
embed token's subject. ClickHouse row policies on the read user enforce the same in the database, as a second line of
defense: a bug that drops one of these filters from a query still cannot read another organization's rows.

adnek sends the tenant of each query as custom settings: `SQL_adnek_org`, `SQL_adnek_sites` (the authorized websites
and apps of report, funnel, path, retention, experiment and property-key queries; empty: every one of the
organization), and for embed tokens `SQL_adnek_subject_key` (the trusted property) and `SQL_adnek_subject`. The
policies show the read user only matching rows; a query without `SQL_adnek_org` reads nothing, and adnek refuses to
send one (it would report no data instead of failing). With a subject, no event carrying another subject's value is
visible (events without the property stay: the visits of the subject's actions include them), and tables that cannot
carry a subject show nothing but visit rows. Only to find the visits a subject shares with another one, which an embed
token's queries leave out, adnek reads their ids as the organization, without the subject. The user of
`ADNEK_CLICKHOUSE_URL` has no policies: inserts, migrations,
rollups, deletions, retention and the data export are unaffected. ClickHouse lets users without a policy read all
rows (`access_control_improvements.users_without_row_policies_can_read_rows`, `true` by default); keep it that way.

The policies guard against mistakes in adnek's SQL. They do not guard against someone who controls the adnek process
or knows the read user's password, who can name any organization; give BI tools [users of their own](bi-tools.md#direct-read-only-clickhouse-access).

**At start** the api and mcp roles check the read user against the table `row_policy_probe` (one row of no
organization). If its policy is in place, they check every table with an `org_id` column too: without an organization
named it must show no row, and with the probe's organization named no row of another one. A table that fails lacks
its policy or has a permissive extra one that lets rows through. Each check reads at most one row and filters on
`org_id`, the first column of every table's sorting key, so it stays cheap on large tables; an empty table passes
until it has rows. The start log names the result:

| Found | Behaviour |
|---|---|
| Policies in place on every table, settings accepted | `clickhouse row policies are active for the read user` (info) |
| No `ADNEK_CLICKHOUSE_READ_URL`, no policies, ClickHouse refuses custom settings, or tables whose rows the checks above see | warning `clickhouse row policies are not in place` with the reason, which lists those tables; adnek runs on its own filters there. With `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true` the start fails instead |
| Policies in place, but ClickHouse refuses custom settings or the policies hide rows of the named organization | the start fails: the read user could read nothing adnek can use |

The policies need ClickHouse 24.10 or later (`getSettingOrDefault`; adnek ships and tests 25.8). Custom settings
need the prefix `SQL_` in the server's `custom_settings_prefixes`. The official image's
`config.xml` sets it; a server configuration of your own needs `<custom_settings_prefixes>SQL_</custom_settings_prefixes>`
in a `config.d` file. The production compose file sets `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true`; set it wherever the
policies are in place, so a lost policy stops adnek instead of going unnoticed.

**Docker Compose**: [`deploy/compose/clickhouse-reader.xml`](../deploy/compose/clickhouse-reader.xml) defines the
policies next to the user. Existing installs: update adnek first, then restart ClickHouse so it reads the new file
(`dc restart clickhouse`; a running container keeps the old file). In that order no report runs against policies
adnek does not know yet, which would show no data.

**Helm, the ClickHouse operator or a managed service**: create them with an administrator account, after the read
user (the same expressions as in `clickhouse-reader.xml`):

```sql
CREATE ROW POLICY adnek_tenant ON adnek.events FOR SELECT USING
  org_id = toUInt32OrZero(getSettingOrDefault('SQL_adnek_org', ''))
  AND (getSettingOrDefault('SQL_adnek_sites', '') = ''
    OR has(arrayMap(x -> toUInt32OrZero(x), splitByChar(',', getSettingOrDefault('SQL_adnek_sites', ''))), site_id))
  AND (getSettingOrDefault('SQL_adnek_subject_key', '') = ''
    OR props[getSettingOrDefault('SQL_adnek_subject_key', '')] IN (getSettingOrDefault('SQL_adnek_subject', ''), ''))
  TO adnek_reader;
CREATE ROW POLICY adnek_tenant ON adnek.visits, adnek.sessions FOR SELECT USING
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
names its policy in the changelog. To take the policies away, drop them (`DROP ROW POLICY adnek_tenant ON …`) or
remove the `<databases>` block of the file, and unset `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES`.

## Without a secret key

adnek starts without `ADNEK_SECRET_KEY` (and without `ADNEK_PSEUDONYM_KEY`), but then:

- **User ids are dropped.** The collector discards every user id (`uid`) it receives, because it can only store
  pseudonyms of them; events are kept without it. Ids dropped this way cannot be recovered later; they are counted in
  `adnek_collector_dropped_total{reason="user_id_no_key"}`.
- **Single sign-on** (OIDC, SAML) is off: its endpoints answer 503, as client secrets are stored encrypted.
- **Notification channels** (Slack, Teams, webhooks) cannot be created or used. Email alerts and reports still work
  with SMTP.
- **The raw data export** to a bucket is unavailable (its secret access key is stored encrypted); the raw events API
  works.
- **Authenticator apps (TOTP) and passkeys** are off. Password sign-in works.
- **Embed tokens** ([embed adnek in your app](api-and-mcp.md#embed-adnek-in-your-app)) cannot be minted (503), as
  they are signed with a key derived from it; embed profiles can still be set up.
- **Links to visits and visitors** stop working after every restart (their key is random per process), and audit
  log id hashes cannot be compared across restarts, so GDPR lookups do not find older audit rows.

adnek logs one warning at start that lists what is off. API tokens and passwords do not depend on the key (they are
stored as hashes). Generate a key with
`openssl rand -base64 32` and keep a copy outside the server; adding it later turns these features on from then on.
The Helm chart refuses to create its Secret without `secrets.secretKey` unless `secrets.allowMissingSecretKey: true`.

## Rotating the secret key

`ADNEK_SECRET_KEY` seals TOTP secrets, SSO client secrets and SAML SP keys, notification channel URLs and webhook
secrets, and the secret access keys of data export buckets. Each sealed value names the key that sealed it (a 4-byte
key id; values from before 2026-12 have none and still open). It also keyed the pseudonyms (user ids, audit ids, visit
links); those move to `ADNEK_PSEUDONYM_KEY` and are never rotated, because ClickHouse stores them.

1. Pin the pseudonyms: `ADNEK_PSEUDONYM_KEY=<current ADNEK_SECRET_KEY>` (once; skip if already set).
2. Set `ADNEK_SECRET_KEY_PREVIOUS=<current key>` and `ADNEK_SECRET_KEY=$(openssl rand -base64 32)`, restart every
   process (new values are sealed with the new key, old ones still open).
3. Run `adnek secrets rotate` (same environment; in Kubernetes as a Job or `kubectl exec`): it re-seals every stored
   secret with the new key in one transaction and prints how many it changed.
4. Remove `ADNEK_SECRET_KEY_PREVIOUS` and restart. Back up the new key; keep the old one until the next database backup
   that contains the re-sealed values has replaced the older ones.

Embed tokens (`adke_…`) are signed with a key derived from `ADNEK_SECRET_KEY`. While `ADNEK_SECRET_KEY_PREVIOUS` is
set, tokens signed with the old key keep working if they were issued before the rotation: the time a server first ran
with the new key, recorded in Postgres, so restarting does not extend it. Tokens live at most 60 minutes, so an hour
after the rotation no token of the old key works, even if the old key leaked. Servers still running with the old key
during a rollout mint tokens the new ones refuse; set `ADNEK_SECRET_KEY_PREVIOUS_UNTIL` to the end of the rollout to
accept those too.

Helm: set the keys as `secrets.pseudonymKey` and `secrets.secretKeyPrevious` (or the keys `ADNEK_PSEUDONYM_KEY` and
`ADNEK_SECRET_KEY_PREVIOUS` in your `existingSecret`), never under `config:`, which renders a plaintext ConfigMap.

## GeoIP (DB-IP Lite)

`ADNEK_GEOIP_PATH` points at an MMDB file; without one, reports have no country, region or city. With
`ADNEK_GEOIP_URL` set to `https://download.db-ip.com/free/dbip-city-lite-{month}.mmdb.gz` and `ADNEK_GEOIP_PATH` to
a writable file, adnek keeps DB-IP's free [IP to City Lite](https://db-ip.com/db/download/ip-to-city-lite) database
current by itself: the worker starts at once without geo, downloads this month's file (else last month's) in the
background, checks that it opens as an MMDB and switches to it without a restart; events enriched before that have no
country, region or city. A failed download is retried every hour. A file is dated the first of its month and replaced
by the next month's once it is 32 days old (the 2nd or 3rd of the month), again without a restart. Each worker
process downloads its own copy (about 130 MB on disk); it needs HTTPS egress to `download.db-ip.com`.
`ADNEK_GEOIP_URL` is ignored while `ADNEK_GEOIP_PATH` is empty.

The compose files (VPS override, Coolify, Dokploy) set both, with the file in the `adnek-data` volume
(`/data/dbip-city-lite.mmdb`); `ADNEK_GEOIP_PATH=` (empty) in `.env` turns geo off. The Helm chart sets both with
`geoip.download.enabled=true` ([Helm guide](install/kubernetes-helm.md#what-the-chart-does)), the file in an
`emptyDir`.

**Attribution is required.** DB-IP Lite is licensed [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/):
show "IP Geolocation by DB-IP (https://db-ip.com)" wherever geo data is displayed (e.g. your instance's imprint or
dashboard footer). MaxMind GeoLite2/GeoIP2 City files work as well: mount the `.mmdb`, point `ADNEK_GEOIP_PATH` at it
and leave `ADNEK_GEOIP_URL` empty (in compose, set it to an empty value in a further override file; the same file
can point it at a mirror instead).

`adnek geoip download --out FILE` does the same download once with the binary alone (the image has no shell): it
keeps a file younger than 32 days, tries this month's file, then last month's, keeps an existing file when both fail,
and checks that the result opens as an MMDB (`--url` for a mirror). From a checkout, `make geoip` saves
`data/geoip/dbip-city-lite.mmdb`; mount the file where `ADNEK_GEOIP_PATH` points.
