# Operations

Monitoring, alert delivery and a security checklist for a running instance. Install guides:
[Docker Compose](install/docker-compose-vps.md), [Kubernetes](install/kubernetes-helm.md).

## Monitoring

| Endpoint | Where | Use |
|---|---|---|
| `GET /healthz` | public port | Liveness: the process serves HTTP. |
| `GET /readyz` | public port | Readiness: `{"status":"ok","checks":{…}}` or `503`; checks Postgres, ClickHouse, NATS (and Valkey) per role. Error details are only logged. Used by the compose healthcheck (`/adnek healthcheck`) and Kubernetes probes. |
| `GET /metrics` | `:9090`, internal only | Prometheus. Key series: `adnek_collector_events_total{source,result}`, `adnek_collector_dropped_total{source,reason}` (`source` = the tracking endpoint), HTTP request duration by route, ingest batch metrics, queue backlog (below), session store `adnek_session_store_bytes` / `adnek_session_evicted_total`, `adnek_query_rejected_total`, `adnek_queue_poison_total` (poison messages moved to the dead-letter stream `ADNEK_DEAD_LETTERS`; replayed at every worker start, or with `adnek dead-letters --replay` on external NATS), `adnek_queue_dead_letters_replayed_total`, `adnek_ingest_redelivered_known_total`, `adnek_ingest_org_mismatch_total`, Go runtime. |

