# Server log import

adnek reads the access logs of nginx, Apache and CloudFront. Every request in a log becomes one of two things:

- a **bot hit** when a bot made it (crawlers, AI bots, link previews, monitors, scripts): the source of the
  [Bots and AI traffic reports](bots-and-ai.md) for all the bots that never run the tracker;
- a **pageview** with the time of the log line when a person made it: history from before adnek, or analytics for a
  website without the tracker. Turn this off with `--pageviews=false` when the website runs the tracker, or every
  visit counts twice.

Importing the same log again adds nothing: each line has a stable id (a hash of the line, or CloudFront's request id),
and stored lines are skipped.

## Import a log

You need a token with the `ingest:write` scope: a service token (Settings › Organization › Service accounts) or
`adnek token create --org-id 1 --name logs --scopes ingest:write`. Then, from any machine:

```sh
export ADNEK_URL=https://analytics.example.com ADNEK_TOKEN=adks_…
adnek import-logs --site 3 /var/log/nginx/access.log
adnek import-logs --site 3 /var/log/nginx/access.log.2.gz          # gzip is read as is
zcat /var/log/nginx/access.log.*.gz | adnek import-logs --site 3 -    # several files through stdin
adnek import-logs --site 3 --pageviews=false access.log              # bots only: the website runs the tracker
```

The command prints how many lines became pageviews and bot hits and why the others were skipped. It sends the log in
chunks of 4 MiB and retries a chunk on `503` and `429`; start an interrupted import again: lines already stored are skipped.

| Flag | Meaning |
|---|---|
| `--site ID` | The website. Without it, each line goes to the website whose domain (or allowed host) matches the host in the line, among the websites the token may ingest into; lines without a host need `--site` |
| `--format` | `auto` (default: CloudFront if the log starts with `#Version`/`#Fields`, else combined, else common), `combined`, `common`, `vhost_combined`, `cloudfront`, or your own format string (below) |
| `--pageviews=false` | Only bot hits; people's requests are skipped (reason `people`) |
| `--scheme` | `https` (default) or `http`, for page URLs when the log does not say |
| `--exclude` | More path prefixes that are never pageviews, comma-separated, e.g. `/admin/,/internal/` |

### Formats

- `combined`: nginx's default and Apache's `combined`: `$remote_addr - $remote_user [$time_local] "$request" $status
  $body_bytes_sent "$http_referer" "$http_user_agent"`.
- `common`: the same without referrer and user agent. Without a user agent, every request counts as a bot (`no_ua`),
  so a common log only yields bot hits.
- `vhost_combined`: Apache's `%v:%p` in front of `combined`, so one log can hold several websites.
- A custom format: copy your nginx `log_format` (variables such as `$remote_addr`, `$time_local`, `$time_iso8601`,
  `$request`, `$status`, `$http_referer`, `$http_user_agent`, `$host`, `$http_x_forwarded_for`) or your Apache
  `LogFormat` (`%h`, `%t`, `%r`, `%>s`, `%{Referer}i`, `%{User-Agent}i`, `%v`, `%{Host}i`, …). Other variables are
  read and ignored; fields after the last variable may follow. With `$http_x_forwarded_for` the first address of the
  list counts as the client.

  ```sh
  adnek import-logs --site 3 --format '$remote_addr [$time_iso8601] $host "$request" $status "$http_user_agent" "$http_x_forwarded_for"' access.log
  ```

### What counts as a pageview

A person's request becomes a pageview when it is a `GET` answered with `2xx` or `304`, and it is not a static file
(`.css`, `.js`, images, fonts, media, archives), not a robots/sitemap/feed/JSON/PDF file and not under `/api/`,
`/wp-json/`, `/_next/` or the tracker's own paths. Everything else is skipped and counted by reason (`static`,
`not_pageview`, `excluded` for the website's IP and user-agent exclusions, `consent` in consent mode *required*,
`retention` for lines older than the website's retention, `unknown_host`, `invalid`, `future`, `too_long`). A log sent
with `site=` for a website in the trash is answered `202`, every line skipped as `site_deleted`.

Bot requests become bot hits whatever their method and status (a crawler's 404s are worth seeing), except static files.

### Privacy

The log's IP addresses are processed only in adnek's collector, exactly like a tracker request's: hashed into the
cookieless visitor id and anonymised (IPv4 /24, IPv6 /48) for the location; neither is stored, and bot hits keep no
address at all. The visitor id's salt is derived from the daily salt of the upload day and the line's day, so visitor
ids change every day, as with cookieless tracking, and cannot be recomputed from the log once the daily salt is
deleted. The website's privacy settings apply: stripped URL parameters, IP and user-agent exclusions, *Don't process
IP addresses*, consent mode *required* (a log carries no consent, so no pageviews are imported).

### Limits

- **Visits are rebuilt from the log.** Pageviews of one visitor (same address and user agent on one day) within the
  session timeout form a visit. Import a website's logs in time order; a line more than the timeout before a visit
  imported earlier starts a visit of its own. Logs of several servers behind one load balancer are best merged first.
- An import that runs across midnight UTC (or imports of one day on two upload days) gives the same visitor a new id,
  which can split a visit at that point.
- With the in-memory session store (one worker), visits of imported days can split when live tracking is processed at
  the same time; import during a quiet hour or use Valkey for sessions.
- Logs know no page titles, screen sizes, languages, events or consent: reports by title stay empty for imported
  days, and only path goals can match.
- An origin server's log misses pages served from a CDN cache; use the CDN's log ([CloudFront](#cloudfront),
  [Cloudflare](cloudflare.md)).
- Two identical lines (same second, address, request and user agent) count once.

## REST API

`POST /api/v1/ingest/logs` takes the log as the request body (plain text or gzip, at most 256 MiB per request) with
`Authorization: Bearer <token with ingest:write>`. Query parameters: `site`, `format`, `pageviews` (default `true`),
`scheme`, `exclude`, as for the command. It answers with the summary:

```json
{"lines": 1200, "pageviews": 830, "bot_hits": 210, "skipped": {"static": 140, "not_pageview": 20}}
```

`401` without a valid token, `403` when the token lacks `ingest:write` on the website, `404` for an unknown website,
`400` for an unknown format, `503` when the queue is unavailable (send the log again).

## CloudFront

CloudFront standard logs (W3C, legacy or standard logging v2 with the W3C format) are imported the same way; adnek
reads the columns from the `#Fields` line, takes the viewer's host from `x-host-header`, the address from `c-ip` (or
`x-forwarded-for`) and CloudFront's request id as the line id:

```sh
aws s3 cp s3://my-logs/cloudfront/E2ABC.2026-12-01-10.0a1b2c3d.gz - | adnek import-logs --site 3 --format cloudfront -
aws s3 sync s3://my-logs/cloudfront/ ./cf && zcat ./cf/*.gz | adnek import-logs --site 3 --format cloudfront -
```

JSON and Parquet output of standard logging v2 are not supported. CloudFront **real-time logs** (Kinesis Data Streams)
are out of scope: adnek has no Kinesis consumer.

## Routing

The endpoint is served by the collector role, on the admin host only. The compose stack's Caddy forwards it with the
rest; the Helm chart's Ingress routes `/api/v1/ingest/logs` and `/api/v1/ingest/cloudflare` to the collector. An
ingress controller with a body size limit (ingress-nginx: 1 MiB by default) needs a higher one for these paths, e.g.
`nginx.ingress.kubernetes.io/proxy-body-size: 64m`.
