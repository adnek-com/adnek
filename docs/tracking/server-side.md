# Server-side tracking (HTTP API)

Send events from your backend, or from any client, to **`POST /api/v1/ingest/events`**: a JSON object, or an array
of 1–50 objects. The browser tracker's endpoint `POST /api/event` is the same handler without a credential; it stays
as it is, so existing snippets, SDKs and the examples below keep working. Move to the versioned path whenever it
suits you. Additive fields never change the version.

## Credentials

The versioned endpoint takes one of three credentials, checked in this order:

| | Ingest token | Publishable key | None |
|---|---|---|---|
| For | Your backends | Browsers, single-page apps, hybrid and native apps | Anything, as with `/api/event` |
| Looks like | `adks_…` (a service token with `ingest:write`) | `adkw_…` | |
| Sent as | `Authorization: Bearer adks_…` only | the body field `key` or the query parameter `?key=adkw_…` | |
| Where it may live | Server secrets only | Public code: page source, app binary | |
| Extra fields | `ip`, `ua`, `dnt`, `route`; `vid`, `consent`, `uid` and `ts` [as sent](#ingest-token-backends) | none | none |
| Host check | Skipped: `url` may be any `http(s)` URL, e.g. your API host | As for `/api/event`, plus optional allowed origins per key | As for `/api/event` |
| Rate limit | Per token: `ADNEK_INGEST_RATE` / `ADNEK_INGEST_BURST` | Per client address and key, plus a ceiling per key | Per client address |

A credential that is unknown, revoked or expired, or a token without `ingest:write` for the website or app, is
answered with `401` and nothing is stored. Revoking a token or key takes effect on every collector within 30 seconds.
<!-- verify: 401 (not 403) for a token lacking ingest:write on the site; 401 for an unknown/revoked publishable key -->

### Ingest token (backends)

A service token with the permission `ingest:write`, limited to the websites and apps it sends for. Create it under
Settings › Organization › Service accounts or with
`adnek token create --org-id 1 --name "Shop backend" --scopes ingest:write --site-ids 1`
([API tokens](../sso-and-users.md#api-tokens-and-ai-clients)); it is shown once. Send it only in the `Authorization`
header, never in the body or the URL, so it stays out of logs. <!-- verify: UI path for ingest tokens (design mentions "Organization › Tokens") -->

Because the token is trusted, the backend may set what a browser could not:

| Field | Type | Notes |
|---|---|---|
| `ip` | string | The visitor's IP address. The collector anonymises it as for every event and never stores it. Without it, your server's address counts. |
| `ua` | string | The visitor's `User-Agent`. It feeds the visitor id, device and browser reports and the [bot filter](README.md#bot-filtering). Without it, the request's own user agent counts. |
| `dnt` | bool | `true` when the visitor sent `DNT: 1` or `Sec-GPC: 1`; then the website's Do Not Track setting applies. |
| `route` | string | Exceptions only: the route template, e.g. `/orders/{id}`, up to 200 characters ([error tracking](errors.md#backends)). |
| `vid`, `consent` | string, bool | A consented visitor id the page passed to your backend ([linking errors to visits](errors.md#link-backend-errors-to-the-visit)). The website's consent mode applies to `consent`. |
| `uid` | string | A user id, kept with consent and *Keep user IDs* as from the browser. |
| `ts` | integer | The event's time in Unix milliseconds, up to 24 hours back, taken as sent (no `sent` correction). |

The collector skips the host check for token requests, so events from an API host or a job runner are accepted.
Default rate limit: 200 events per second per token, burst 2,000.
<!-- verify: ADNEK_INGEST_RATE / ADNEK_INGEST_BURST defaults 200 / 2000; fallback to the request UA when `ua` is missing; `ip` without trusted-proxy config -->

### Publishable key (browsers and apps)

A publishable key (`adkw_…`) belongs to one website or app. It is **no secret**: it sits in your page source or app
binary and anyone can read it. What it adds over the website id:

- **It cannot be guessed.** Website ids are small numbers; a key has to be read from your page first. Together with
  the switch [Accept events without a key](#accept-events-without-a-key) turned off, events sent blindly to
  `site=1…n` are dropped.
- **Revoke and rotate** without touching the website id: revoke a key copied into a spam script, or run an old and a
  new key side by side while an app update ships.
- **Per integration:** name one key per snippet, app or partner widget; each shows when it was last used.
- **Allowed origins:** a key can be limited to origins such as `https://www.example.com`. Browsers set the `Origin`
  header themselves and pages cannot forge it, so other websites cannot send with your key. Requests with another
  origin are dropped with the reason `key_origin`. <!-- verify: requests without an Origin header (apps, servers) are accepted by a key with allowed origins -->

Send it in the body (`"key": "adkw_…"`) or in the URL (`/api/v1/ingest/events?key=adkw_…`). A custom header would
force a CORS preflight, and `sendBeacon` cannot set headers. With a key, IP address and user agent come from the
request, `ts` is accepted within 24 hours with the `sent` correction, and `vid` only under the usual consent rules:
exactly as on `/api/event`. Rate limit: the normal collector limit per client address and key, and at most 20 times
that limit per key. <!-- verify: for a batch, `key` on every event or only on the first; `?key=` is the recommended form for batches -->

Manage keys under Settings › Tracking & snippets (create, name, allowed origins, revoke, last used) or through the
API, with `config:write`; creating, changing and revoking a key is written to the audit log:

| Operation | Endpoint |
|---|---|
| List | `GET /api/v1/sites/{id}/keys` (`sites:read`) |
| Create | `POST /api/v1/sites/{id}/keys` with `{"name": "Website", "allowed_origins": ["https://www.example.com"]}`: the key object and the key itself, shown once |
| Change | `PATCH /api/v1/sites/{id}/keys/{key_id}` with `name` and/or `allowed_origins` |
| Revoke | `DELETE /api/v1/sites/{id}/keys/{key_id}` |

A key object is `{id, name, last4, allowed_origins, created_at, created_by, last_used_at, revoked_at}`. Ingest tokens
are never managed here, and neither keys nor tokens are available through MCP.

### Accept events without a key

The setting **Accept events without a key** (default on; API `accept_without_key` in
`PATCH /api/v1/sites/{id}/privacy`) decides whether events without a token or key are accepted, on
`/api/v1/ingest/events` and on `/api/event` alike. Off, they are dropped with the reason `no_key`. Turn it off only
when every client of the website or app sends a key or a token: a snippet, SDK or backend without one stops counting.
The browser snippet sends a key when its `data-api` points at the versioned path:
`data-api="https://analytics.example.com/api/v1/ingest/events?key=adkw_…"`.
<!-- verify: UI location of the switch (Tracking & snippets vs Privacy); tracker works with data-api pointing at /api/v1/ingest/events?key= (debug parameter, opt-out widget URL) — or a dedicated data-key attribute -->

## Fields

| Field | Type | Notes |
|---|---|---|
| `site` | number | required: the id of the website or app (`site_id`), must exist |
| `type` | string | One of the [event types](#event-types) |
| `url` | string | required, absolute `http(s)` URL, max 2048 (`app://` for [apps](mobile-apps.md)) |
| `name` | string | `event`: 1–200 characters. `outlink`/`download`: the target `http(s)` URL. `exception`: the exception type. Ignored for pageviews. |
| `ref` | string | referrer URL, max 2048 |
| `title` | string | max 512 characters |
| `value` | number | |
| `props` | object | max 30 string values (rules in [custom events](README.md#custom-events-values-and-properties)) |
| `screen` | string | `1920x1080` |
| `lang` | string | max 35, e.g. `de-DE` |
| `consent`, `vid` | bool, string | `vid` (16 lowercase hex characters) replaces the cookieless id when `consent` is `true` |
| `uid` | string | user id, max 200, kept only with consent ([user IDs](README.md#tracking-extensions)) |
| `eid` | string | optional client event id, a random UUID v4 kept per event: a retry is stored once (after 30 s only with a client `ts`, [retries and duplicates](mobile-apps.md#retries-and-duplicates)) |
| `ts`, `sent` | integer | client time of the event and of sending, Unix milliseconds ([app fields](mobile-apps.md#wire-protocol-v1-for-sdk-authors)); events older than 24 hours are dropped (`stale`) |
| `release`, `env` | string | the version of your code (≤ 64) and the environment (≤ 32, lower-case `a-z0-9_-`); accepted on every event, kept on exceptions ([releases](errors.md#releases-and-environments)) |
| `key` | string | a [publishable key](#publishable-key-browsers-and-apps) |
| `ip`, `ua`, `dnt`, `route` | | with an [ingest token](#ingest-token-backends) only |

### Event types

| `type` | Payload | Documented in |
|---|---|---|
| `pageview` | `url`, `title`, `ref`; may carry one product item | [tracking](README.md#the-snippet) |
| `event` | `name`, optional `value` and `props`; subscription events are `event`s | [custom events](README.md#custom-events-values-and-properties), [subscriptions](subscriptions.md) |
| `outlink`, `download` | `name` = the target URL | [outlinks and downloads](README.md#outlinks-and-downloads) |
| `search` | `props.search` (the keyword, required), `props.search_cat`, `props.search_count` | [internal search](README.md#tracking-extensions) |
| `page_engagement` | `engaged` (visible time in ms, up to 30 minutes), `name` (the tracker's page id), `props.scroll` and Web Vitals (`lcp`, `inp`, `fcp`, `ttfb`, `cls`) | sent by the tracker; rarely useful from a server |
| `content_impression`, `content_interaction` | `props.content_name` (required), `props.content_piece`, `props.content_target` | [content tracking](README.md#tracking-extensions) |
| `product_view`, `cart_update`, `order`, `refund` | items, totals, `order_id`, `currency` | [ecommerce](README.md#ecommerce-product-views-carts-and-orders), [refunds](README.md#refunds) |
| `app_install`, `app_update` | `app` context | [apps](mobile-apps.md) |
| `exception` | `name`, `props.message`, `props.fatal`, `stack` | [error tracking](errors.md) |

## Responses

| Status | Meaning |
|---|---|
| `202` | Accepted, also for events dropped on purpose (bots, exclusions, Do Not Track, `no_key`, `key_origin`, `exception_rate`, …; see [troubleshooting](README.md#troubleshooting)) |
| `400` | Invalid payload or unknown website or app (`application/problem+json` with a `detail`; when single events are invalid, the member `invalid` lists each as `{"index": <position in the request>, "detail": "…"}`, so a client can drop those and resend the rest; the batch is rejected as a whole) |
| `401` | Unknown, revoked or expired token or key, or a token without `ingest:write` for the website or app |
| `413` | Body over 64 KiB: split the batch |
| `429` | Rate limit: wait for `Retry-After` seconds |
| `503` | Queue unavailable: retry with backoff |

Drop reasons of this endpoint, next to the general ones (Settings › Tracking & snippets › Status,
`adnek_collector_dropped_total{reason}`): **no_key** (an event without token or key while *Accept events without a
key* is off), **key_origin** (a key with allowed origins, sent from another origin) and **exception_rate** (more
exceptions per second than the website's limit `ADNEK_EXCEPTION_RATE`, [error tracking](errors.md#limits)).

## Rules for server-side events

- **Forward the visitor's user agent:** as `ua` with a token, otherwise as the `User-Agent` header. It feeds the
  visitor id, device and browser reports. The [bot filter](README.md#bot-filtering) drops an empty agent and the
  default agents of HTTP libraries and tools (`curl`, `wget`, `python-requests`, `Go-http-client`, `okhttp`, `axios`,
  `node-fetch`, …) as bots; agents starting with `adnek-` (the app SDKs) are never treated as bots. Settings ›
  Tracking & snippets › Status shows the drops per website or app by reason.
- **Forward the visitor's IP:** as `ip` with a token. Without a token, send it as `X-Forwarded-For` and add your
  backend's IP to `ADNEK_TRUSTED_PROXIES`. Otherwise all events share your server's IP. Without either, events are
  still accepted.
- Forward `DNT` / `Sec-GPC` if you want the visitor's signal respected: as `"dnt": true` with a token, otherwise as
  the headers themselves.

## Examples without a credential

These post to `/api/event`; `/api/v1/ingest/events` takes the same bodies.

### curl

```sh
curl -i https://analytics.example.com/api/event \
  -H 'Content-Type: application/json' \
  -A 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36' \
  -H 'X-Forwarded-For: 203.0.113.7' \
  -d '{"site":1,"type":"event","name":"invoice_paid","url":"https://example.com/billing","value":99,"props":{"plan":"pro"}}'
```

### Node.js (18+)

```js
export async function trackEvent(req, name, { value, props } = {}) {
  const res = await fetch('https://analytics.example.com/api/event', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'User-Agent': req.headers['user-agent'] ?? '',
      'X-Forwarded-For': req.socket.remoteAddress ?? '',
    },
    body: JSON.stringify({ site: 1, type: 'event', name, url: `https://example.com${req.url}`, value, props }),
  })
  if (res.status !== 202) console.warn('adnek', res.status, await res.text())
}
```

### Python (requests)

```python
import requests

def track_event(request, name, value=None, props=None):
    r = requests.post(
        "https://analytics.example.com/api/event",
        json={"site": 1, "type": "event", "name": name, "url": request.url, "value": value, "props": props},
        headers={
            "User-Agent": request.headers.get("User-Agent", ""),
            "X-Forwarded-For": request.remote_addr or "",
        },
        timeout=3,
    )
    if r.status_code != 202:
        print("adnek", r.status_code, r.text)
```

`requests` would otherwise send `python-requests/x.y` as user agent, which is dropped as a bot.
`None` values are sent as `null`; a missing value is stored as 0.

### PHP

```php
function adnek_track(string $name, array $props = [], ?float $value = null): void {
    $body = json_encode(array_filter([
        'site' => 1, 'type' => 'event', 'name' => $name,
        'url' => 'https://example.com' . $_SERVER['REQUEST_URI'],
        'value' => $value, 'props' => $props ?: null,
    ], fn($v) => $v !== null));
    $ch = curl_init('https://analytics.example.com/api/event');
    curl_setopt_array($ch, [
        CURLOPT_POST => true,
        CURLOPT_POSTFIELDS => $body,
        CURLOPT_RETURNTRANSFER => true,
        CURLOPT_TIMEOUT => 3,
        CURLOPT_HTTPHEADER => [
            'Content-Type: application/json',
            'User-Agent: ' . ($_SERVER['HTTP_USER_AGENT'] ?? ''),
            'X-Forwarded-For: ' . $_SERVER['REMOTE_ADDR'],
        ],
    ]);
    curl_exec($ch);
    if (curl_getinfo($ch, CURLINFO_RESPONSE_CODE) !== 202) error_log('adnek: ' . curl_getinfo($ch, CURLINFO_RESPONSE_CODE));
    curl_close($ch);
}
```

## Examples with an ingest token

The token goes into the `Authorization` header; the visitor's IP address and user agent go into the body. Keep the
token in an environment variable (`ADNEK_INGEST_TOKEN` here), never in code.

### curl

```sh
curl -i https://analytics.example.com/api/v1/ingest/events \
  -H "Authorization: Bearer $ADNEK_INGEST_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"event","name":"invoice_paid","url":"https://api.example.com/billing","value":99,"props":{"plan":"pro"},
       "ip":"203.0.113.7","ua":"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"}'
```

### Node.js (18+)

```js
export async function trackEvent(req, name, { value, props } = {}) {
  const res = await fetch('https://analytics.example.com/api/v1/ingest/events', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${process.env.ADNEK_INGEST_TOKEN}` },
    body: JSON.stringify({
      site: 1, type: 'event', name, value, props,
      url: `https://example.com${req.url}`,
      ip: req.socket.remoteAddress, ua: req.headers['user-agent'],
    }),
    signal: AbortSignal.timeout(2000),
  })
  if (res.status !== 202) console.warn('adnek', res.status, await res.text())
}
```

### Python (requests)

```python
import os, requests

def track_event(request, name, value=None, props=None):
    r = requests.post(
        "https://analytics.example.com/api/v1/ingest/events",
        json={"site": 1, "type": "event", "name": name, "url": request.url, "value": value, "props": props,
              "ip": request.remote_addr, "ua": request.headers.get("User-Agent", "")},
        headers={"Authorization": "Bearer " + os.environ["ADNEK_INGEST_TOKEN"]},
        timeout=2,
    )
    if r.status_code != 202:
        print("adnek", r.status_code, r.text)
```

### PHP

```php
function adnek_track(string $name, array $props = [], ?float $value = null): void {
    $body = json_encode(array_filter([
        'site' => 1, 'type' => 'event', 'name' => $name,
        'url' => 'https://example.com' . $_SERVER['REQUEST_URI'],
        'value' => $value, 'props' => $props ?: null,
        'ip' => $_SERVER['REMOTE_ADDR'] ?? null, 'ua' => $_SERVER['HTTP_USER_AGENT'] ?? null,
    ], fn($v) => $v !== null));
    $ch = curl_init('https://analytics.example.com/api/v1/ingest/events');
    curl_setopt_array($ch, [
        CURLOPT_POST => true,
        CURLOPT_POSTFIELDS => $body,
        CURLOPT_RETURNTRANSFER => true,
        CURLOPT_TIMEOUT => 2,
        CURLOPT_HTTPHEADER => ['Content-Type: application/json', 'Authorization: Bearer ' . getenv('ADNEK_INGEST_TOKEN')],
    ]);
    curl_exec($ch);
    if (curl_getinfo($ch, CURLINFO_RESPONSE_CODE) !== 202) error_log('adnek: ' . curl_getinfo($ch, CURLINFO_RESPONSE_CODE));
    curl_close($ch);
}
```

Errors from your backend use the same endpoint and token: [error tracking › backends](errors.md#backends).
