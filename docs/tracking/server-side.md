# Server-side tracking (HTTP API)

Use this page when events happen on your server (a payment, a signup confirmed by e-mail, a refund, an error) or when
you write your own client. Send them to `POST /api/v1/ingest/events`: a JSON object, or an array of 1–50 objects.
`POST /api/event` is the same endpoint without token support and stays available for every existing snippet.

The fastest path is an [ingest token](#with-an-ingest-token) and one of the examples below. The [fields](#fields)
and responses are listed at the end; the OpenAPI spec (`/api/openapi.json`, operation `ingestEvents`) carries the full
schema.

## Credentials

The collector checks credentials against its in-memory list of websites and apps; a new or revoked key or token takes effect within
`ADNEK_SITE_REFRESH_INTERVAL` (default 30 s) on every collector, at once on the process that made the change.

| Credential | How | For | What it changes |
|---|---|---|---|
| Ingest token | `Authorization: Bearer adks_…`: a service token with the permission `ingest:write` on the event's website or app (Settings › Organization › Service accounts). `/api/v1/ingest/events` only. | Backends. Never put it into a page or an app. | No host check (`url` may be any `http(s)` URL, e.g. an API host). Visitor overrides `ip`, `ua`, `dnt` and, on exceptions, `route`. `ts` is taken as is (no `sent` correction). Exceptions get `props.source = "server"`. Server properties (`props` keys starting with `srv_`, e.g. `srv_customer_id`) are accepted only with it, so they can scope [embed tokens](../mcp-embed.md). Rate limit per token (`ADNEK_INGEST_RATE`, `ADNEK_INGEST_BURST`). |
| Publishable key | Body field `key` per event, or `?key=adkw_…` in the request URL for every event (a body `key` overrides it). Both paths. | Browsers, SPAs, apps: the key is public. | Belongs to one website or app; several can be active (rotation with overlap). Optional allowed origins: a browser `Origin` outside the list is dropped (reason `key_origin`); requests without `Origin` (apps, servers) pass. Rate limit per key and client address, plus 20 times that per key. |
| None | – | Existing snippets | As always: host check, request address and user agent. |

Keys are managed under Settings › Tracking & snippets or with `GET`/`POST /api/v1/sites/{id}/keys` and
`PATCH`/`DELETE /api/v1/sites/{id}/keys/{key_id}`; the key itself is shown once. The privacy setting
**Accept events without a key** (`accept_without_key`, default on) is the switch that makes keys count: off, events
without a key or token are dropped for that website or app (reason `no_key`) on every tracking endpoint, session
recording uploads (`/api/rec`) included: the recorder posts with the `?key=` of `data-api`. The bearer-token log endpoints `/api/v1/ingest/logs` and
`/cloudflare` always carry a token and are not affected.

A wrong, revoked or expired token, a personal token, or one without `ingest:write` on any website or app is a `401`
for the whole request. An event for a website or app the token does not cover, an unknown or revoked key, a key of
another website or app, and `ip`, `ua`, `dnt` or
`route` without a token are invalid events (`400`, listed in `invalid`). `/api/event` ignores the `Authorization`
header and the override fields, as it always ignored unknown fields.

## With an ingest token

```sh
curl -i https://analytics.example.com/api/v1/ingest/events \
  -H 'Authorization: Bearer adks_…' -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"exception","name":"PaymentError","url":"https://api.example.com/orders/42",
       "props":{"message":"card declined"},"release":"2026.12.13","env":"production","route":"/orders/:id",
       "ip":"203.0.113.7","ua":"Mozilla/5.0 …"}'
```

Forward the visitor's IP and user agent as `ip` and `ua`: the event then gets the same cookieless visitor id as the
visitor's pageviews and joins their visit. Without `ip` it counts under your server's address; without `ua` it has no
user agent (your server's own `User-Agent` header is never taken as the visitor's), so no device or browser. An event
with server properties (`srv_…`) but without both `ip` and `ua` gets a visitor of its own instead, derived from its
`srv_` values and the day, so the backend events of different customers never share a visit
([embed tokens](../mcp-embed.md)).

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

## Without a token

Rules for server-side events without a token:

- **Forward the visitor's `User-Agent`.** It feeds the visitor id, device and browser reports. The
  [bot filter](README.md#bot-filtering) drops an empty agent and the default agents of HTTP libraries and tools
  (`curl`, `wget`, `python-requests`, `Go-http-client`, `okhttp`, `axios`, `node-fetch`, …) as bots; agents starting
  with `adnek-` (the app SDKs) are never treated as bots. Settings › Tracking & snippets › Status shows the drops per
  website or app by reason.
- **Forward the visitor's IP** as `X-Forwarded-For` and add your backend's IP to `ADNEK_TRUSTED_PROXIES`.
  Otherwise all events share your server's IP. Without either, events are still accepted.
- Forward `DNT` / `Sec-GPC` if you want the visitor's signal respected.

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

## Fields

| Field | Type | Notes |
|---|---|---|
| `site` | number | required: the id of the website or app (`site_id`), must exist |
| `type` | string | required, see the types below |
| `url` | string | required, absolute `http(s)` URL (apps also `app://<app id>/<screen>`), max 2048; without a token on the website's domain, a subdomain or an allowed host |
| `name` | string | `event`: 1–200 characters. `outlink`/`download`: the target `http(s)` URL. `exception`: the exception type. Ignored for other types. |
| `ref` | string | referrer URL, max 2048 |
| `title` | string | max 512 characters |
| `value` | number | |
| `props` | object | max 30 string values (rules in [custom events](README.md#custom-events-values-and-properties)); keys starting with `srv_` need an ingest token (`400` without one here, dropped on `/api/event`) |
| `screen` | string | `1920x1080` |
| `lang` | string | max 35, e.g. `de-DE` |
| `consent`, `vid` | bool, string | `vid` (16 lowercase hex characters) replaces the cookieless id when `consent` is `true` |
| `uid` | string | user id, kept pseudonymised only with `consent` on sites that keep user ids |
| `ts`, `sent` | number | event time and client send time (Unix ms); `ts` older than 24 hours is dropped |
| `eid` | string | optional client event id, a random UUID v4 kept per event: a retry is stored once (after 30 s only with a client `ts`, [retries and duplicates](mobile-apps.md#retries-and-duplicates)) |
| `sdk` | string | optional: your integration and its version, `<name>/<version>` such as `my-backend/2.1.0` (≤ 32 characters; the name `a-z 0-9 -`, the version starting with a digit, then letters, digits, `.`, `+`, `-`). The browser tracker sends `web/<version>` (also for `@adnek/errors`, which reports through it), `@adnek/node` `node/<version>`, apps `app.sdk`. Stored per event (dimension `sdk`, `verify_install`); another value is left out, the event is kept. |
| `release`, `env` | string | exceptions only (other types ignore them): release (cut at 64 characters; apps fall back to `app.version`) and environment (lower-cased; kept only as 1–32 characters `a-z 0-9 _ -`, otherwise left out). A bad value never rejects the exception. |
| `route` | string | exceptions, token only: route template such as `/users/:id`, cut at 200 characters |
| `key` | string | publishable key `adkw_…` |
| `ip`, `ua`, `dnt` | string, string, bool | token only: the visitor's IP address (anonymised like a request address, used for the visitor id, IP exclusions and location; never stored or logged in full), user agent (bot filter, user agent exclusions, visitor id, device) and Do Not Track / Global Privacy Control |

Types: `pageview`, `event`, `outlink`, `download`; `product_view`, `cart_update`, `order` and `refund` with their
fields in [ecommerce](README.md#ecommerce-product-views-carts-and-orders) ([refunds](README.md#refunds));
`search` (`props.search`), `page_engagement` (`engaged` ms, Web Vitals props), `content_impression` and
`content_interaction` (`props.content_name`); `app_install`, `app_update` and `exception` (`name` = type,
`props.message`, `props.fatal`, `stack`) as in the [app wire protocol](mobile-apps.md#wire-protocol-v1-for-sdk-authors);
`form` and `media` (`name`, passive, as sent by the [extension](forms-and-media.md)) and `heatmap` (the `hm` object of
`adnek-hm.js`, only for websites with [heatmaps](heatmaps.md)).
Subscription events are `event`s ([subscriptions](subscriptions.md)).

Exceptions lose query strings and fragments: of `url` and of every URL (also `//host/…`) and absolute path (`/api/users?…`) in
the type, message, stack and route; e-mail addresses, IP addresses and runs of 8 or more digits are replaced. The
collector sets `props.source` (`server` with a token, `app` for apps, else `browser`) and caps exceptions per website or app,
with a separate bucket for token requests (`ADNEK_EXCEPTION_RATE`, reason `exception_rate`).

Responses: `202` accepted (also for dropped requests, see [troubleshooting](README.md#troubleshooting)), `400` invalid payload or unknown website or app
(`application/problem+json` with a `detail`; when single events are invalid, the member `invalid` lists each as
`{"index": <position in the request>, "detail": "…"}`, so a client can drop those and resend the rest; the batch is
rejected as a whole), `401` bad token, `413` body over 64 KiB, `429` rate limit (`Retry-After`), `503` queue
unavailable (retry).
