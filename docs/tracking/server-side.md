# Server-side tracking (HTTP API)

Send events from your backend to `POST /api/event`: a JSON object, or an array of 1–50 objects. No token is
needed (the endpoint is public, like the browser beacon). Fields:

| Field | Type | Notes |
|---|---|---|
| `site` | number | required: the id of the website or app (`site_id`), must exist |
| `type` | string | `pageview`, `event`, `outlink` or `download`; `order` and `refund` with their fields in [ecommerce](README.md#ecommerce-product-views-carts-and-orders) ([refunds](README.md#refunds)); subscription events are `event`s ([subscriptions](subscriptions.md)) |
| `url` | string | required, absolute `http(s)` URL, max 2048 |
| `name` | string | `event`: 1–200 characters. `outlink`/`download`: the target `http(s)` URL. Ignored for pageviews. |
| `ref` | string | referrer URL, max 2048 |
| `title` | string | max 512 characters |
| `value` | number | |
| `props` | object | max 30 string values (rules in [custom events](README.md#custom-events-values-and-properties)) |
| `screen` | string | `1920x1080` |
| `lang` | string | max 35, e.g. `de-DE` |
| `consent`, `vid` | bool, string | `vid` (16 lowercase hex characters) replaces the cookieless id when `consent` is `true` |
| `eid` | string | optional client event id, a random UUID v4 kept per event: a retry is stored once (after 30 s only with a client `ts`, [retries and duplicates](mobile-apps.md#retries-and-duplicates)) |

Responses: `202` accepted (also for dropped requests, see [troubleshooting](README.md#troubleshooting)), `400` invalid payload or unknown website or app
(`application/problem+json` with a `detail`; when single events are invalid, the member `invalid` lists each as
`{"index": <position in the request>, "detail": "…"}`, so a client can drop those and resend the rest; the batch is
rejected as a whole), `413` body over 64 KiB, `503` queue unavailable (retry).

Rules for server-side events:

- **Forward the visitor's `User-Agent`.** It feeds the visitor id, device and browser reports. The
  [bot filter](README.md#bot-filtering) drops an empty agent and the default agents of HTTP libraries and tools
  (`curl`, `wget`, `python-requests`, `Go-http-client`, `okhttp`, `axios`, `node-fetch`, …) as bots; agents starting
  with `adnek-` (the app SDKs) are never treated as bots. Settings › Tracking & snippets › Status shows the drops per
  website or app by reason.
- **Forward the visitor's IP** as `X-Forwarded-For` and add your backend's IP to `ADNEK_TRUSTED_PROXIES`.
  Otherwise all events share your server's IP. Without either, events are still accepted.
- Forward `DNT` / `Sec-GPC` if you want the visitor's signal respected.

## curl

```sh
curl -i https://analytics.example.com/api/event \
  -H 'Content-Type: application/json' \
  -A 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36' \
  -H 'X-Forwarded-For: 203.0.113.7' \
  -d '{"site":1,"type":"event","name":"invoice_paid","url":"https://example.com/billing","value":99,"props":{"plan":"pro"}}'
```

## Node.js (18+)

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

## Python (requests)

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

## PHP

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