In compose, scrape it from a Prometheus container attached to the same network (`adnek:9090`), or temporarily (with the
[compose alias](install/docker-compose-vps.md#production-setup) `dc`):
`dc exec caddy wget -qO- http://adnek:9090/metrics | head`. Never route `:9090` through Caddy.

Logs are JSON on stderr (`ADNEK_LOG_FORMAT=json`, one object per line with `time`, `level`, `msg` and fields; `text`
for humans). They never contain IPs, tokens or full user agents. With compose, cap the Docker log size in
`/etc/docker/daemon.json` (`"log-opts": {"max-size": "50m", "max-file": "5"}`) or ship them with your log agent.

Alert on: `/readyz` failing for > 2 min, `rate(adnek_collector_events_total{result="accepted"}[15m]) == 0` during
business hours, disk usage of the ClickHouse volume > 80 %, certificate errors in Caddy logs, backup job failures.

**Queue backlog.** Accepted events wait in the NATS stream until the worker has written them to ClickHouse. If
ClickHouse is down or the worker stalls, the backlog grows: at the byte limit (`ADNEK_QUEUE_MAX_BYTES`, `adnek_queue_stream_max_bytes`; default up to 10 GiB) the collector rejects new
events, and messages older than 72 h expire. Each worker polls the stream every 15 s (aggregate with `max`, every
worker reports the same stream):

| Series | Meaning |
|---|---|
| `adnek_queue_stream_messages`, `adnek_queue_stream_bytes`, `adnek_queue_stream_max_bytes` | Backlog size and its limit. |
| `adnek_queue_oldest_message_age_seconds` | Age of the oldest waiting event (0 when empty): the ingest lag. |
| `adnek_queue_consumer_pending_messages`, `adnek_queue_consumer_ack_pending_messages` | Not yet delivered / in flight. |
| `adnek_queue_dead_letter_messages` | Poison messages waiting for replay. |
| `adnek_queue_backlog_poll_errors_total` | Failed polls (the gauges keep their last value). |

Example Prometheus rules (the Helm chart renders them as a `PrometheusRule` with `prometheusRule.enabled=true`):

```yaml
- alert: AdnekIngestLag
  expr: max(adnek_queue_oldest_message_age_seconds) > 600
  for: 10m
  annotations: {summary: "Events wait > 10 min for ClickHouse: check the worker and ClickHouse"}
- alert: AdnekQueueNearlyFull
  expr: max(adnek_queue_stream_bytes / adnek_queue_stream_max_bytes) > 0.5
  for: 5m
  annotations: {summary: "Event backlog above half the stream limit; at 100 % the collector rejects events"}
- alert: AdnekQueueOldMessages
  expr: max(adnek_queue_oldest_message_age_seconds) > 48 * 3600
  annotations: {summary: "Backlog older than 48 h; events expire after 72 h"}
```

The chart's `PrometheusRule` also has opt-in alerts on scrape targets down (`up`), no accepted events
(`adnek_collector_events_total{result="accepted"}`), the share of dropped events
(`adnek_collector_dropped_total`), rejected queries (`adnek_query_rejected_total`) and forged queue messages
(`adnek_ingest_org_mismatch_total`): [Helm guide › What the chart does](install/kubernetes-helm.md#what-the-chart-does).

## Alerts and scheduled reports

What the server needs for the alerts, scheduled reports and webhooks users set up in the UI
([API and MCP › Alerts and webhooks](api-and-mcp.md#alerts-and-webhooks)):


- The **api** role runs the notifications job: every minute it evaluates alerts whose period ended at least 10
  minutes ago (time zone of the website or app), sends scheduled reports whose send hour has passed, and delivers the outbox
  (`notification_deliveries`) with retries. With several api pods one holds the Postgres advisory lock
  `0x61646e656b6e7466` ("adnekntf") per run; the others skip it, so any number of pods is safe. "Tracking stops"
  alerts are checked every 5 minutes against the latest event of each website and app (one ClickHouse scan per org, cached for a
  minute).
- Queries run through the per-org query limit (`ADNEK_QUERY_CONCURRENCY_PER_ORG`) like the UI's.
- **Email needs SMTP** (`ADNEK_SMTP_URL`, `ADNEK_MAIL_FROM`). Recipients are org members with a verified address
  who can read every website and app in the message, checked at send time; free-form addresses are not accepted.
- **Notification channels need `ADNEK_SECRET_KEY`**: URLs and signing secrets are stored encrypted with it. Replacing the key without the
  [rotation procedure](configuration.md#rotating-the-secret-key) makes existing channels fail ("cannot decrypt").
- **Egress:** webhooks, Slack and Teams posts leave from the api pods over `https` to public addresses only (private,
  loopback, link-local, CGNAT and NAT64 ranges are refused after DNS resolution, redirects are not followed, 10 s
  timeout). Allow outbound 443 from the api pods to the hooks you use; an internal webhook receiver must be reachable
  under a public address.
- **Exchange rates:** the worker downloads the ECB's daily reference rates once per working day (after 15:00 UTC, one pod)
  over `https` through the same guard. Allow outbound 443 from the worker pods to `www.ecb.europa.eu`, or set
  `ADNEK_FX_RATES_URL=off`: orders in other currencies are then converted with the rates embedded in the binary.
- The delivery log keeps 90 days.

## Command reference

The `adnek` binary is the server and its admin tool. In compose, run commands with
`docker compose exec adnek /adnek …`; on Kubernetes with `kubectl exec deploy/<release>-api -- /adnek …` or as a Job.

```
adnek serve [--roles=all|collector,worker,api,mcp,web]   run the server (default: all roles)
adnek migrate                                            apply Postgres + ClickHouse migrations
adnek bootstrap --admin-email EMAIL [--name NAME] [--org NAME --site NAME --domain DOMAIN] [--with-token]
                                                         first admin (+ org, website); prints a one-time setup link
adnek bootstrap --org NAME --site NAME --domain DOMAIN   org + website + service token, no user (scripted setups)
                                                         both: [--timezone TZ] [--currency EUR] for the website
adnek token create --org-id N --name NAME [--scopes stats:read,...] [--expires 90d|never] [--service-account NAME]
                   [--role admin] [--site-ids 1,2]       service token (adks_) of a service account (created if missing)
adnek user create --email E --org-id N [--role viewer]   add a user; prints a one-time setup link
adnek user reset-password --email E                      print a one-time password reset link (no SMTP needed)
adnek user verify-email --email E                        mark an address verified
adnek user instance-admin --email E --grant|--revoke     set or clear the instance-admin flag
adnek secrets rotate                                     re-encrypt stored secrets after rotating ADNEK_SECRET_KEY
adnek dead-letters [--replay]                            list (or replay) dead-lettered events (external NATS)
adnek repair-sessions --from DAY [--to DAY]              rebuild visit rows of closed UTC days from the events
adnek openapi [--out FILE]                               print the OpenAPI 3.1 spec
adnek healthcheck                                        exit 0 when /readyz on ADNEK_HTTP_ADDR is ready
adnek version
```

The same binary is also a client for the REST API of any instance (`adnek login`, `query`, `export`, `annotate`, …):
[API and MCP › Command-line client](api-and-mcp.md#command-line-client-adnek-cli).

The HTTP surface is one port (`ADNEK_HTTP_ADDR`, default `:8080`): `/api/event`, `/adnek.js`
(collector), `/api/v1/*` and `/api/docs` (REST), `/mcp` (MCP), `/` (UI), `/healthz`, `/readyz`. Prometheus
`/metrics` is on a separate internal port (`ADNEK_METRICS_ADDR`: loopback `127.0.0.1:9090` by default, `:9090` in the
compose files and the Helm chart) that must never be published.

## Security checklist

- [ ] `.env` is `chmod 600`, not in git; `ADNEK_DB_PASSWORD` and `ADNEK_SECRET_KEY` are random and unique to this instance.
- [ ] `ADNEK_SECRET_KEY` is backed up separately from the database backups (and `ADNEK_PSEUDONYM_KEY` once set).
- [ ] Postgres: the app may switch to the role `adnek_app` (migration 00042), and the role `adnek_system` owns the
  lookups that run before a request knows its organization (00044). adnek creates both when the migrating user has
  `CREATEROLE`; on managed Postgres create them yourself and make the app user a member (CloudNativePG:
  [managed roles](install/kubernetes-helm.md#cloudnativepg-and-the-row-level-security-roles)): the next
  `adnek migrate` finishes the setup. Without them row-level security binds the app user itself, which then must not
  be a superuser or have `BYPASSRLS`. adnek logs a warning at startup when row-level security is not fully enforced.
- [ ] Only ports 22, 80 and 443 are open on the VM (cloud firewall or `ufw`); adnek, Postgres and ClickHouse publish no ports.
- [ ] `ADNEK_TRUSTED_PROXIES` lists only your own proxies (compose network, plus CDN/first-party proxy ranges if any; on Kubernetes the ingress controller's pod CIDR, never `10.0.0.0/8`).
- [ ] Kubernetes: NATS and Valkey require a password (or TLS client certs) and a NetworkPolicy admits only adnek pods ([Helm guide](install/kubernetes-helm.md#ingress-and-datastore-security)).
- [ ] The allowed hosts of each website and app (Settings › Privacy) cover every host it is served from (staging, apps on other domains).
- [ ] `ADNEK_VERSION` is pinned; image signature verified on upgrade (`cosign verify`, see the release notes).
- [ ] The bootstrap admin token is stored in a password manager; day-to-day tokens have the narrowest scope (`stats:read` for MCP/AI clients).
- [ ] Daily backups run, are copied off the host and a restore has been tested.
- [ ] Docker log size is capped; host OS updates are automatic (`unattended-upgrades`).
- [ ] The UI is served with the built-in security headers (CSP `script-src 'self'`, `frame-ancestors 'none'`, `Referrer-Policy: same-origin`, `Permissions-Policy`, HSTS). Do not strip them in the proxy.
- [ ] Privacy defaults reviewed per website and app (retention, DNT, IP storage, excluded parameters) and the opt-out widget is on your privacy page.
- [ ] DB-IP attribution is shown if geo data is enabled.

## Security headers

Every response of the main port carries:

| Header | Value |
|---|---|
| `Content-Security-Policy` | `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'` |
| `X-Content-Type-Options` | `nosniff` |
| `Referrer-Policy` | `same-origin` (not `no-referrer`: that would send `Origin: null` on same-origin POSTs) |
| `Permissions-Policy` | `camera=(), microphone=(), geolocation=(), payment=(), usb=()` (WebAuthn stays allowed) |
| `Strict-Transport-Security` | `max-age=31536000`, only when `ADNEK_BASE_URL` starts with `https://` |

`style-src` allows `'unsafe-inline'` because Radix dialogs inject a `<style>` element for scroll locking and
ECharts tooltips render HTML with `style` attributes; scripts stay restricted to the own origin, so injected markup
cannot run code. `/api/docs` sets its own CSP (it loads the API reference renderer from unpkg). The tracker
endpoints keep `Access-Control-Allow-Origin: *` and no `Cross-Origin-Resource-Policy` is sent, so websites on any
origin can load `/adnek.js` and post to `/api/event`.

The UI also answers `X-Robots-Tag: noindex, nofollow` and `/robots.txt` with `Disallow: /`. Paths that are no client
route (anything unknown under `/.well-known/`, `/metrics`, `/debug`, `/internal`, and file-like paths without a built
file) are a plain 404 instead of the app, and `/.well-known/security.txt` (RFC 9116, `Expires` one year after start)
points to the project's vulnerability reporting. Tracking hosts keep serving only the collector paths.
