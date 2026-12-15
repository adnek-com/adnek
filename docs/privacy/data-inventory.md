# Data inventory: what adnek reads, sends and stores

Field by field: what the tracker reads on the visitor's device, what reaches the server, and what is stored per event.
Use it for your privacy notice, your record of processing activities and your data protection impact assessment.
**This is not legal advice**; the legal-basis column at the end names what is commonly relied on, not what applies
to your setup. Check with your data protection officer. Drafting aids built on this page (notice wording per mode,
Art. 30 entry, processor checklist, data-subject requests across websites and apps): [Privacy templates](templates.md).

This page follows the tracker, the collector and the ClickHouse schema of the release you run.
Settings: [Privacy and compliance](../privacy-and-compliance.md).

## 1. Device access by mode

"Device access" means reading or writing information on the visitor's device (cookies, `localStorage`, browser
APIs that describe the device). What a browser sends with every request anyway (IP address, user agent,
`Accept-Language`, and in Chromium the low-entropy `Sec-CH-UA`, `Sec-CH-UA-Mobile` and `Sec-CH-UA-Platform`
headers) is listed separately; the tracker does not read it.

| Mode | The tracker reads | The tracker stores |
|---|---|---|
| **Cookieless**: `data-cookieless="true"` (consent mode *cookieless*, CNIL preset), or any website before `adnek('consent', true)` on the current page (consent mode *optional*, Standard and Strict EU presets) | Nothing from the device: no cookie, no `localStorage`, no screen size, no `navigator.language`, no client hints | Nothing |
| **Opt-out** (any mode, when the visitor clicks the opt-out) | Nothing | Nothing on the page's origin. The tracking host sets its own cookie `adnek_ignore=1` (13 months), on the visitor's request; the browser sends it with later requests to the tracking host, and the collector drops them |
| **Consented**: after `adnek('consent', true)` on the page (consent mode *optional* or *required*) | `adnek_vid` (`localStorage`, or a cookie on `data-cookie-domain`), screen size, `navigator.language`; with `data-hints="true"` the high-entropy client hints `platformVersion` and `model` | `adnek_vid`: a random 64-bit id, `localStorage` of the page's origin, or with `data-cookie-domain` a first-party cookie (SameSite=Lax, Secure, 393 days) |
| **Required, before consent** (`data-require-consent="true"`) | Nothing | Nothing. Events wait in the page's memory (at most 30) and are dropped on refusal |

