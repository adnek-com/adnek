# Operations

Reference for running an instance: health checks, metrics and alerts, what alerts and reports need from the server,
the `adnek` commands, the HTTP surface and a security checklist. Install guides: [Installing adnek](install/README.md).

**Contents:** [Monitoring](#monitoring) · [Alerts and scheduled reports](#alerts-and-scheduled-reports) ·
[Command reference](#command-reference) · [HTTP surface](#http-surface) · [Security checklist](#security-checklist) ·
[Security headers](#security-headers)

## Monitoring

### Health endpoints

| Endpoint | Port | Use |
|---|---|---|
| `GET /healthz` | public (`ADNEK_HTTP_ADDR`) | Liveness: the process serves HTTP. Checks no dependency, so a database outage never restarts pods. |
| `GET /readyz` | public | Readiness: `{"status":"ok","checks":{…}}` or `503`. Checks Postgres, ClickHouse, the read-only ClickHouse user, NATS and Valkey, as the process's roles need them. Error details go only to the log. The compose healthcheck (`/adnek healthcheck`) and the Kubernetes probes use it. |
| `GET /metrics` | internal (`ADNEK_METRICS_ADDR`, `:9090` in containers) | Prometheus metrics. Never publish this port. |

In compose, scrape `/metrics` from a Prometheus container on the same network (`adnek:9090`). For a quick look with
the [compose alias](install/docker-compose-vps.md#production-setup) `dc`:
`dc exec caddy wget -qO- http://adnek:9090/metrics | head`. Never route `:9090` through Caddy.

### Metrics

Besides the Go runtime metrics:

| Metric | What it counts |
|---|---|
| `adnek_collector_events_total{source,result}` | Events the collector received, by tracking endpoint (`source`) and result. |
| `adnek_collector_dropped_total{source,reason}` | Dropped events by reason (`host`, `exception_rate`, `user_id_no_key`, `site_deleted`, bots, consent, …). |
| `adnek_http_request_duration_seconds` | HTTP request duration by route. |
| `adnek_ingest_events_total`, `adnek_ingest_batch_duration_seconds` | Events the worker wrote, and the time per batch. |
| `adnek_ingest_heatmaps_total` | Heatmap batches the worker wrote. |
| `adnek_ingest_duplicate_orders_total` | Orders dropped because the visitor already sent the order id (reloaded thank-you pages). |
| `adnek_ingest_refunds_dropped_total{reason}` | Refunds not booked: `unknown_order`, `duplicate`, `rate` (no exchange rate). |
| `adnek_ingest_unconverted_total` | Amounts stored as 0 because no exchange rate was found for their currency. |
| `adnek_ingest_redelivered_known_total` | Redelivered events dropped because an earlier delivery already wrote them. |
| `adnek_ingest_org_mismatch_total` | Queued events whose organization does not match their website or app: forged queue messages. |
| `adnek_recordings_dropped_total{reason}` | Session recording chunks dropped by the caps: `recording_cap`, `site_day_cap`. |
| `adnek_session_store_bytes`, `adnek_session_evicted_total` | Size of the in-memory session store and visitors evicted from it ([Memory](configuration.md#memory)). |
| `adnek_query_rejected_total` | Analytics queries refused with `429` by the concurrency limits. |
| `adnek_notify_event_deliveries_dropped_total` | Event webhook deliveries dropped by `ADNEK_WEBHOOK_MAX_PER_HOUR`. |
| `adnek_audit_write_failures_total` | Audit events that could not be stored. The audited action still happened (an audit outage does not block sign-ins); the error log names the action and organization. Alert on any increase. |
| `adnek_queue_*` | Queue backlog, see below. |
| `adnek_queue_poison_total`, `adnek_queue_dead_letters_replayed_total` | Messages that failed alone and moved to the dead-letter stream `ADNEK_DEAD_LETTERS`, and those replayed. The worker replays them at every start; `adnek dead-letters --replay` does it on demand (external NATS). A message replayed 3 times is no longer replayed: it stays in the stream until it expires after 30 days or `adnek dead-letters --purge` deletes it. A panic while handling an event counts as a failure, so such an event ends here too. |

### Queue backlog

Accepted events wait in the NATS stream until the worker has written them to ClickHouse. If ClickHouse is down or the
worker stalls, the backlog grows. At the byte limit (`ADNEK_QUEUE_MAX_BYTES`, up to 10 GiB by default) the collector
rejects new events, and messages older than 72 h expire. Each worker polls the stream every 15 s; every worker reports
the same stream, so aggregate with `max`.

| Metric | Meaning |
|---|---|
| `adnek_queue_stream_messages`, `adnek_queue_stream_bytes`, `adnek_queue_stream_max_bytes` | Backlog size and its limit. |
| `adnek_queue_oldest_message_age_seconds` | Age of the oldest waiting event (0 when empty): the ingest lag. |
| `adnek_queue_consumer_pending_messages`, `adnek_queue_consumer_ack_pending_messages` | Not yet delivered, and in flight. |
| `adnek_queue_dead_letter_messages` | Messages waiting in the dead-letter stream. |
| `adnek_queue_backlog_poll_errors_total` | Failed polls; the gauges keep their last value. |

### Alerts

With `prometheusRule.enabled=true` the Helm chart renders these rules as a `PrometheusRule`. Without the chart, copy
the expressions.

| Alert | Expression | On by default |
|---|---|---|
| `AdnekIngestLag` | `max(adnek_queue_oldest_message_age_seconds) > 600` for 10 min (`prometheusRule.lagSeconds`) | yes |
| `AdnekQueueNearlyFull` | `max(adnek_queue_stream_bytes / adnek_queue_stream_max_bytes) > 0.5` for 5 min | yes |
| `AdnekQueueOldMessages` | `max(adnek_queue_oldest_message_age_seconds) > 48 * 3600` (events expire after 72 h) | yes |
| `AdnekQueuePoisonMessages` | `max(adnek_queue_dead_letter_messages) > 0` for 30 min | yes |
| `AdnekTargetDown` | a scraped adnek pod is down for 5 min (needs `serviceMonitor`) | `targetDown.enabled` |
| `AdnekNoAcceptedEvents` | no accepted event in `noEvents.minutes` (30). Only for websites and apps with steady traffic | `noEvents.enabled` |
| `AdnekHighDropRatio` | share of events dropped for host, tracking host, rate limit, exclusions or unsupported input above `dropRatio.ratio` (0.25) over 15 min. Bot, DNT and consent drops are expected and not counted | `dropRatio.enabled` |
| `AdnekQueryRejections` | more than `queryRejections.threshold` (10) queries refused with `429` in 15 min | `queryRejections.enabled` |
| `AdnekIngestOrgMismatch` | any `adnek_ingest_org_mismatch_total` increase: forged queue messages (critical) | `orgMismatch.enabled` |

Also alert on: `/readyz` failing for more than 2 min, disk usage of the ClickHouse volume above 80 %, certificate
errors in the proxy logs, and failed backup jobs.

### Logs

adnek logs JSON to stderr (`ADNEK_LOG_FORMAT=json`): one object per line with `time`, `level`, `msg` and fields. Use
`text` for reading by eye. Logs never contain IP addresses, tokens or full user agents. With compose, cap the Docker
log size in `/etc/docker/daemon.json` (`"log-opts": {"max-size": "50m", "max-file": "5"}`) or ship the logs with your
log agent.

## Alerts and scheduled reports

What the server needs for the alerts, scheduled reports and webhooks that users set up
([Alerts and webhooks](alerts-and-webhooks.md)):

- **The api role runs the notifications job.** Every minute it evaluates alerts whose period ended at least 10
  minutes ago (in the time zone of the website or app), sends scheduled reports whose send hour has passed, and
  delivers the outbox (`notification_deliveries`) with retries. With several api pods, one holds the Postgres advisory
  lock `0x61646e656b6e7466` ("adnekntf") per run and the others skip it, so any number of pods is safe. "Tracking
  stops" alerts are checked every 5 minutes against the latest event of each website and app (one ClickHouse scan per
  organization, cached for a minute).
- **Queries** go through the per-organization limit (`ADNEK_QUERY_CONCURRENCY_PER_ORG`) like the UI's.
- **Email needs SMTP** (`ADNEK_SMTP_URL`, `ADNEK_MAIL_FROM`). Recipients are organization members with a verified
  address who can read every website and app in the message, checked at send time. Free-form addresses are not
  accepted.
- **Notification channels need `ADNEK_SECRET_KEY`**: their URLs and signing secrets are stored encrypted with it.
  Replacing the key without the [rotation procedure](configuration.md#rotating-the-secret-key) breaks existing
  channels ("cannot decrypt").
- **Outbound traffic.** Webhooks, Slack and Teams posts leave from the api pods over `https`, to public addresses only.
  Private, loopback, link-local, CGNAT and NAT64 ranges are refused after DNS resolution, redirects are not followed,
  and the timeout is 10 s. Allow outbound 443 from the api pods to the hooks you use; an internal webhook receiver
  needs a public address.
- **Exchange rates.** The worker downloads the ECB's daily reference rates once per working day (after 15:00 UTC, on
  one pod) over `https` through the same guard. Allow outbound 443 from the worker to `www.ecb.europa.eu`, or set
  `ADNEK_FX_RATES_URL=off`: amounts in other currencies are then converted with the rates built into the binary.
- The delivery log keeps 90 days.

## Command reference

The `adnek` binary is the server and its admin tool. In compose, run commands with
`docker compose exec adnek /adnek …`. On Kubernetes, use `kubectl exec deploy/<release>-api -- /adnek …` (`-all` in
`mode: all`) or a Job. Admin commands act on the database directly and need the same `ADNEK_*` settings as the server.

| Command | What it does |
|---|---|
| `adnek serve [--roles=all\|collector,worker,api,mcp,web]` | Run the server (default: all roles). |
| `adnek migrate` | Apply the Postgres and ClickHouse migrations. |
| `adnek bootstrap --admin-email EMAIL [--name NAME] [--org NAME --site NAME --domain DOMAIN] [--with-token]` | First administrator, optionally with an organization and a website. Prints a one-time setup link (24 h), the website id and the snippet; `--with-token` adds an admin API token, shown once. |
| `adnek bootstrap --org NAME --site NAME --domain DOMAIN` | Organization, website and service token, without a user (scripted setups). Both forms take `--timezone TZ` and `--currency EUR` for the website. |
| `adnek token create --org-id N --name NAME [--scopes stats:read,…] [--expires 90d\|never] [--service-account NAME] [--role admin] [--site-ids 1,2]` | Service token (`adks_`) of a service account, created if missing. |
| `adnek user create --email E --org-id N [--role viewer] [--name NAME]` | Add a user; prints a one-time setup link. |
| `adnek user reset-password --email E` | Print a one-time password reset link (no SMTP needed). |
| `adnek user verify-email --email E` | Mark an address verified. |
| `adnek user instance-admin --email E --grant\|--revoke` | Set or clear the instance-admin flag. |
| `adnek secrets rotate` | Re-seal stored secrets with `ADNEK_SECRET_KEY` after a [key rotation](configuration.md#rotating-the-secret-key). |
| `adnek audit verify [--org N]` | Check the audit log's hash chains ([Audit log integrity](configuration.md#audit-log-integrity)), every organization's and the instance-level one, or one organization's. Prints each chain's event count and head hash, or the first event that was changed, moved or deleted; exit 1 on a break. |
| `adnek dead-letters [--show] [--replay\|--purge]` | Count dead-lettered events; `--show` lists each (sequence, time, subject, replays, last error), `--replay` moves them back into the event stream, `--purge` deletes them (the events are lost). Run it where the worker runs. With `ADNEK_NATS_URL` it talks to NATS; with embedded NATS it asks the running server on `ADNEK_METRICS_ADDR` (loopback only, e.g. `docker compose exec adnek /adnek dead-letters --show`), and `--replay` is a restart. |
| `adnek repair-sessions --from YYYY-MM-DD [--to YYYY-MM-DD]` | Rebuild the visit rows of closed UTC days from the events and recompute their rollups. It also applies the rule that passive events never start a visit: visits an earlier release opened for time on page, a product view, content impression, form or media event alone ("0 s · 0 actions" in the visits log) are removed, their events kept without a visit ([visits](tracking/README.md#visits-log-and-visitor-profiles)). |
| `adnek geoip download [--out FILE] [--url URL]` | Download the DB-IP City Lite database once ([GeoIP](configuration.md#geoip-db-ip-lite)). |
| `adnek mcp --stdio` | MCP over stdin and stdout for a local AI client. The caller is the token in `ADNEK_TOKEN`. |
| `adnek openapi [--out FILE]` | Print the OpenAPI 3.1 spec. |
| `adnek healthcheck` | Exit 0 when `/readyz` on `ADNEK_HTTP_ADDR` is ready (the image has no shell or curl). |
| `adnek version` | Print the version. |

The same binary is a client for the REST API of any instance: `adnek login`, `logout`, `sites`, `query`, `export`,
`goals`, `annotate`, `realtime` and `import-logs` (server access logs, [Server log import](tracking/server-logs.md)).
See [Command-line client](api.md#command-line-client-adnek-cli).

## HTTP surface

Everything public is on one port (`ADNEK_HTTP_ADDR`, default `:8080`):

| Path | Serves |
|---|---|
| `/adnek.js`, `/api/event` and the other collector paths | Tracker and collector |
| `/api/v1/*`, `/api/docs` | REST API and its reference |
| `/mcp`, `/mcp/readonly`, `/mcp/embed` | MCP for AI clients |
| `/oauth/*`, `/.well-known/oauth-*` | OAuth for MCP clients |
| `/healthz`, `/readyz` | Health |
| `/` | Web UI |

Prometheus `/metrics` and Caddy's `/internal/tls-allowed` are on the internal port (`ADNEK_METRICS_ADDR`, loopback
`127.0.0.1:9090` by default, `:9090` in the compose files and the Helm chart). Never publish it.

**Host separation.** The host of `ADNEK_BASE_URL` and `ADNEK_ADMIN_HOSTS` serve everything above. The tracking hosts
of websites and apps serve only the collector paths and answer 404 for the rest
([multi-domain tracking](tracking/multi-domain.md)). `ADNEK_STRICT_HOSTS=true` answers 404 on every other host name.

**Search engines and probes.** The UI answers with `X-Robots-Tag: noindex, nofollow`, and `/robots.txt` disallows
everything. Paths that are no client route (anything unknown under `/.well-known/`, `/metrics`, `/debug`, `/internal`,
and file-like paths without a built file) get a plain 404 instead of the app. `/.well-known/security.txt` (RFC 9116,
`Expires` one year after start) points to the project's vulnerability reporting.

## Security checklist

- [ ] `.env` is `chmod 600` and not in git. `ADNEK_DB_PASSWORD` and `ADNEK_SECRET_KEY` are random and unique to this
  instance.
- [ ] `ADNEK_SECRET_KEY` is backed up separately from the database backups (and `ADNEK_PSEUDONYM_KEY`, once set).
- [ ] Postgres: the app may switch to the role `adnek_app` (migration 00042), and the role `adnek_system` owns the
  lookups that run before a request knows its organization (00044). adnek creates both when the migrating user has
  `CREATEROLE`. On managed Postgres, create them yourself and make the app user a member (CloudNativePG:
  [managed roles](install/kubernetes-helm.md#cloudnativepg-and-the-row-level-security-roles)); the next
  `adnek migrate` finishes the setup. Without them, row-level security binds the app user itself, which then must not
  be a superuser or have `BYPASSRLS`. adnek logs a warning at start when row-level security is not fully enforced.
- [ ] Analytics queries run as the read-only ClickHouse user with [row policies](configuration.md#row-policies), and
  `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true`.
- [ ] Only ports 22, 80 and 443 are open on the server (cloud firewall or `ufw`). adnek, Postgres and ClickHouse
  publish no ports.
- [ ] `ADNEK_TRUSTED_PROXIES` lists only your own proxies: the compose network, plus CDN or first-party proxy ranges if
  any. On Kubernetes the ingress controller's pod CIDR, never `10.0.0.0/8`.
- [ ] Kubernetes: NATS and Valkey require a password (or TLS client certificates), and a NetworkPolicy admits only the
  adnek pods ([Helm guide](install/kubernetes-helm.md#ingress-and-datastore-security)).
- [ ] The allowed hosts of each website and app (Settings › Privacy) cover every host it is served from (staging, apps
  on other domains).
- [ ] `ADNEK_VERSION` is pinned, and the image signature is verified on upgrade (`cosign verify`,
  [deploy/README.md › Versioning](../deploy/README.md#versioning)).
- [ ] The bootstrap admin token is in a password manager. Day-to-day tokens have the narrowest scope (`stats:read` for
  AI clients).
- [ ] Daily backups run, are copied off the host, and a restore has been tested.
- [ ] Docker log size is capped, and host OS updates are automatic (`unattended-upgrades`).
- [ ] The proxy does not strip the built-in [security headers](#security-headers).
- [ ] Privacy defaults are reviewed per website and app (retention, DNT, IP storage, excluded parameters), and the
  opt-out widget is on your privacy page.
- [ ] DB-IP attribution is shown if location data is on.

## Security headers

Every response of the main port carries:

| Header | Value |
|---|---|
| `Content-Security-Policy` | `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'` |
| `X-Content-Type-Options` | `nosniff` |
| `Referrer-Policy` | `same-origin` (not `no-referrer`: that would send `Origin: null` on same-origin POSTs) |
| `Permissions-Policy` | `camera=(), microphone=(), geolocation=(), payment=(), usb=()` (WebAuthn stays allowed) |
| `Strict-Transport-Security` | `max-age=31536000`, only when `ADNEK_BASE_URL` starts with `https://` |

`style-src` allows `'unsafe-inline'` because dialogs inject a `<style>` element for scroll locking and chart tooltips
render HTML with `style` attributes. Scripts stay restricted to the own origin, so injected markup cannot run code.
`/api/docs` sets its own CSP, because it loads the API reference renderer from unpkg. The tracker endpoints send
`Access-Control-Allow-Origin: *` and no `Cross-Origin-Resource-Policy`, so websites on any origin can load `/adnek.js`
and post to `/api/event`.
