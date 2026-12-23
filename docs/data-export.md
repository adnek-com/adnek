# Raw data export

Three ways to get the raw events and visits out of your own ClickHouse, for a warehouse, a data lake or your own joins
with subscription and CRM data. It is for the people who run the instance or own the warehouse.

| Way | For | Needs |
|---|---|---|
| [Daily export to a bucket](#daily-export-to-a-bucket) | Warehouses (BigQuery, Snowflake, Redshift, ClickHouse, DuckDB) | An S3-compatible bucket, `ADNEK_SECRET_KEY`, the permission `org:manage` (owners and admins) |
| [Raw events API](#raw-events-api) | Scripts, backfills, small pipelines | A token with `visits:read` |
| [Direct ClickHouse access](bi-tools.md#direct-read-only-clickhouse-access) | BI tools, ad-hoc SQL (operators) | A read-only ClickHouse user |

For dashboards in Grafana, Metabase or Looker Studio see [BI tools](bi-tools.md).

**Fastest path to a warehouse:** create a bucket and a key with `s3:PutObject` on one prefix, enter them under
**Settings › Organization › Data export**, and wait for the first files: a UTC day is written once it is two hours
over. Then [load the files](#loading-the-files).

## Daily export to a bucket

Once a day the worker writes, for every website and app of the organization, two gzipped
[NDJSON](https://github.com/ndjson/ndjson-spec) files per UTC day:

```
<prefix>/site=<site id>/date=YYYY-MM-DD/events.ndjson.gz   one line per event (the rows of the raw events API)
<prefix>/site=<site id>/date=YYYY-MM-DD/visits.ndjson.gz   one line per visit that started that day
```

The `site=` and `date=` folders are Hive-style partitions; every row also carries `site_id` and its time. Groups
are not exported (their websites and apps are). Files are NDJSON only; every warehouse loads it. The pane has a switch
to pause the export without losing the settings.

**Set it up** under Settings › Organization › Data export (owners and admins, in the browser; saving or removing it asks
you to confirm your sign-in when it is older than 10 minutes, and tokens cannot change it): the S3 endpoint (e.g.
`https://s3.eu-central-1.amazonaws.com`, a MinIO, SeaweedFS, Ceph, Cloudflare R2, Hetzner or Wasabi URL), the bucket, an
optional prefix, the region (empty means `us-east-1`, which most S3-compatible services accept), an access key ID and
its secret. The secret is stored encrypted with `ADNEK_SECRET_KEY` (without the key the export is unavailable) and never
shown again. When SMTP is set up, every owner of the organization is emailed whenever the destination is set up, changed
or removed (who, when, endpoint host and bucket); the audit log records each change either way. Give the key
`s3:PutObject` on the prefix and nothing else; requests are path-style (`<endpoint>/<bucket>/<key>`), signed with AWS
Signature Version 4.

**When:** a UTC day is written once it is two hours over (visits that cross midnight and late events are in), so
yesterday's files appear after 02:00 UTC. A new setup writes the day before it on the next hourly check. A day that is
written is never written again; a failed day is retried every hour for seven days, then skipped. Writing a file again
replaces it, so a retry never duplicates rows. The pane shows the latest file and attempt per website or app, with the
bucket's error when an upload fails (wrong key, missing bucket, no network).

**Visitor IDs.** Without them, events and visits share `visit_id` (random per visit, it identifies nobody), so they
join, but nothing links two visits. **Include visitor IDs** adds `visitor_id` and `user_id` for websites and apps whose
visitor log is on (Settings › General): visitor-level data, so check your legal basis and the
[data inventory](privacy/data-inventory.md) first. `visitor_id` is the stored id as 16 hex digits: with consent the id
the tracker keeps in `adnek_vid` (your backend can read it and join), otherwise the cookieless daily id. `user_id` is
the pseudonym of the id passed to `setUserId` (an HMAC; the raw id never reaches adnek's storage). A GDPR
erasure does not touch files already written: delete them in the bucket too ([Privacy](privacy-and-compliance.md)).

**Network.** The worker connects to the endpoint through the same SSRF guard as webhooks: `https` to public addresses
only. An in-cluster MinIO on a private address or plain `http` needs its host in `ADNEK_EXPORT_ALLOWED_ENDPOINTS`
(for example `minio.storage.svc:9000`) on the worker and api roles; only listed hosts may be private, so organization
admins cannot point the export at other internal services. Loopback, link-local and cloud metadata addresses stay
blocked. On Kubernetes with egress
policies, allow the worker to reach the endpoint ([network traffic](install/kubernetes-helm.md#network-traffic)).

**Size.** Each file is built in memory before it is uploaded: about 100 MB for a million events in a day. Busier
websites need a worker with that much memory to spare.

### Loading the files

```sql
-- ClickHouse (or ClickHouse Cloud): read straight from the bucket
SELECT site_id, toDate(ts) AS day, type, count()
FROM s3('https://s3.eu-central-1.amazonaws.com/my-bucket/adnek/site=*/date=2026-12-*/events.ndjson.gz',
        'ACCESS_KEY', 'SECRET', 'JSONEachRow')
GROUP BY site_id, day, type;

-- DuckDB
INSTALL httpfs; LOAD httpfs;
CREATE SECRET (TYPE s3, KEY_ID 'ACCESS_KEY', SECRET 'SECRET', REGION 'eu-central-1');
SELECT site_id, CAST(ts AS DATE) AS day, count(*)
FROM read_json_auto('s3://my-bucket/adnek/site=*/date=*/events.ndjson.gz') GROUP BY ALL;

-- Snowflake
CREATE STAGE adnek_raw URL = 's3://my-bucket/adnek/' CREDENTIALS = (AWS_KEY_ID = '…' AWS_SECRET_KEY = '…')
  FILE_FORMAT = (TYPE = JSON COMPRESSION = GZIP);
COPY INTO raw_events (doc) FROM (SELECT $1 FROM @adnek_raw) PATTERN = '.*events[.]ndjson[.]gz';
```

BigQuery loads NDJSON with `bq load --source_format=NEWLINE_DELIMITED_JSON` from Cloud Storage, or from the bucket
with the BigQuery Data Transfer Service for Amazon S3.

### Fields

**events.ndjson.gz** (and the raw events API): `id` (event UUID), `site_id`, `ts` (UTC, milliseconds), `visit_id`,
`visitor_id`, `user_id` (both `null` without visitor IDs), `consent`, `type` (`pageview`, `event`, `outlink`,
`download`, `search`, `product_view`, `cart_update`, `order`, `refund`, `form`, `media`, `page_engagement`, `content_impression`,
`content_interaction`, `app_install`, `app_update`, `exception`), `name`, `url`, `path`, `host`, `title`, `referrer`,
`referrer_host`, `channel`, `utm_source`, `utm_medium`, `utm_campaign`, `utm_term`, `utm_content`, `country`, `region`,
`city`, `device_type`, `device_model`, `os`, `os_version`, `browser`, `browser_version`, `screen`, `language`, `value`,
`duration_ms`, `revenue`, `order_id`, `currency`, `app_version`, `app_build`, `platform`, `network_type`, `sdk`, `props` (event properties and
custom dimensions). `revenue` is the grand total of an order, the cart total of a cart update and a negative amount in the website's currency for a `refund` (a refund copies its order's attributes; the refund id is in `props`). Sum `revenue` over orders and refunds for net revenue. Order lines (`ecommerce_items`) are not exported. No IP address or user agent is ever stored, so none is exported.

**visits.ndjson.gz**: `id` (the `visit_id` of its events), `site_id`, `visitor_id` (`null` without visitor IDs),
`start`, `duration` (seconds), `actions`, `pageviews`, `events`, `outlinks`, `downloads`, `orders`, `carts`, `revenue`,
`installs`, `updates`, `exceptions`, `crashes`, `entry_path`, `channel`, `referrer_host`, the `utm_*` fields,
`country`, `region`, `city`, `device_type`, `os`, `browser`, `browser_version`, `screen`, `language`, `app_version`,
`app_build`, `platform`. A visit belongs to the day it started; its events after midnight are in the next day's events
file.

Text fields were sent by visitors of the website or app: treat them as untrusted data in your pipeline.

## Raw events API

`GET /api/v1/sites/{id}/events?from=YYYY-MM-DD&to=YYYY-MM-DD&limit=1000&cursor=…&format=json|ndjson` returns the stored
events of a website or app, oldest first, with the fields above. Days are in the website's time zone (default today),
at most 31 days per request; pages hold up to 10,000 events and are ordered by time and event id, so paging is stable
while new events arrive. `format=json` answers `{"events": […], "next_cursor": "…"}`; `format=ndjson` answers one event
per line and puts the cursor in the `X-adnek-Next-Cursor` header. The last page has no cursor.

It needs `visits:read` and the website's visitor log (like the visits log: `403 visitor_data` otherwise) and returns
`visitor_id` and `user_id`. Every page is audited (`visits.read`, target `raw_events`) and counts against the
organization's query limit (`429` with `Retry-After`).

```sh
# every event of December 1-7 as NDJSON, page by page
url="https://analytics.example.com/api/v1/sites/3/events?from=2026-12-01&to=2026-12-07&limit=10000&format=ndjson"
cursor=""
while :; do
  curl -sS -D headers.txt -H "Authorization: Bearer $ADNEK_TOKEN" "$url${cursor:+&cursor=$cursor}" >> events.ndjson
  cursor=$(grep -i '^x-adnek-next-cursor:' headers.txt | cut -d' ' -f2 | tr -d '\r')
  [ -z "$cursor" ] && break
done
```

The bucket settings have endpoints too: `GET`, `PUT` and `DELETE /api/v1/orgs/{org_id}/data-export` (`org:manage`,
audited as `data_export.saved` and `data_export.deleted`; the secret is write-only).