Also in every mode, in the page's memory only and never stored on the device: the page URL, title and referrer
(what the event describes), the page's visibility and the time of the last input (for engaged time and the
heartbeat), with `data-vitals="true"` the browser's performance timings (Web Vitals), with `data-forms="true"` which
form fields get focus and input (never their values) and with `data-media="true"` the playback state of videos and audio.
Turn the heartbeat off with `data-heartbeat="0"` (Behavior feature off), Web Vitals with the Performance feature and
forms and media with their features, if your assessment treats them as device access. With the Heatmaps feature, a
sampled page load also reads the pointer position, the clicked element's place in the page structure and the scroll
position (never text or form input), sent without any id ([heatmaps](../tracking/heatmaps.md#privacy)).

**Session recordings** (feature Recordings, `data-recordings` in the snippet; [details](../tracking/recordings.md)):
only after `adnek('consent', true)`, the tracker loads `adnek-rec.js`, which reads the page's DOM, scroll positions
and pointer movements (input values and, by default, all text masked in the browser before anything is sent) and
stores the tab's recording id and sample decision in `sessionStorage` (`adnek_rec`, deleted when the tab closes).
The uploads are stored as recording chunks (compressed, in ClickHouse or an S3-compatible bucket) with the visit's
`session_id` and `visitor_id`, deleted after `ADNEK_RECORDINGS_RETENTION_DAYS`.

Why screen size and language count: both come from browser APIs that describe the device, and a broad reading of
the ePrivacy rules (EDPB Guidelines 2/2023 on the technical scope of Art. 5(3)) covers such reads, not only cookies.
So without consent the tracker sends neither. The language of a cookieless event comes from the `Accept-Language`
header the browser sends with every request; the screen dimension stays empty for cookieless visits.

## 2. What is stored per event

Table `events` (ClickHouse), one row per action. `visit-level` fields are the same for every event of a visit: the
worker copies them from the visit's first event.

| Column | Content | Source and rules |
|---|---|---|
| `org_id`, `site_id` | Organization and website or app | Tenancy |
| `ts` | Time the collector received the event (UTC, ms) | Server clock |
| `event_id` | Random id of the row (UUIDv7) | Collector |
| `session_id` | Random id of the visit | Ingest worker |
| `visitor_id` | 64-bit visitor id | Cookieless: `HMAC-SHA256(daily salt, site_id, IP, user agent)`, salt rotated daily and deleted after a few days, so it cannot be linked across days or reversed to an IP. Consented: the random `adnek_vid` from the browser. Consent mode *cookieless*: always the hash |
| `user_id` | Keyed hash of the user id your website or app passes, or empty | Only with consent, the switch *Keep user IDs* and `ADNEK_SECRET_KEY`; HMAC-SHA256 per website or app (per organization with user IDs shared across websites and apps). The raw id is never stored |
| `type` | `pageview`, `event`, `outlink`, `download`, `search`, `page_engagement`, `content_impression`, `content_interaction`, `form`, `media`, `product_view`, `cart_update`, `order`, `refund`, `app_install`, `app_update`, `exception` | Tracker, app SDK, or your backend for refunds |
| `name` | Event name; target URL of an outlink or download (sensitive parameters stripped); page id of an engagement report | Tracker |
| `url`, `path`, `host` | Page URL (at most 2048 characters) and its path and host | Sensitive query parameters (`email`, `token`, `password`, …) are stripped, then the website's [URL rewrite rules](../privacy-and-compliance.md#privacy-defaults) mask ids in paths, before storage |
| `title` | Page title (at most 512 characters) | Tracker |
| `referrer`, `referrer_host` | Referring URL and host (visit-level) | Sensitive parameters stripped; internal referrers (the website's own domains) are dropped |
| `channel` | `direct`, `search`, `social`, `ai_assistant`, `campaign`, `email`, `other_websites` (visit-level; reports show `own_websites` instead when the referrer is another website of the organization) | Derived from referrer and campaign parameters |
| `utm_source`, `utm_medium`, `utm_campaign`, `utm_term`, `utm_content` | Campaign parameters of the visit's first page URL (visit-level) | URL |
| `entry_path` | Path of the visit's first page (visit-level) | URL |
| `country`, `region`, `city` | Location as text (visit-level) | GeoIP lookup of the anonymised IP (IPv4 /24, IPv6 /48); cut to the website's location detail setting; empty with *Don't process IP addresses*. The IP itself is never stored |
| `device_type`, `os`, `os_version`, `browser`, `browser_version`, `device_model` | Device description (visit-level) | Parsed from the user agent and the client-hint headers; the high-entropy hints (`os_version` of Windows 11, `device_model` of Android) only with `data-hints="true"` and consent. The user agent itself is never stored |
| `screen` | Screen size such as `1920x1080` (visit-level) | Only with consent |
| `language` | Browser language such as `de-DE` (visit-level) | With consent `navigator.language`, otherwise the first tag of `Accept-Language` |
| `ai_agent` | Host of an AI agent that loaded the page for a person (`chatgpt.com`), or empty | The request's `Signature-Agent` header (signed AI agents); not visit-level |
| `sdk` | The tracker or SDK and its version that sent the event, such as `web/0.0.2` or `flutter/0.1.1`, or empty | Sent by the tracker (`sdk`) or an app SDK (`app.sdk`); kept only as `<name>/<version>` (at most 32 characters); describes the software, not the visitor or device; not visit-level |
| `app_version`, `app_build`, `platform`, `network_type` | App version and build, platform, and for apps the connection type (`wifi`, `cellular`, `ethernet`, `other`, `offline`) | App SDKs; empty for websites |
| `value` | Number the website sent with an event | Tracker |
| `duration_ms` | Engaged (visible) time of a page | `page_engagement` events |
| `props` | Custom properties the website sent (at most 30 per event), plus adnek's own: internal search (`search`, `search_cat`, `search_count`), content tracking (`content_*`), form and media analytics (`action`, `last`, `f.<field>`, `progress`, `mid`, `kind`, `title`, `length`, `pauses`, `seeks`: field names and timings, never field values), Web Vitals (`lcp`, `inp`, `cls`, `fcp`, `ttfb`), `status=404` | What the website or app sends; see [properties](#4-properties-and-personal-data) |
| `consent` | 1 with consent, else 0 | Tracker; forced to 0 in consent mode *cookieless* |
| `revenue`, `revenue_subtotal`, `revenue_tax`, `revenue_shipping`, `revenue_discount`, `order_id`, `currency` | Ecommerce totals; a `refund` row carries the refunded amount as negative revenue and its refund id as a property | `order`, `cart_update` and `refund` events |

Table `ecommerce_items`: one row per product of a product view, cart or order (`sku`, `name`, `category`,
`price`, `quantity`, `order_id`, `currency`), with the event's `session_id` and time. Table `visits`: one row per
visit and day, aggregated from `events` (start, end, counts, and the visit-level fields above). Rollup tables hold
daily aggregates without visitor ids. Table `heatmaps`: counts per website, page URL (no query), device class and
hour of clicks (CSS selector, position), mouse cells and scroll reach steps, without any visitor, visit or user id
([heatmaps](../tracking/heatmaps.md#privacy)).

Table `bot_hits`: one row per request of a bot (crawler, AI fetcher, link preview, monitor, script) seen by the tracker
or in an imported server log: time, website, the bot's name (product token such as `GPTBot`) and category, host,
path, response status when known and the source (`tracker`, `log`, `cloudfront`, `cloudflare`). No IP address, user
agent, query string, visitor or visit id. Kept 13 months, or shorter with the website's retention; deleted with the website.
People's requests in imported server logs become ordinary `events` rows (above) with the log line's time; their IP
address is hashed and anonymised in the collector like a tracker request's ([log import](../tracking/server-logs.md)).

Never stored: the IP address (raw or anonymised), the user agent, client hints, cookies of any kind, the raw user id,
the cookieless id of a consented request (used by the worker to continue a visit that began before consent, then
discarded).

Retention: the website's setting (default 25 months), then deleted daily. A deleted website or app stays in the trash for 30 days with all its data, then is deleted for good. Backups keep rows until they expire.

## 3. Legal basis by mode

Commonly relied on; not legal advice. "Device access" refers to Art. 5(3) of the ePrivacy Directive and its national
laws (in Germany § 25 TDDDG).

| Mode | Device access | Basis for the processing (GDPR) | Your part |
|---|---|---|---|
| Cookieless (`data-cookieless`, CNIL preset) | None. The opt-out cookie is set only on the visitor's request, which is commonly treated as strictly necessary | Legitimate interest, Art. 6(1)(f) | Privacy notice (purpose, basis, retention, the opt-out link). Check with your DPO whether your setup needs consent |
| Optional, before consent (Standard, Strict EU) | None, as above | Legitimate interest, Art. 6(1)(f) | As above |
| Optional, after consent | `adnek_vid`, screen size, language, client hints with `data-hints`: needs consent | Consent, Art. 6(1)(a), for the persistent id and what it links | Call `adnek('consent', true)` only after the visitor agreed, on every page load; `adnek('consent', false)` on withdrawal |
| Required (`data-require-consent`) | Nothing before consent; afterwards as above | Consent, Art. 6(1)(a) | Visitors who decline are not counted at all |
| User IDs | Only sent with consent | Consent, or the contract with a signed-in customer; assess | Pass a pseudonymous key, never an e-mail address; name it in the notice |
| Recognize visitors across websites and apps | Cookieless sharing: none. Consented sharing: as consented | Same controller only; Art. 6(1)(f) for cookieless sharing, consent for consented sharing | Name the combination in the notice ([recognize visitors across websites and apps](../privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps)) |

## 4. Properties and personal data

Custom properties (`props`) are stored as sent. adnek strips sensitive URL parameters but cannot recognise personal
data in a property value. Rules:

- **Never** put e-mail addresses, names, phone numbers, postal addresses or free text typed by visitors into event
  names, URLs or properties.
- A **pseudonymous customer key** (your internal customer number or a hash of it, such as `props.customer_id =
  c-42`) is allowed on consented events. It is still personal data: name it in your notice, and the GDPR tools find
  it ([Privacy and compliance › GDPR tools](../privacy-and-compliance.md#4-gdpr-tools-data-subject-requests)). For
  signed-in visitors prefer `adnek('setUserId', …)`, which stores only a keyed hash.
- **Not with the CNIL preset**: the exemption requires that the statistics are not cross-referenced with other
  processing, and a customer key exists to do exactly that.

## 5. Where stored data can leave adnek

Only paths you set up. Each belongs in your record of processing as a recipient.

| Path | What leaves | Settings |
|---|---|---|
| [Daily raw data export](../data-export.md) | Every event and visit as files in your own bucket; `visitor_id` and `user_id` only with *Include visitor IDs* | Settings › Organization › Data export |
| [Raw events API](../data-export.md#raw-events-api) | Events with `visitor_id` and `user_id`, for tokens with `visits:read` | API token scopes |
| [BI tools](../bi-tools.md) | Aggregates through the query API, or raw rows through a read-only ClickHouse user | Token scope `stats:read`, ClickHouse user |
| AI clients over MCP | Query results within the connection's permissions | Settings › Organization › AI access; [data classes](../privacy-and-compliance.md#keeping-data-from-ai-clients) |
| Notification channels, webhooks, scheduled reports | The figures or events you configure | Settings › Alerts, Webhooks |
