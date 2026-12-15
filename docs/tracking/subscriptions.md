# Subscriptions and in-app purchases

Subscriptions are custom events with fixed names and properties. adnek counts them in **Conversions › Subscriptions**
(turn on the **Subscriptions** feature in Settings › Features) and in `GET /api/v1/sites/{id}/subscriptions`. One-off
purchases are [orders](README.md#ecommerce-product-views-carts-and-orders); refunds of orders are
[refunds](README.md#refunds).

## The events

Send one event per change of a subscription, as `type` `event` with one of these names:

| Name | When | Amount |
|---|---|---|
| `subscription_started` | A paid subscription starts without a trial | the first payment |
| `trial_started` | A free trial starts | none |
| `trial_converted` | A trial turns into a paid subscription | the first payment |
| `subscription_renewed` | A paid period renews | the renewal payment |
| `subscription_cancelled` | The subscriber cancels; access usually runs until the paid period ends | none |
| `subscription_refunded` | A payment is refunded | the refunded amount |

Properties (`props`, strings like every property):

| Property | Rule |
|---|---|
| `plan` | The plan, e.g. `pro` or `pro_yearly`; the report groups by it. Up to 256 characters. |
| `interval` | Billing interval: `day`, `week`, `month` (default), `quarter` or `year`; anything else is rejected (`400`). |
| `amount` | Price of one interval as a decimal number with a point (`9.99`), from 0 to 10¹²; rejected otherwise. |
| `currency` | ISO 4217, default the website's or app's currency. Another currency with an ECB reference rate is converted with the rate of the event's day ([currencies](README.md#currencies-and-conversion)); `currency` without `amount` is rejected. |

Send exactly one paid start per subscription: `subscription_started`, or `trial_started` followed by
`trial_converted`. Do not send personal data in properties; a plan name is enough.

```js
// In the browser or app, after the store confirmed the purchase:
adnek('event', 'subscription_started', { props: { plan: 'pro', interval: 'month', amount: '9.99', currency: 'EUR' } })
```

## From the App Store, Google Play or your backend

Renewals, cancellations and refunds often happen while nobody uses the app or website. Two ways to count them anyway:

- **App Store and Google Play** can send their notifications to adnek directly
  ([store notifications](mobile-apps.md#store-notifications)). Play notifications carry no amounts, so Play revenue
  and MRR still need the events from your app or backend.
- **Your billing backend** (for example from your payment provider's webhooks) sends the same events to
  `POST /api/v1/ingest/events` with an [ingest token](server-side.md#credentials).

```sh
curl -i https://analytics.example.com/api/v1/ingest/events -H 'Authorization: Bearer adks_…' \
  -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"event","name":"subscription_renewed","url":"https://app.example/billing",
       "props":{"plan":"pro","interval":"year","amount":"99","currency":"USD"}}'
```

Add the signed-in user's id as `uid` with `consent: true` only when the user consented and Privacy › Keep user IDs
is on; the report itself needs no identifier. A backend event without the visitor's `ip` and `ua` cannot join a
visit, so it counts as one cookieless visitor per day in traffic figures. The Subscriptions report is not affected.

## The report

| Figure | Meaning |
|---|---|
| New subscriptions | `subscription_started` plus `trial_converted` in the period |
| Trial to paid | `trial_converted` per `trial_started` in the period, in percent. A period figure, not a cohort. |
| MRR | Monthly recurring revenue at the end of the period, an estimate: every payment (`subscription_started`, `trial_converted`, `subscription_renewed`) counts until its interval ends, divided by its months (a yearly payment counts a twelfth, a weekly one 4.35 times); `subscription_refunded` subtracts the same way. |
| Churned | `subscription_cancelled` in the period; the churn rate divides them by the paid subscriptions active at the start of the period |
| Active | Payments whose interval has not ended at the end of the period (one per subscriber when every renewal is sent) |
| Revenue | Payments minus refunds in the period |

All of them per plan and in total, amounts in the website's or app's currency. The report reads the events of the period
and of the year before it (for yearly payments still running). The MRR and active counts assume every renewal is
sent: a renewal that arrives after the interval ended leaves a gap, a missing one ends the subscription.
Subscription events are custom events too, so they also appear under Events and can be goals or funnel steps.

API: `GET /api/v1/sites/{id}/subscriptions?from=2026-03-01&to=2026-03-31` (permission `stats:read`):
`{"currency":"EUR","totals":{…},"plans":[{"plan":"pro","new_subscriptions":12,"trials":40,"trial_conversions":10,
"trial_to_paid_rate":25,"renewals":80,"cancellations":3,"churn_rate":1.2,"refunds":1,"revenue":990,"active":250,
"mrr":2497.5}]}`. Rates are percentages with one decimal, `null` without a base.
