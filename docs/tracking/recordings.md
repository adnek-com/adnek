# Session recordings

A session recording replays what a visitor saw and did on a website: pages, scrolling, mouse movement and clicks,
with every input value masked. adnek records only visitors who **consented**, and only a sampled share of them.
Recordings are **visitor-level data**: only people with the visitor data permission see them, and every view is
recorded in the audit log.

Websites only: apps are not recorded.

## Turn recordings on

1. **Settings › Features › Recordings**: switch it on. While it is off the collector drops every upload, so turning it
   off stops storing recordings at once.
2. **Settings › Privacy › Session recordings**: choose the share of consented visits to record (default 10 %) and
   whether page text shows (default: masked).
3. **Settings › Tracking**: copy the snippet again. It now carries `data-recordings="<percent>"` (and
   `data-recordings-text="true"` when page text shows). The sample rate and text setting reach the browser only
   through the snippet.
4. Your consent banner calls `adnek('consent', true)` once the visitor agrees, as for persistent visitor ids
   ([consent managers](consent-managers.md)). Recordings belong in the same consent purpose as statistics with a
   persistent id, or in one of their own: then call `adnek('consent', true)` only when both are granted.

The tracker loads the recorder (`adnek-rec.js`, about 62 KB gzip, from next to `adnek.js`) only after consent and only
when the snippet asks for recordings. The recorder then decides once per browser tab whether the tab is in the sample;
a sampled tab is recorded across its page loads until the visit ends (29 minutes without activity), the visitor
withdraws consent or opts out, or the recording reaches its size cap.

The npm package (`@adnek/tracker`) does not record; use the snippet on pages you want recorded.

## When nothing is recorded

| Situation | Why |
|---|---|
| No consent on this page | Recordings need consent in every consent mode. |
| Consent mode **Cookieless only** (the CNIL exemption preset) | Consent is ignored there, so nothing is ever recorded, even with the feature on: a recording is personal data and needs consent, and a cookieless website asks for none. Settings › Features and the Recordings page say so; choose another consent mode in Settings › Privacy to record. |
| **Strict EU** preset | Recorded only after explicit consent, like every persistent id. |
| The browser sends Do Not Track or Global Privacy Control | The recorder never starts, whatever the website's Do Not Track setting. |
| The browser lacks `CompressionStream` | Older browsers are not recorded. |
| The visitor opted out | The collector drops every upload. |
| The tab is not in the sample | Sampling holds for the tab, so a visit is recorded whole or not at all. |

## What is masked

- **Input values** are always masked: text fields, text areas, selects, passwords, everything a visitor types. Key
  presses are not recorded.
- **Page text** is replaced by asterisks of the same length, unless **Show page text** is on.
- **`data-adnek-mask`** (or the class `adnek-mask`) keeps an element's text masked even with page text shown, e.g. an
  account name or an order summary.
- **`data-adnek-block`** (or the class `adnek-block`) leaves an element out entirely: the replay shows an empty box of
  its size. Use it for anything that must never be seen, e.g. a payment iframe container or a chat widget.
- Never recorded: canvas content, fonts, network requests and their bodies, console output.

```html
<section data-adnek-mask>Signed in as Jane Doe</section>
<div data-adnek-block id="card-form"></div>
```

Attributes such as link targets, image addresses and placeholders stay as they are on the page; keep personal data
out of URLs. The recording's page loads keep the page address without its query string; the page URL listed with the
recording is stripped like any tracked URL (the usual credential parameters, the website's excluded parameters and URL
rules). URL rules do not rewrite the paths inside the recording.

## Watching recordings

**Behavior › Recordings** lists the recordings that started in the selected range, newest first, with their length,
pages, source, location and device. The range, filters and segments select by the visit, so `device_type == mobile`
or a segment of buyers works as in the visits log; **Minimum length** and **Minimum pages** narrow the list further.
A visit in the **Visits log** links to its recording below its actions.

The player skips inactivity by default, plays at 1×, 2×, 4× or 8×, and marks page loads on the timeline; the page
list beside it jumps to a page. Images and web fonts of the recorded website are not loaded by the player (the UI only
loads resources from adnek itself), so they show as empty areas.

## Storage, limits and retention

Uploads are gzip-compressed rrweb events: the page's first snapshot at once, then every 5 seconds, in parts of at most
60 KB. When the page is hidden or left, the rest goes out immediately (gzip without compression, up to 48 KB), so a page
left within seconds is still in the recording. They are stored

- in an **S3-compatible bucket** when `ADNEK_RECORDINGS_S3_ENDPOINT` is set (AWS S3, MinIO, Cloudflare R2, Ceph …;
  path-style addressing), under `recordings/<organization>/<site>/<recording>/`, with only their metadata in
  ClickHouse; or
- in **ClickHouse** (table `recording_chunks`) without a bucket. That is fine for a few thousand recordings a day;
  with more, configure a bucket so ClickHouse keeps only small rows.

| Limit | Default | Setting |
|---|---|---|
| Retention | 30 days (1–180) | `ADNEK_RECORDINGS_RETENTION_DAYS` |
| Size of one recording, compressed | 10 MB | `ADNEK_RECORDINGS_MAX_MB` |
| Size per website and UTC day, compressed | 1024 MB | `ADNEK_RECORDINGS_SITE_DAY_MB` |
| One upload part | 60 KB (collector body limit 64 KB) | – |
| Uploads per client address | 64 KB per second, 2 MB at once (beyond: `429`, the recorder stops) | – |
| Played back per recording, uncompressed | 128 MB (later uploads are not played) | – |

Uploads over a cap are dropped (`adnek_recordings_dropped_total`); the rest of the recording still plays. The
retention job deletes older recordings every hour, objects first. With a bucket you may add a lifecycle rule on the
prefix `recordings/` that expires objects a few days after the retention period as a safety net.

**GDPR erasure** (Settings › GDPR tools) deletes a visitor's recordings with their visits, objects first; deleting a
website deletes all its recordings. Proxies in front of the collector must forward `/api/rec` (or `/r` on a tracking
host) next to `/api/event`.

## API and MCP

- `GET /api/v1/sites/{id}/recordings` lists recordings (filters, `segment_id`, `min_duration`, `min_pages`, paging)
  and `GET /api/v1/sites/{id}/recordings/{recording_id}` returns one, both with `visits:read`
  ([API](../api.md)). A visit (`GET …/visits/{visit_id}`) lists its `recording_ids`.
- The recorded events (`…/recordings/{recording_id}/events`) are served to the web UI's signed-in session only, never
  to API tokens.
- MCP `list_recordings` returns the same metadata, never the recording itself, so an AI client can point you to
  recordings worth watching.
