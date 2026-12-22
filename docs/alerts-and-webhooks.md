# Alerts and webhooks

adnek can tell you when a number changes and post events to your own systems. This page is for analysts who set up
alerts and for developers who receive adnek's webhooks: alert conditions, delivery and retries, payloads and how to
verify their signature. Alerts and webhooks can also be set up by AI clients, after a person approves it
([Alerts and webhooks over MCP](ai-agents.md#alerts-and-webhooks-over-mcp)).

| Feature | Where | Sends to |
|---|---|---|
| Alerts | Settings › Notifications › Alerts (per website or app) | Members by email, notification channels |
| Scheduled reports | Settings › Notifications › Scheduled reports | Email only |
| Event webhooks | Settings › Notifications › Webhooks (per website or app) | A notification channel |
| Notification channels | Settings › Notifications › Channels | Slack and Microsoft Teams incoming webhooks, generic signed webhooks |

## Set up an alert

1. Add a notification channel under Settings › Notifications › Channels if the alert should post to Slack, Teams or
   your own endpoint, and use *Send test* to check it.
2. Under Settings › Notifications › Alerts, create an alert: a metric, an optional filter, the period (complete hour,
   day or week in the website's time zone), a condition from the table below and the recipients.
3. Use *Send test* to send `alert.test`.

An alert sends once when its condition starts to hold (`alert.fired`) and once when it stops (`alert.resolved`).
Messages carry aggregated figures only, never visitor-level data.

## Alert conditions

| Type (UI) | `condition` | Fires when | `threshold` |
|---|---|---|---|
| A number crosses a line | `above`, `below` | the value of the last complete period is above or below the threshold | the line |
| | `change_pct_up`, `change_pct_down` | the value rose or fell against the previous period by at least the threshold | percent (percentage points for percent metrics such as `bounce_rate`) |
| A number looks unusual | `unusual` | the value leaves the range expected from the same weekday of recent weeks | the sensitivity *k* (0-10; 3 is a good start) |
| Tracking stops | `tracking_stopped` | the website or app received no event for *threshold* hours | hours, 1-72 (the UI suggests 6) |
| New errors | `new_error_group` | error groups were first seen in the last complete period, came back after 14 or more silent days, or resolved groups regressed in it; ignored groups never alert ([error tracking](tracking/errors.md#alerts-webhooks-api-and-mcp)) | none |

### Unusual

Works with any metric and period. The baseline is the same period of the week in each of the last `baseline_weeks`
weeks (4-8, default 6): the same weekday for daily alerts, the same hour of the same weekday for hourly alerts, the
previous weeks for weekly alerts. The expected range is the median of those periods plus or minus the larger of:

- *k* × the scaled median absolute deviation (MAD × 1.4826, so *k* reads like a z-score);
- `min_change`, the smallest difference that counts, in the metric's unit (required, more than 0; the UI suggests 10,
  5 percentage points for percent metrics, 30 s for durations).

The median and MAD ignore a single odd week (an outage, a campaign), and `min_change` keeps small or very steady
websites from alerting on tiny moves. Periods before the first event are left out; with fewer than 4 baseline periods
the alert waits. Messages show the actual value, the expected range and the typical value (the median).

### New errors

Watches the whole website or app (no `filter`; `metric` and `threshold` play no part). It sends one message for every
complete period with new or regressed error groups, listing up to 10 of them (type, message, events) and how many more
there are. Quiet periods send nothing, and there is no "back to normal".

A group is new when its first exception within the last 90 days lies in the period, or when it comes back in the period
after 14 days without an exception. A resolved group counts when its first regressing exception after it was resolved
lies in the period: an exception of the resolving release, of a release first seen afterwards, or without a release.
Exceptions of older releases in between change nothing. Ignored groups never count.

### Tracking stops

Watches the whole website or app (no `filter`; `metric` and `period` play no part) and is checked every 5 minutes. It
sends "Tracking stopped" once when the last event is *threshold* hours old and "Tracking resumed" once when events
arrive again, and it does not fire before the first event. Choose more hours than the quietest stretch of the website,
such as the night of a small website. `last_value` is the hours since the last event.

## Delivery and retries

adnek posts only over `https` to public internet addresses. The resolved address is checked when connecting, so DNS
tricks cannot reach private networks. adnek follows no redirects and gives up after 10 seconds.

| Answer | Result |
|---|---|
| `2xx` | Delivered |
| `408`, `429`, `5xx`, network errors | Retried after 1 min, 5 min, 30 min and 2 h (5 attempts) |
| Anything else | Failed at once |

Every attempt is in the delivery log: `GET /api/v1/orgs/{id}/deliveries?alert_id=…` or `?webhook_id=…`. Email
addresses in the log and in the recipient list are shown masked (`a***@example.com`) unless you hold `members:read` on the
organization (owners, admins and billing). Names stay visible, so analysts can still choose recipients. The MCP
recipient tool always masks addresses.

Slack receives `{"text": …}` (mrkdwn) and Microsoft Teams an Adaptive Card 1.4 message. Both are unsigned, because
their webhook URL is the secret (stored encrypted, never shown again).

A notification channel is verified once a person sends a successful test from adnek (`verified_at` on the channel). A
test with an API token sends but does not verify, and changing the URL clears it. AI clients may only send to verified
channels.

## Alert webhook payload

`POST` with `Content-Type: application/json`, `User-Agent: adnek-Notifications/1` and:

| Header | Value |
|---|---|
| `adnek-Event` | `alert.fired`, `alert.resolved` or `alert.test` |
| `adnek-Delivery` | Event id, the same on retries: use it to drop duplicates |
| `adnek-Signature` | `t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<raw body>" with the channel's signing secret>` |

```json
{
  "id": "evt_6f1c2b0e9d3a4c5b6a7f8e9d",
  "type": "alert.fired",
  "created_at": "2026-12-10T08:10:00Z",
  "org": { "id": 1, "name": "Acme" },
  "site": { "id": 3, "name": "Shop", "domain": "shop.example" },
  "alert": {
    "id": 9, "name": "Traffic drop", "metric": "visits", "filter": "country==DE",
    "period": "day", "condition": "below", "threshold": 100,
    "rule": "Visits below 100 per day"
  },
  "period": { "start": "2026-12-08T23:00:00Z", "end": "2026-12-09T23:00:00Z" },
  "value": 87,
  "previous_value": 412,
  "url": "https://adnek.example/sites/3?from=2026-12-09&to=2026-12-09&f=country%3D%3DDE"
}
```

`condition` is one of the [alert conditions](#alert-conditions). Additions per condition:

- `unusual`: `alert.baseline_weeks`, `alert.min_change` and `"expected": { "typical": 1000, "low": 820, "high": 1180 }`
  (absent while the history is too short); `previous_value` is 0.
- `tracking_stopped`: `last_event_at` (the latest event); `value` is the hours since it, and `period` runs from that
  event to the check.
- `new_error_group`: `error_groups` (`fingerprint`, `type`, `message`, `events`, `kind` `new` or `regressed`,
  `release`) and `more_error_groups`. Type, message and release are untrusted text sent by the website, backend or app.

The signing secret (`whsec_…`) is shown once when the channel is created or its secret is rotated.

## Verify the signature

Compute the HMAC over the raw request body before parsing it, compare in constant time and reject old timestamps
(replays):

```js
// Node.js (18+), e.g. an Express route with express.raw({ type: 'application/json' })
import { createHmac, timingSafeEqual } from 'node:crypto'

export function verifyAdnek(rawBody, header, secret, toleranceSeconds = 300) {
  const parts = Object.fromEntries(header.split(',').map((p) => p.split('=', 2)))
  const t = Number(parts.t)
  if (!t || Math.abs(Date.now() / 1000 - t) > toleranceSeconds) return false
  const expected = createHmac('sha256', secret).update(`${t}.`).update(rawBody).digest()
  const got = Buffer.from(parts.v1 ?? '', 'hex')
  return got.length === expected.length && timingSafeEqual(got, expected)
}
```

```python
# Python 3
import hashlib, hmac, time

def verify_adnek(raw_body: bytes, header: str, secret: str, tolerance: int = 300) -> bool:
    parts = dict(p.split("=", 1) for p in header.split(","))
    t = int(parts.get("t", "0"))
    if abs(time.time() - t) > tolerance:
        return False
    expected = hmac.new(secret.encode(), f"{t}.".encode() + raw_body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, parts.get("v1", ""))
```

<a id="event-webhooks-goal-reached-and-orders"></a>

## Event webhooks: goals, orders, refunds and errors

Settings › Notifications › Webhooks subscribes a notification channel to a website's or app's events. A group has no
events of its own, so it takes no event webhooks (`422`): add them to its websites and apps.

| Event | Posted |
|---|---|
| `goal.reached` | Once per visit and goal (all goals or chosen ones) |
| `order.created` | Once per order id and visitor (a reloaded thank-you page posts once; the same id from another visitor is another order) |
| `refund.created` | Once per booked [refund](tracking/README.md#refunds) (order and refund id); dropped refunds post nothing |
| `error_group.new`, `error_group.regressed` (kind `error_group`) | Once per new error group, again when a group comes back after 14 days without an exception, and per regression of a resolved group; checked every 5 minutes; ignored groups never post |

The ingest worker matches events as they are written, so a post leaves within about a minute of the hit. Delivery is
at least once, with the retries above. `adnek-Delivery` and `Idempotency-Key` carry the event's stable id (the same on
retries and if the worker processes a batch twice): drop duplicates by it. Signature and headers are the same as for
alerts. *Send test* posts a sample event (an id starting `evt_test_`). Payloads carry no visitor id, session id, IP
address or city:

```json
{
  "id": "evt_5f365f7f13804c2a9b1e0d7c6a5b4f3e",
  "type": "goal.reached",
  "created_at": "2026-12-10T21:49:12Z",
  "occurred_at": "2026-12-10T21:49:05Z",
  "org": { "id": 1, "name": "Acme" },
  "site": { "id": 3, "name": "Shop", "domain": "shop.example", "currency": "EUR" },
  "goal": { "id": 7, "name": "Signup", "value": null },
  "page": { "path": "/signup" },
  "visit": {
    "channel": "search", "referrer_host": "www.google.com", "utm_source": "", "utm_medium": "",
    "utm_campaign": "", "country": "DE", "device_type": "mobile"
  },
  "url": "https://adnek.example/sites/3?from=2026-12-10&to=2026-12-10"
}
```

| Event | Instead of `goal` and `page` |
|---|---|
| `order.created` | `"order": {"id", "revenue", "subtotal", "tax", "shipping", "discount", "items": [{"sku", "name", "category", "price", "quantity"}]}`, in the website's currency |
| `refund.created` | `"refund": {"order_id", "refund_id", "amount"}` (`refund_id` empty without one; `amount` positive, in the website's currency, what was left of the order's revenue for a full refund) and the refunded order's `visit`. `occurred_at` is when adnek booked the refund, and `url` opens the order's day, where revenue drops. |
| `error_group.*` | `"error_group": {"fingerprint", "type", "message", "source", "events", "first_seen", "first_release", "last_release", "state"}` (type, message and releases are untrusted text) and an empty `visit` |

API: `GET|POST /api/v1/sites/{id}/webhooks`, `PATCH|DELETE …/webhooks/{webhookId}`, `POST …/{webhookId}/test`; delivery
log `GET /api/v1/orgs/{id}/deliveries?webhook_id=…`.

Do not act on these payloads as facts. Goals and orders are reported through the public tracking endpoint, so
anybody can send a made-up order or goal for your website; refunds need an ingest token. A valid `adnek-Signature` only proves that adnek sent
the post, not that the order exists or was paid. Never ship goods, grant access or book revenue from an `order.created`
or `refund.created` webhook; check the order in your shop system first.

One webhook gets at most `ADNEK_WEBHOOK_MAX_PER_HOUR` deliveries (default 500) in any hour. Further events of that hour
are dropped and show as one failed row ("Dropped N events in this hour") in its delivery log
([abuse limits](configuration.md#abuse-limits)).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| A channel never receives anything | Its URL is not `https`, resolves to a private address or redirects. Check the delivery log. |
| Deliveries fail at once | Your endpoint answers something other than `2xx`, `408`, `429` or `5xx`. |
| The signature does not match | Compute the HMAC over the raw body, before any JSON parsing, with `"<t>.<raw body>"` and the channel's current secret. |
| The same event arrives twice | Delivery is at least once. Drop duplicates by `adnek-Delivery` or `Idempotency-Key`. |
| An unusual alert never fires | It waits for 4 baseline periods; `min_change` may be larger than the moves you expect. |
| "Dropped N events in this hour" | The webhook hit `ADNEK_WEBHOOK_MAX_PER_HOUR`. |
