# Track a website

This page shows you how to put adnek on a website and what to call from your code: pageviews in single-page apps,
custom events, goals, ecommerce, consent and opt-out. It ends with reference tables and troubleshooting. Everything
here is checked against the tracker (`tracker/src/tracker.ts`) and the collector (`internal/collector`). A working demo
with a Playwright test is in [`examples/website`](../../examples/website).

Other pages in this section:

| Guide | Contents |
|---|---|
| [First-party serving](first-party.md) | Serve the script and the endpoint from your own domain (nginx, Caddy, Traefik, Cloudflare Worker) so ad blockers do not block them |
| [Multi-domain tracking](multi-domain.md) | One instance, many websites, each tracked through a subdomain of its own domain; groups |
| [Consent managers](consent-managers.md) | Callbacks for common consent tools and for Google Consent Mode v2 |
| [Server-side tracking](server-side.md) | The HTTP API for events from your backend: ingest tokens, publishable keys, examples in curl, Node.js, Python, PHP |
| [Error tracking](errors.md) | JavaScript and backend errors grouped by cause, with releases and alerts |
| [Heatmaps](heatmaps.md) · [Session recordings](recordings.md) · [Forms and media](forms-and-media.md) | Optional features that load an extension of the tracker |
| [Subscriptions](subscriptions.md) | Subscription and in-app purchase events and their report |
| [Mobile and desktop apps](mobile-apps.md) | The app SDKs (Android, iOS, Flutter, React Native), store notifications, the app wire protocol |
| [Server logs](server-logs.md) · [Cloudflare](cloudflare.md) · [Bots and AI traffic](bots-and-ai.md) | Bots and crawlers that never run the tracker |
| [Compatibility with existing tracking code](compatibility.md) | Point existing tracking code at adnek by changing the tracker URL |
| [Privacy and compliance](../privacy-and-compliance.md) | Presets, consent modes, URL rewriting, GDPR tools |

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) on this page. If the website has a
**tracking domain** (a subdomain of the website's own domain that adnek serves, such as `m.example.org` for
`www.example.org`), use that host instead. The snippet in Settings › Tracking & snippets already does, with the
neutral paths `/a.js` and `/e` ([first-party serving](first-party.md#neutral-paths)). Pick a neutral name such as
`m.` or `t.`: filter lists block names like `analytics.` or `stats.`. Setup: [multi-domain tracking](multi-domain.md).

**On this page:** [the snippet](#the-snippet) · [single-page apps](#single-page-apps) ·
[custom events](#custom-events-values-and-properties) · [goals](#goals-and-funnel-steps-on-events-and-properties) ·
[ecommerce](#ecommerce-product-views-carts-and-orders) · [experiments](#experiments) ·
[outlinks and downloads](#outlinks-and-downloads) · [campaigns and channels](#campaigns-referrers-and-channels) ·
[tracking extensions](#tracking-extensions) · [privacy and consent](#privacy-cookieless-by-default-consent-optional) ·
[opt-out](#opt-out) · [CSP](#content-security-policy-on-your-website) ·
[attribution, retention and paths](#attribution-retention-and-paths) · [reference](#reference) ·
[troubleshooting](#troubleshooting)

## The snippet

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

1. Copy the snippet from Settings › Tracking & snippets. It carries every attribute your website's settings need
   (consent mode, features, domains), so use the copy rather than typing it.
2. Put it into the `<head>` of every page. `defer` and `async` both work; `defer` keeps the order with your other
   deferred scripts.
3. Open a page and check Realtime, or the network tab: each tracked action is one `POST …/api/event` (or `…/e`).

The Settings pane has short guides for HTML, React and Next.js, WordPress and tag managers; the sections below have the
same. The first-run card, ⌘K "Copy tracking snippet", the setup wizard and `adnek bootstrap` print the same snippet:
adnek builds it in one place (the `snippet` field of `GET /api/v1/sites/{id}`). **When you change the consent mode,
features, domains or the tracking domain, copy the snippet again** and replace it on your pages. Every attribute is
listed in the [reference](#snippet-attributes).

`adnek.js` is under 3.7 KB gzipped, has no dependencies and never throws into your page. Without consent it reads
and stores nothing on the device ([privacy](#privacy-cookieless-by-default-consent-optional)). Loaded twice, the
second copy does nothing.

### WordPress

Add the snippet to the `functions.php` of your child theme, or paste it into a header-code plugin:

```php
add_action('wp_head', function () {
  echo '<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>';
});
```

### Tag managers

Create a tag of type *Custom HTML* with the snippet, trigger it on all pages, then publish the container. The tag
manager inserts the script dynamically; the tracker then finds its tag by `script[data-site]`. Single-page navigation
is tracked as with the snippet in the page.

### What the snippet sends

- **A pageview** on load. A page prerendered by speculation rules is counted when it is actually shown.
- **A pageview per route change** in single-page apps ([single-page apps](#single-page-apps)). The URL fragment
  (`#…`) is ignored, so anchor jumps and hash routers make no pageviews.
- **Outlinks and downloads** on click and middle-click ([outlinks and downloads](#outlinks-and-downloads)).
- **Engaged time and scroll depth** of each page, when it is hidden or left, and by a heartbeat while the visitor
  is active ([tracking extensions](#tracking-extensions)).

Each request carries the page URL (at most 2048 characters), the referrer and the page title. These are the values of
the current page, which is the last pageview: after a [virtual pageview](#manual-pageviews) its URL and title, not
the address bar's. With consent the request also carries the screen size (`1920x1080`) and `navigator.language`;
without consent the collector takes the language from the `Accept-Language` header. The tracker sends with
`navigator.sendBeacon`, or `fetch(…, {keepalive: true, credentials: 'include'})` where that fails, as `text/plain`
JSON, so the browser sends no CORS preflight.

**Cookies of your domain reach the tracking host.** `sendBeacon` always sends the cookies the browser holds for the
tracking host. With a tracking host on your own domain (`m.example.com`) that includes every cookie scoped to
`.example.com`, such as a session cookie of your app. adnek reads only its own opt-out cookie `adnek_ignore`, but the
others pass through every proxy in front of it. The shipped Caddy configuration (`deploy/compose/Caddyfile`) removes
them on tracking hosts; [multi-domain tracking](multi-domain.md#cookies-on-a-tracking-host) shows the same for nginx
and Kubernetes ingress.

The script finds its own tag through `document.currentScript`, or the first `script[data-site]` when it is inserted
dynamically. Its extensions (`adnek-ext.js`, `adnek-errors.js`, `adnek-hm.js`, `adnek-rec.js`) read the attributes
from the tag they were loaded for (matched by its `src`), so another vendor's script with a `data-site` attribute
earlier in the page does not get in the way.

### Calling `adnek()` before the script has loaded

Add this queue stub once, before any call. Calls made before `adnek.js` runs are replayed in order:

```html
<script>window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) }</script>
```

Under a strict Content-Security-Policy, put that line at the top of one of your own script files instead (the demo
does this in `site.js`).

## Single-page apps

With the default `data-spa`, adnek patches `history.pushState` and `replaceState` and listens to `popstate`. It sends a
pageview only when the URL without its fragment changes. Every router that uses the History API works without code:
React Router, TanStack Router, Next.js, Vue Router, Nuxt, SvelteKit, Angular, Astro view transitions.

The pageview waits one task after the URL change, so routers that set `document.title` right after navigating send
the new title. Several URL changes in one task (a redirect: `pushState`, then `replaceState`) make one pageview for the
final URL.

**Query strings.** Routers often keep filter, tab and search state in the query and update it with `replaceState` on
every keystroke, which would make each change a pageview. `data-spa-query="ignore"` makes query-only changes no
pageview (the URL sent still has the query). `data-spa-query="ignore tab page"` does the same, except when `tab` or
`page` changes. A path change is always a pageview.

**Excluded areas.** `data-exclude="/admin/* /internal/*"` sends nothing at all (no pageview, no event) from matching
paths. `*` matches any characters, including `/`; the pattern must match the whole path.

**IDs and names in paths.** Paths such as `/workouts/7f3a…` or `/u/anna` split the Pages report into one row per id
and can be personal data. Two ways to keep them out:

- **URL rewrite rules** in Settings › Privacy › URL rewriting: up to 20 regular expressions (RE2), applied in order by
  the collector to page URLs, referrers and link targets before anything is stored, for example `^/workouts/\d+` →
  `/workouts/:id`. No code change; the editor previews an example URL. Details:
  [privacy defaults](../privacy-and-compliance.md#privacy-defaults).
- **A masked virtual URL** from your router, sent with [manual pageviews](#manual-pageviews). Then the unmasked URL
  never leaves the browser.

### React (Vite, Create React App, React Router)

Put the snippet into `index.html`. For custom events and consent from components, declare the function once
(the [queue stub](#calling-adnek-before-the-script-has-loaded) in `index.html` keeps calls made before `adnek.js`
loads):

```tsx
type Props = Record<string, string | number | boolean>

declare global {
  interface Window {
    adnek?: {
      (cmd: 'event', name: string, opts?: { value?: number; props?: Props }): void
      (cmd: 'pageview', opts?: { url?: string; title?: string; props?: Props }): void
      (cmd: 'consent' | 'setConsent', granted: boolean): void // two names, one command
      (cmd: 'setUserId', id: string | null): void
      (cmd: 'set', props: Record<string, string | number | boolean | null>, opts?: { scope?: 'visit' | 'page' }): void
    }
  }
}

export const track = (name: string, opts?: { value?: number; props?: Props }) => window.adnek?.('event', name, opts)
// From your consent tool: on every page load while consent stands, and when the visitor decides.
export const setConsent = (granted: boolean) => window.adnek?.('consent', granted)

// <button onClick={() => track('signup_click', { props: { plan: 'pro' } })}>Sign up</button>
```

If your router writes filter or tab state into the query with `history.replaceState` (React Router's
`setSearchParams`, TanStack Router search params), add `data-spa-query="ignore"` to the snippet.

**The npm package** [`@adnek/tracker`](../../tracker/README.md) is the same tracker as an ES module with TypeScript
types, bundled into your app, so you need no external `script-src`. Use it instead of the snippet, not with it:

```tsx
import { consent, event, init } from '@adnek/tracker'

init({ site: 1, api: 'https://analytics.example.com/api/event', requireConsent: true })
consent(true) // from your consent tool, on every page load while consent stands
event('signup_click', { props: { plan: 'pro' } })
```

The options mirror the snippet's attributes (`requireConsent`, `cookieless`, `domains`, `heartbeat`, `vitals`,
`consentMode`, …): copy the values from the snippet in Settings › Tracking & snippets. The package does not record
[sessions](recordings.md). Example: [`examples/react`](../../examples/react/).

### Next.js (App Router and Pages Router)

```tsx
// app/layout.tsx (App Router) or pages/_document.tsx (Pages Router)
import Script from 'next/script'

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>
        {children}
        <Script src="https://analytics.example.com/adnek.js" data-site="1" strategy="afterInteractive" />
      </body>
    </html>
  )
}
```

`next/script` inserts the tag dynamically; the tracker finds it by `script[data-site]`. Client-side navigation goes
through `history.pushState` and is tracked. Do not add a `useEffect` that calls `adnek('pageview')` on route change:
that counts every page twice.

### Vue 3 and Nuxt 3

Vue with Vite: put the snippet into `index.html`. Nuxt:

```ts
// nuxt.config.ts
export default defineNuxtConfig({
  app: {
    head: {
      script: [{ src: 'https://analytics.example.com/adnek.js', defer: true, 'data-site': '1' }],
    },
  },
})
```

### Astro

```astro
---
// src/layouts/Base.astro
---
<html lang="en">
  <head>
    <script is:inline defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
  </head>
  <body><slot /></body>
</html>
```

`is:inline` keeps Astro from bundling the script. With `<ClientRouter />` (view transitions) navigation uses
`pushState` and is tracked; the script loads once and keeps running across navigations.

### Plain HTML and server-rendered websites

Put the snippet into the shared `<head>` template. Nothing else is needed.

### Manual pageviews

For routers that do not use the History API (hash routers, iframes) and for virtual or masked URLs, turn automatic
SPA tracking off and send pageviews yourself after the URL changed:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1" data-spa="false"></script>
```

```js
adnek('pageview') // the current location.href, referrer and title
adnek('pageview', { url: '/workouts/:id', title: 'Workout' }) // a virtual or masked URL
adnek('pageview', { props: { plan: 'pro', page_type: 'exercise' } }) // with custom properties
```

`url` may be relative to the page; `title` replaces `document.title`; `props` follow the rules of
[event properties](#custom-events-values-and-properties). Until the next pageview, every request of the page carries
the virtual URL and title instead of `location.href` and `document.title`: engaged time, events, ecommerce, outlinks,
[errors](errors.md), form and media events, [heatmap](heatmaps.md) data and [recording](recordings.md) uploads. So a
masked URL stays masked in every report. `adnek('getPage', (url, title) => …)` hands you the current page (empty
strings before the first pageview).

With `data-spa` on, a manual pageview counts in addition to the automatic one, so turn `data-spa` off when you send
your own. The fragment is always stripped: for hash routes, put the route into the path or query with
`history.replaceState`, or accept that all hash routes count as one page.

### Not-found pages (404)

A 404 is a pageview with the property `status=404`, so it counts as a pageview and shows in every page report. Report
it with the dimension `page_status`: in Pages › Status pick "404 Not found", and Paths lists the broken URLs; the
referrer shows who links to them.

- **Server-rendered websites:** put `data-404="true"` on the snippet of the not-found template only. Later SPA
  navigations from that page are normal pageviews.
- **Single-page apps:** the router decides what is "not found", after the URL changed. Track pageviews yourself
  (`data-spa="false"`) and call `adnek('notfound')` instead of `adnek('pageview')` on the not-found route. With
  automatic SPA pageviews, `adnek('notfound')` adds a second pageview for the same URL.

## Custom events, values and properties

```js
adnek('event', 'signup_click')
adnek('event', 'purchase', { value: 49.9, props: { plan: 'pro', billing: 'yearly' } })
```

| Field | Rules (collector) |
|---|---|
| name | 1–200 characters, required. |
| `value` | A finite number, such as revenue in the website's currency. Anything else is dropped. Goal revenue uses it only for event goals with `value_mode: "event"` and manual goals ([goals](#goals-and-funnel-steps-on-events-and-properties)). |
| `props` | Up to 30 keys matching `^[A-Za-z0-9_.-]{1,64}$`; values become strings of at most 256 characters. The tracker drops invalid keys and `null` values, so one bad property cannot reject the event. Keys starting with `srv_` are reserved for [server-side events with a token](server-side.md#credentials). |

Query events as the `event_name` dimension, the `events` metric and `props.<key>` dimensions, for example
`{"metrics":["events"],"dimensions":["props.plan"],"filters":[{"dimension":"event_name","op":"eq","values":["purchase"]}]}`.
An event's detail page (Events › an event name) shows its properties of the last 30 days as tabs, and the Explorer
and Settings › Custom dimensions suggest the keys. `GET /api/v1/sites/{id}/event-props[?event=<name>]` (MCP
`list_event_props`) lists them, most used first (top 50).

**Numeric properties** can be added up or averaged: the metrics `sum:props.<key>` and `avg:props.<key>` read the
property as a number and skip values that are not finite numbers (`avg` is empty when none is a number), for example
`{"metrics":["sum:props.duration_min","avg:props.duration_min"],"dimensions":["props.type"],"filters":[{"dimension":"event_name","op":"eq","values":["workout_completed"]}]}`.
They count per action, so they do not combine with visit-level metrics such as `bounce_rate`.

**No personal data.** Never put e-mail addresses, names, phone numbers or text typed by visitors into event names or
properties. A pseudonymous customer key (your customer number) is acceptable on consented events; for signed-in users
prefer [user IDs](#user-ids-and-user-profiles), which adnek stores only as a keyed hash. Details:
[data inventory › properties](../privacy/data-inventory.md#4-properties-and-personal-data).

### Sticky properties and content groups

`adnek('set', props, { scope })` adds properties to every later request of the page, pageviews included, so automatic
SPA pageviews carry them too. A request's own property wins over a sticky one with the same key; `null` clears one.
With the npm package: `set(props, { scope })`.

```js
adnek('set', { plan: 'pro', logged_in: 'yes' }) // scope visit (default): every later request of this page load
adnek('set', { group: 'exercise' }, { scope: 'page' }) // this page only
adnek('set', { plan: null }) // clear
```

- **visit** (the default) lasts as long as the page is loaded, which in a single-page app is the whole session. The
  tracker does not store it on the device (it stores nothing without consent), so on a multi-page website call it on
  every page, for example from the server-rendered template.
- **page** applies to the current page and ends when the URL changes (a change of a query key that
  [`data-spa-query`](#single-page-apps) ignores keeps it). Call it before the pageview, in the queue or while your
  router renders the new route, and the pageview carries it. Called after the pageview, it applies to the page's
  later events.

Up to 30 properties per request in total, the request's own first. Sticky properties make no request of their own.

**Content groups.** Put the kind of page into the property `group` (`exercise`, `plan`, `blog`, …) with scope
`page`. Pages › Content groups then breaks pageviews and visitors down by it (dimension `props.group`).

### Goals and funnel steps on events and properties

A goal turns an action into a conversion. Goals are evaluated on the stored events when a report runs, so a new or
changed goal also counts the past. Create them under Settings › Goals or with
`POST /api/v1/sites/{id}/goals`:

| Type (`match_type`) | Converts a visit when |
|---|---|
| `path_equals`, `path_starts_with`, `path_contains` | A pageview's path is, starts with or contains `match_value` |
| `path_matches` | A pageview's path matches a pattern where `*` stands for any characters (also `/`), such as `/blog/*/comments`; everything else is literal |
| `event_name` | A custom event has the name `match_value`, optionally with property conditions (below) |
| `manual` | Your code calls `adnek('goal', <goal id>, revenue?)`, which sends the event `goal:<id>` |
| `visit_duration` | The visit lasts at least `match_value` seconds |
| `pages_per_visit` | The visit has at least `match_value` pageviews |

A visit converts each goal at most once.

- **Property conditions:** an event goal, and an event step of a funnel, can require up to 5 conditions that must
  all hold on the same event: `eq` (is), `neq` (is not; also true when the event lacks the property), `contains` and
  `starts_with`, case-sensitive. Example: `subscription_started` where `plan` is `pro`. Regular expressions are not
  offered, because they could make reports slow.
- **Value:** a fixed amount per conversion (`value`), or **the event's value** (`value_mode: "event"`, and always for
  manual goals): the `value` sent with the converting event, the highest one per visit, and the fixed amount where the
  event sent none. `adnek('event', 'purchase', { value: 49 })` then books 49. With the default `value_mode: "fixed"`
  the event's own `value` is ignored for goal revenue.

```js
adnek('goal', 7, 19.9) // manual goal 7 with a revenue of 19.9 (npm: goal(7, 19.9))
```

API example: `POST /api/v1/sites/{id}/goals` with
`{"name":"Pro","match_type":"event_name","match_value":"subscription_started","conditions":[{"key":"plan","op":"eq","value":"pro"}],"value_mode":"event"}`.
Funnel steps take `conditions` the same way.

### Ecommerce: product views, carts and orders

Track a shop with three calls. Amounts are in the website's currency (Settings › General). Turn on the **Ecommerce**
feature in Settings › Features (the *Online shop* preset does it) to see Sales, Products, Categories and Orders;
tracking works either way.

```js
// Product page (after the pageview):
adnek('product_view', { sku: 'MUG-01', name: 'Stoneware mug', category: 'Kitchen', price: 14.9 })
// Whenever the cart changes (the whole cart, not the change):
adnek('cart_update', { items: [{ sku: 'MUG-01', name: 'Stoneware mug', category: 'Kitchen', price: 14.9, quantity: 2 }], total: 29.8 })
// Thank-you page, once per order:
adnek('order', {
  id: 'A-10023', revenue: 34.7, subtotal: 29.8, tax: 4.76, shipping: 4.9, discount: 0, currency: 'EUR',
  items: [{ sku: 'MUG-01', name: 'Stoneware mug', category: 'Kitchen', price: 14.9, quantity: 2 }],
})
```

Wire format (`POST /api/event`): `type` `product_view` (exactly one item), `cart_update` (`revenue` = cart total,
0–100 items), `order` (`order_id`, `revenue`, optional `subtotal`, `tax`, `shipping`, `discount`, `currency`,
0–100 items) or `refund` ([refunds](#refunds)); a `pageview` may carry one item (a product page view). Items are
`{sku, name?, category?, price?, quantity?}`. The collector rejects the event with `400` when a rule is broken:

| Field | Rule |
|---|---|
| `order_id` | 1–100 characters, required for orders. An order the same visitor sends again (same website, order id and visitor, such as a reloaded thank-you page) is dropped by the worker (`adnek_ingest_duplicate_orders_total`). The same id from another visitor counts as another order, so nobody can claim upcoming order ids to suppress the real ones. Cookieless visitor ids change daily, so a reload on a later day counts again. |
| `revenue`, `subtotal`, `tax`, `shipping`, `discount`, `price` | Numbers from 0 to 10¹². `revenue` is the grand total you report; adnek does not recompute it. |
| `currency` | ISO 4217 in upper case; defaults to the website's currency. Another currency with an ECB reference rate is converted ([currencies](#currencies-and-conversion)); one without is rejected. |
| `items` | At most 100. `sku` 1–100 characters, `name` and `category` ≤ 200, `quantity` an integer 1–1,000,000 (default 1). Lines with the same SKU are merged. |

Reports: the metrics `revenue` (net of refunds), `orders`, `average_order_value`, `ecommerce_conversion_rate`,
`abandoned_carts`, `revenue_per_visit`, `cart_visits`, `order_visits`, `refunds`, `refunded_revenue`, and per product
`products_sold` and `product_views` with the dimensions `product_sku`, `product_name`, `product_category`. A product
view is no action of its own, so a product page still bounces when nothing else happens. Order ids are listed in the
Orders log (`GET /api/v1/sites/{id}/orders`) but are no query dimension, because they can identify a customer in your
shop system.

Subscriptions and in-app purchases have their own events and report: [subscriptions](subscriptions.md).

#### Currencies and conversion

You may send an order in any currency with an ECB euro reference rate: EUR and about 30 others (USD, GBP, CHF, JPY,
SEK, NOK, DKK, PLN, CZK, AUD, CAD, …). The worker converts it to the website's or app's currency with the rate of the
order's day (UTC), or the last rate published before it (weekends, holidays). Every amount of the order, items
included, is converted and rounded to 4 decimals. The event keeps the amount and currency as sent
(`original_revenue`, `original_currency`) and the rate used (`fx_rate`); the Orders log shows them as "Sent as". A
currency without an ECB rate is rejected with `400` unless it equals the website's currency.

The rates come from the [European Central Bank](https://www.ecb.europa.eu/stats/policy_and_exchange_rates/euro_reference_exchange_rates/html/index.en.html)
(source: ECB; reference rates are published for information purposes). The binary embeds the 90 days before its
release; the worker adds the daily file once per working day ([`ADNEK_FX_RATES_URL`](../configuration.md), `off` for
no outbound request). An order older than every known rate uses the oldest one. Conversion is for reporting, not
accounting: reports in another currency than your books differ by the rate and its day.

#### Refunds

Book a refund from your shop backend against a stored order: `type` `refund`, the `order_id`, the refunded amount in
`revenue` (omitted or `0`: the whole order), optionally `currency` and a refund id in `props.refund_id`.

```sh
curl -i https://analytics.example.com/api/v1/ingest/events -H 'Authorization: Bearer adks_…' \
  -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"refund","url":"https://shop.example/","order_id":"A-10023","revenue":14.9,"props":{"refund_id":"R-2001"}}'
```

- The refund takes its order's time, visit and visitor. Revenue, `average_order_value` and `revenue_per_visit` of the
  order's day and channel are net of it, and no visit or visitor is added. It is no action, so the bounce rate stays.
  The metrics `refunds` and `refunded_revenue` count refunds on their order's day; the Orders log shows the refunded
  amount per order.
- One refund per order and refund id: a resend with the same `refund_id`, or a second refund without one, is dropped
  (`adnek_ingest_refunds_dropped_total{reason="duplicate"}`). Partial refunds need distinct refund ids.
- An order is never refunded beyond its revenue: a refund larger than what is left of the order (and a whole-order
  refund after partial ones) books the rest, and a refund of a fully refunded order is dropped (`reason="refunded"`).
- A refund for an order id that is not stored on the website is dropped (`reason="unknown_order"`). Send it after the
  order; the worker writes orders within seconds. An order sent twice by different visitors is refunded on the first.
- The amount is converted like an order. In the order's original currency it uses the order's own rate, so a full
  refund nets the order to exactly 0. Product revenue (price × quantity of the items) is not reduced.
- Refunds need an [ingest token](server-side.md#credentials), as above: a refund without one is invalid (`400`), also
  with a publishable key, so nobody who guesses an order id can net it to zero. Under consent mode *Required* add
  `"consent": true`: the refund carries no identifier of its own, only its order's.
- Each booked refund can post `refund.created` to Slack, Teams or a signed webhook
  ([event webhooks](../alerts-and-webhooks.md#event-webhooks-goals-orders-refunds-and-errors)); dropped refunds post nothing.

### Experiments

adnek does not assign variants; your website or testing tool does. Send the variant each visitor sees as the property
`exp_<name>` on a pageview or event of each visit in the test, for example
`adnek('event', 'checkout_view', { props: { exp_checkout: 'b' } })`, or with
[`adnek('set', { exp_checkout: 'b' })`](#sticky-properties-and-content-groups) on every request. Name the baseline
`control`; otherwise the first variant by name is the baseline. Keep a visitor in one variant by storing the
assignment on your side.

Conversions › Experiments (listed once the website or app has a goal) shows, per experiment seen in the date range
(up to 10, most used first), the visits, visitors, conversions and conversion rate of the chosen goal per variant, the
**uplift** against the control and a **two-sided two-proportion z-test** at the 95 % level. The unit is the visit, as
in the Goals report: a visit counts for the first variant it carried and converts once.

Limits of the test, so you can read it correctly:

- A variant and the control each need 100 visits and 5 conversions before the test runs. Until then the report says
  *Too little data*; an insignificant difference reads *Not significant yet*.
- Decide the sample size before you start. Looking every day and stopping at the first significant result, or testing
  many variants at once, finds differences that are not there: each variant is tested on its own, without a
  correction.
- Repeat visits of one visitor count as independent, which makes the test somewhat optimistic when visitors come back
  often.

Filters select the visits compared. API: `POST /api/v1/sites/{id}/experiments` with
`{"from":"2026-11-01","to":"2026-11-30","goal_id":7}` (optional `experiment` for one experiment by name, and
`filters`; needs `stats:read`); MCP `get_experiments`. The variants are also an ordinary dimension:
`visit_props.exp_checkout` in any query.

## Outlinks and downloads

The tracker sends them automatically on click and middle-click. The event name is the full target URL, with sensitive
query parameters removed as from page URLs. Report them with the `outlinks` and `downloads` metrics and the
`event_name` dimension.

- A link is an **outlink** when its host (port included) differs from the page's host and is not under one of the
  website's own domains in `data-domains`. The snippet sets those to the website's registrable domain and its allowed
  hosts, so with `data-domains="example.com"` links from `www.example.com` to `example.com` or `app.example.com` are
  internal.
- A link is a **download** when it has the `download` attribute or its path ends in a known file extension (`.pdf`,
  `.zip`, `.docx`, `.mp4`, `.csv`, `.dmg`, `.exe`, …). A download link to another host counts as a download, not as an
  outlink.
- Only `http:` and `https:` links in an `<a href>` count. `mailto:`, `tel:`, `javascript:` and `window.open` are not
  tracked; send an event yourself.
- Turn either off with `data-outlinks="false"` or `data-downloads="false"`.

## Campaigns, referrers and channels

### Campaign parameters

Campaigns are read from the page URL of a visit's first action into the `utm_*` dimensions. Each field takes the
first non-empty parameter of its row:

| Dimension | Parameters, highest precedence first |
|---|---|
| `utm_source` | `utm_source`, `mtm_source`, `pk_source` |
| `utm_medium` | `utm_medium`, `mtm_medium`, `pk_medium` |
| `utm_campaign` | `utm_campaign`, `mtm_campaign`, `pk_campaign`; else the campaign id `utm_id`, `mtm_cid`, `pk_cid` |
| `utm_term` | `utm_term`, `mtm_keyword`, `pk_kwd` |
| `utm_content` | `utm_content`, `mtm_content` |

Any campaign parameter makes the visit's channel `campaign` (or `email` with medium `email`, `ai_assistant` with an
AI source), and a new campaign starts a new visit. Search engines and social networks need no parameters: the
dimensions `search_engine` and `social_network` give the referrer's registrable domain (`google.co.uk`,
`facebook.com`) for visits in those channels. Apps take the campaign of a deep link, or of Google Play's install
referrer ([apps](mobile-apps.md)).

### Internal referrers and referral exclusions

A visit whose referrer is the website itself is no referral: its channel is `direct` and no referrer is stored. That
holds for the website's domain and every host under its registrable domain (`www`, `app` and `timer` of
`example.com`), its tracking host and its allowed hosts, each with subdomains. The exception is a host that another
website of your organization claims more specifically: such visits keep their referrer and show in the channel
*Own websites* (`own_websites`).

For other hosts that must never count as a source, typically a payment provider or a sign-in page a visitor returns
from (`checkout.stripe.com`, `accounts.google.com`), add them under Settings › Privacy › **Referral exclusions** (API:
`referral_exclusions` of `PATCH /api/v1/sites/{id}/privacy`, up to 50 hosts). Campaign parameters still win over both.
This applies to new visits; stored visits keep their channel.

### Custom channels

The built-in channel follows fixed rules. For groupings of your own (`utm_medium=influencer` → "Influencer", paid
social, newsletters), add rules under Settings › Organization › **Custom channels**. Each rule has a name and up to 5
conditions that must all hold, on UTM source, UTM medium, UTM campaign, referrer host or the built-in channel, with
*is*, *is not*, *contains*, *starts with* or *ends with* (case-insensitive). Rules are tested in order, and the first
match names the visit's **custom channel** (`custom_channel`); visits that no rule matches keep their built-in channel.

The built-in `channel` stays as it is. Rules apply at query time to the whole history, in every report, filter, funnel
breakdown and attribution, for every website and app of the organization (up to 50 rules; editing needs the
organization's admin rights). API: `GET`/`PUT /api/v1/orgs/{id}/channel-rules`; `GET /api/v1/catalog?org_id=` and MCP
`get_catalog` list the rules under `custom_channel`.

## Tracking extensions

### Custom dimensions

Send a property with an event or pageview (`adnek('event', 'signup', { props: { plan: 'pro' } })`, a
[manual pageview](#manual-pageviews) with `props`, or [`adnek('set', …)`](#sticky-properties-and-content-groups) on
every request), then name it in Settings › Tracking & snippets › Custom dimensions with scope *action* (each action's
value) or *visit* (the visit's first value). Reports: Traffic › Custom dimensions; query ids `props.plan` and
`visit_props.plan`.

### Internal search

Pageviews whose URL carries a search parameter (by default `q`, `query`, `s`, `search`, `keyword`; Settings ›
Tracking & snippets › Internal search) count as searches automatically. For searches without URL parameters, or to
report the number of results (searches with 0 results show under *No results*):

```js
adnek('search', 'red mug', 'Kitchen', 0) // keyword, optional category, optional result count
```

### Time on page and scroll depth

**Time on page** is measured automatically: the tracker reports the visible time of each page when it is hidden or
left (Pages › Avg. time on page). While the page is visible and the visitor used mouse, touch, keyboard or scroll, a
heartbeat sends the engaged time so far after 15 s, then after 30, 60, 120 and every 240 s, so a killed tab keeps its
time. `data-heartbeat="0"` turns the heartbeat off; the snippet sets that when the Behavior feature is off.

**Scroll depth** comes with the same reports while the heartbeat is on: the deepest point the visitor scrolled to, as
the bottom of the viewport in percent of the page height, so a page that fits the screen counts 100 %. It is read
from the page layout only; nothing is stored on the device. Reports: Pages › Avg. scroll depth per page, and
Behavior › Engagement › Scroll depth (the deepest point per visit, in buckets); query ids `avg_scroll_depth` and
`scroll_depth`.

### Web Vitals and content tracking

Both load an extension (`/adnek-ext.js`, under 3.8 KB gzipped, also used for [form and media
analytics](forms-and-media.md), Google Consent Mode and debug mode) only when the snippet asks for it:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1" data-vitals="true" data-content="true"></script>

<a href="/sale" data-adnek-content="Hero banner" data-adnek-content-piece="Winter sale">…</a>
```

A content block reports an impression when half of it is visible (once per page) and an interaction on a click
inside it; piece and target default to the block's first image and link. By hand:
`adnek('content', 'impression' | 'interaction', name, piece, target)`. Web Vitals: Behavior › Performance.

### Cross-domain linking

For visitors who consented, on a website with several registrable domains (`example.com` and `example-shop.de`): turn
on Settings › Privacy › Link visits across domains, list the other domains under Allowed hosts, and copy the snippet
again (it gains `data-cross-domain`). Links to those hosts then carry the consented id as `adnek_xd`. Cookieless
visits need nothing: they continue across a website's domains anyway. Subdomains of one domain need no linking either
([sibling subdomains](multi-domain.md#sibling-subdomains-one-brand-several-hosts)).

### User IDs and user profiles

User IDs tie the visits of a signed-in person together across browsers and devices. They need consent, Settings ›
Privacy › Keep user IDs and `ADNEK_SECRET_KEY` on the server. The tracker keeps the id in memory only, so **call
`setUserId` on every page load while the user is signed in, before the first pageview** (queue it with the stub, next
to `adnek('consent', true)`), and `adnek('setUserId', null)` after logout. A call only after login covers the rest of
that page, not the next one.

```js
adnek('setUserId', 'customer-4711') // a pseudonymous key, never an e-mail address
```

React (single-page app; set it whenever the signed-in user changes, the tracker keeps it across client-side
navigation):

```tsx
useEffect(() => {
  window.adnek?.('setUserId', user ? user.customerId : null)
}, [user])
```

Astro (server-rendered pages: every page load needs it before the script runs):

```astro
---
const customerId = Astro.locals.user?.customerId ?? null
---
<script is:inline define:vars={{ customerId }}>
  window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) }
  if (customerId) window.adnek('setUserId', customerId)
</script>
<script is:inline defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

adnek stores only a keyed hash of the id. The tracker sends the id only with consent (after `adnek('consent', true)`
on the page), so with `data-cookieless` or before consent it never leaves the browser. The collector drops ids
without consent, without *Keep user IDs* or without `ADNEK_SECRET_KEY`, and keeps the event. An empty Traffic › User
IDs report (needs the visitor-data permission) names which of these is missing.

**User profiles.** In Traffic › User IDs, a row's menu › **User profile** opens every visit of the last 366 days that
carried this user ID, from all browsers and devices, with totals, devices, locations and goals
(`GET /api/v1/sites/{id}/users/{user_id}` with the hashed id the report shows). It needs `visits:read` and the
visitor log switch, like visitor profiles, and every view is written to the audit log with the user ID only as a keyed
hash. Profiles are per website or app. **Logged-in users only** (the first entry under Filter) adds the filter
`signed_in = yes`: visits with at least one action that carried a user ID. It works in every report and needs no
visitor-level permission.

## Privacy: cookieless by default, consent optional

**Without consent (the default)** adnek stores no identifier on the visitor's device. The collector derives the
visitor id as `HMAC-SHA256(daily secret salt, site_id, IP, user agent)`, truncated to 64 bits. The salt rotates every
day at midnight in the website's time zone (with cookieless visitors
[recognized across websites and apps](../privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps): in
one time zone for the whole organization), and old salts are deleted after a few days. So the id cannot be linked
across days or websites and cannot be reversed to an IP.

What that means for your numbers:

- A visit that is open at local midnight ends there; its continuation counts as a new visit of a new visitor.
- Over several days a returning visitor without consent counts once per day. The Visitors figure of a multi-day range
  says so in a line under the key figures, with the share of visits that had consent. In an app every launch counts
  as a new visitor.
- Until 2026-12-11 the salt rotated at UTC midnight everywhere. On the day the local-midnight rotation is deployed,
  websites outside UTC see one extra rotation, so visitors active across that moment count twice that day only.

The raw IP never leaves the collector process: events carry it anonymised (IPv4 /24, IPv6 /48) for the location
lookup, or not at all with the setting "store no IP". Sensitive URL parameters (`email`, `token`, `password`, …) are
removed before storage, and [URL rewrite rules](#single-page-apps) can mask ids in paths. Full list and settings:
[privacy and compliance › privacy defaults](../privacy-and-compliance.md#privacy-defaults).

**Device access (not legal advice).** Without consent the tracker reads and stores nothing on the visitor's device: no
cookie, no `localStorage`, no screen size, no `navigator.language`, no client hints. That holds before
`adnek('consent', true)` is called on the page, and always with `data-cookieless="true"` (consent mode *Cookieless
only*, CNIL preset), whatever the page calls. What every browser sends anyway (IP address, user agent,
`Accept-Language`) reaches the collector. The one thing ever stored without consent is a visitor's own
[opt-out](#opt-out), as a cookie of the tracking host, and only when they opt out. Field by field, with a legal-basis
table per mode: [data inventory](../privacy/data-inventory.md).

On that basis the ePrivacy consent requirement is commonly considered not to apply to cookieless counting. You still
process personal data briefly (the IP in memory), so name adnek in your privacy policy, state the legal basis (usually
legitimate interest, Art. 6(1)(f) GDPR) and the retention period (Settings › Privacy, default 25 months), and offer
the opt-out. Check with your data protection officer whether your setup needs consent. If you self-host, you are the
only controller and no data leaves your server.

### Consent

With consent the tracker keeps a random 64-bit id (`adnek_vid`) and sends it with every event (`consent: true`),
together with the screen size and `navigator.language` (and the high-entropy client hints with `data-hints="true"`).
The collector uses it as the visitor id, so returning visitors are recognised across days. The id lives in
`localStorage` of the page's origin, or with `data-cookie-domain="example.com"` in a first-party cookie on that domain,
so `www`, `app` and `timer.example.com` share it. Storing it needs consent under ePrivacy:

```js
adnek('consent', true)  // the visitor accepted: read (or create) the id
adnek('consent', false) // the visitor declined or withdrew: delete the id, back to cookieless counting
```

**Call `adnek('consent', true)` on every page load** while the visitor's consent stands, from your consent banner's
callback (most consent tools report the stored choice on each page load). The tracker reads the stored id only after
this call, so a page that does not call it counts cookieless. Queue the call before the script loads when your
consent tool knows the choice early: then the first pageview carries the id. A call after the first pageview works too:
the worker continues the open visit under the consent id, with its source and campaign
([privacy and compliance](../privacy-and-compliance.md#3-consent-in-the-tracker)). A visitor who declines is still
counted cookieless.

Ready-made callbacks for common consent tools, and `data-consent-mode="gcm"` for Google Consent Mode v2:
[consent managers](consent-managers.md). `adnek('setConsent', true|false)` is the same command under the name most
consent platforms expect.

The **consent mode** (Settings › Privacy) is enforced on the server too. In *Required* mode the collector drops events
without consent. In *Cookieless only* mode it ignores the consent id, and the snippet's `data-cookieless="true"` keeps
the tracker from reading or storing one; replace the snippet on your pages after switching to this mode. Reports can
be filtered by the `consent` dimension (`consented` / `anonymous`).

**Consent required for any tracking** (`data-require-consent="true"`, or `adnek('requireConsent')` queued before the
script loads): if your legal assessment says even cookieless counting needs consent, the tracker sends nothing until
`adnek('consent', true)` on the page. Pageviews and events of the current page wait in memory (at most 30, each with
the URL and title it happened on; engaged-time reports are not held, the next one after consent carries the page's
total) and go out with the consent id once the visitor agrees. `adnek('consent', false)` drops them and deletes the
id; nothing is sent again until the next consent. In this mode visitors who decline or ignore the banner are not
counted at all. Loading the snippet only after consent works too, but loses the page on which the visitor agreed.

Blocked storage (sandboxed iframes, some privacy modes) means no consent id: counting stays cookieless.

### Opt-out

Offer an opt-out in your privacy policy. `adnek('optout')` asks the tracking host (`POST /api/optout`, next to the
event endpoint) to set its cookie `adnek_ignore=1` (13 months, `HttpOnly`, `Secure`) and deletes the consent id.
`adnek('optin')` (`POST /api/optin?site=<id>`) deletes the cookie. Opting in works only from a page of the website: the
request's `Origin` must be one of the hosts of website `site`, otherwise it answers `403` and the cookie stays, so no
other page can revive tracking against the visitor's objection. That holds on a tracking host of one organization; on
a host shared by several organizations (the instance's own host on a shared instance) a page of any of their websites
can opt the visitor back in. The browser sends that cookie with every later request to the tracking host, and the
collector drops those events, also on the [compatible tracking paths](compatibility.md)
(`adnek_collector_dropped_total{reason="optout"}`). The page itself stores and reads nothing, and the opt-out holds on
every website and subdomain that tracks through the same host
([sibling subdomains](multi-domain.md#sibling-subdomains-one-brand-several-hosts)).

It needs a tracking host on your own domain ([multi-domain tracking](multi-domain.md)) or
[first-party serving](first-party.md#opt-out-through-a-proxy): an instance on another domain gets the cookie only where
the browser allows third-party cookies, which Safari does not. The browser still sends requests after an opt-out;
adnek discards them before processing.

The widget from Settings › Privacy shows the state with `GET /api/optout` (`{"opted_out": true}`):

```html
<div id="adnek-optout">
  <input type="checkbox" id="adnek-optout-box" checked>
  <label for="adnek-optout-box">Include my visits in this website's anonymous statistics</label>
  <p id="adnek-optout-status" aria-live="polite"></p>
</div>
<script>
(function () {
  var box = document.getElementById('adnek-optout-box');
  var status = document.getElementById('adnek-optout-status');
  window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) };
  function show() {
    status.textContent = box.checked
      ? 'Your visits are counted anonymously, without cookies.'
      : 'You are opted out. Your visits in this browser are not counted.';
  }
  var s = document.querySelector('script[data-site]');
  if (s) fetch(new URL('optout', new URL(s.dataset.api || 'api/event', s.src)), { credentials: 'include' })
    .then(function (r) { return r.json() })
    .then(function (j) { box.checked = !j.opted_out; show() })
    .catch(function () {});
  box.addEventListener('change', function () { window.adnek(box.checked ? 'optin' : 'optout'); show() });
  show();
})();
</script>
```

### Do Not Track and Global Privacy Control

With the setting `respect_dnt` (default **on**) the collector drops every request with `DNT: 1` or `Sec-GPC: 1`.
Browsers send these headers themselves (Firefox, Brave, DuckDuckGo, Safari with some settings, any browser with a GPC
extension). The response is still `202`, so the page cannot tell. Turn it off per website or app in Settings ›
Privacy or with `PATCH /api/v1/sites/{id}/privacy {"respect_dnt": false}` if your legal basis allows it.

### Visits log and visitor profiles

Behavior › Visits log (`GET /api/v1/sites/{id}/visits`, `…/visits/{visit_id}`, `…/visitors/{visitor_id}`) shows single
visits: time, duration, pages, source, city, region and country as text, device, browser and OS family, converted
goals and orders. It never shows an IP address (none is stored), the user agent, full URLs with query strings or
custom properties. The stored visitor id never leaves the server: the UI and API use opaque keys bound to the website
or app ("Visitor 3fK9xQ").

A cookieless visitor id lives one day (midnight to midnight in its time zone), so a profile without consent covers one
day; with consent (`adnek_vid`) it covers the last 366 days. Access needs the `visits:read` permission (Owner, Admin,
Admin for the website or app, or the visitor data add-on) and the switch Settings › General › Visitor log (on by
default; turn it off to keep visitor-level data out of reach entirely). Every view is written to the audit log, with
visitor ids only as a keyed hash. Over MCP, `list_visits`, `get_visit` and `get_visitor_profile` follow the same
permission, switch and audit ([MCP](../mcp.md)).

Only an action starts a visit: a pageview, event, search, outlink, download, content interaction, cart update or order,
and in apps also the first launch after an install or update and an error. Passive events join the open visit and never
start one: time on page, product views, content impressions, forms, media and errors of websites and backends. Such
an event after the visit has ended (a tab left open longer than `ADNEK_SESSION_TIMEOUT`) still counts in its own
report (forms, media, content, product views, errors) without a visit; a late time-on-page report is dropped, since it
belongs to a page of the ended visit. Visits that an earlier release opened for such an event alone show as
"0 s · 0 actions" in the log; `adnek repair-sessions` removes them for closed days
([command reference](../operations.md#command-reference)).

## Content-Security-Policy on your website

If your website sends a CSP, allow the adnek host for the script and for the beacon:

```
script-src 'self' https://analytics.example.com;
connect-src 'self' https://analytics.example.com;
```

`sendBeacon` and `fetch` are both governed by `connect-src`. With a tracking domain ([multi-domain
tracking](multi-domain.md)) the host is your own subdomain; Settings › Tracking & snippets › Data flow shows the exact
line. With [first-party serving](first-party.md) both become `'self'`. The [queue
stub](#calling-adnek-before-the-script-has-loaded) is an inline script: move it into one of your files or allow it
with a hash or nonce. `adnek.js` uses no `eval`, no inline styles and injects nothing but its own extensions.

## CORS and cross-origin behaviour

`/adnek.js` and `/api/event` answer `Access-Control-Allow-Origin: *` (`POST, OPTIONS`, `Content-Type` allowed,
preflight cached 24 h), so any website can embed the script and send events. Events are simple requests: the browser
sends them with the tracking host's cookies (only the opt-out cookie is read) and does not read the response. The
opt-out endpoints (`/api/optout`, `/api/optin`) answer the page's own origin with
`Access-Control-Allow-Credentials: true`, because the widget reads `GET /api/optout` with credentials. adnek's own
security headers (CSP, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`, HSTS on HTTPS) do not
restrict this: no `Cross-Origin-Resource-Policy` is sent.

## Attribution, retention and paths

These analyses need no extra tracking code. They read the pageviews, events and goals you already send.

### Attribution across visits

Goal reports count a conversion on the visit it happened in. Where conversions come from (a goal's Channels and Entry
pages) can also credit the visits before it: pick a model above the breakdowns, **Last non-direct** by default.

| Model | Credit of one conversion |
|---|---|
| Last non-direct | The last visit that did not come in direct; the converting visit if all did |
| First touch | The first visit in the lookback window |
| Linear | Every visit in the window the same share |
| Position-based | 40 % the first, 40 % the last, 20 % shared by the visits between |
| Time decay | Every visit in the window, its share halving with every **half-life** (1, 3, 7, 14 or 30 days; 7 by default) it lies before the conversion, counted in whole days |
| Last touch | The last visit before the conversion, which is the converting visit: the same credit as *Converting visit*, named for comparison with other tools |
| Converting visit | The converting visit only (the visit-level count) |

The lookback window is 30 or 90 days. Visits are joined only per person: a **user ID**, or a **consented visitor
ID** (with the user ID it carried in any of its visits). Cookieless visitor IDs change every day, so a conversion
without consent and without a user ID keeps its converting visit as the only touch under every model; the report says
how many conversions were credited across visits. Under Linear, Position-based and Time decay, shares are fractions,
so rows show two decimals; they always add up to the conversions. A goal with a value splits its revenue the same way.
Models are evaluated at query time, like goals, over the whole history that is still retained. While filters are set,
the breakdowns stay visit-level.

API: `POST /api/v1/sites/{id}/attribution` with
`{"from":"2026-03-01","to":"2026-03-31","conversion":"goal:7","dimension":"channel","model":"time_decay","half_life_days":7,"lookback_days":90}`
(`model`: `last_non_direct`, `first_touch`, `linear`, `position_based`, `time_decay` with `half_life_days` 1-90,
`last_touch` or `visit`; `conversion`: `conversions` for any goal, `goal:<id>` or `orders`; dimensions `channel`,
`custom_channel`, `referrer_host`, `search_engine`, `social_network`, `utm_*`, `entry_page`; range up to 92 days); MCP
`get_attribution`.

### Retention cohorts

Behavior › Retention groups people by the day, week (Monday to Sunday) or month of their first **start** action in the
date range and shows, per later period, how many of them **came back**. The start is the first visit (no visit in the
year before), a goal or a custom event; coming back is any visit, a goal or a custom event. "Of the people who did
their first workout in week 40, how many trained in weeks 41 to 48" is start and return `workout`, by week. Each cell
shows the share and the number of people. *All cohorts* is the average over the cohorts whose period has ended;
figures of a period that is still running are in italics. The range widens to whole periods: day cohorts cover up to
92 days, weeks 371, months 731. The table shows 14 days, 8 weeks or 6 months after each cohort.

A person is a **consented visitor ID** (*Visitors with consent*) or a **user ID** (*Users*, across devices).
Cookieless visitor IDs change every day, so a visitor without consent can never come back in a later period: they are
left out, and an empty table says how many there were. **Retention therefore needs consent or user IDs.** On a group,
a person counts once across its websites and apps only when the organization recognizes that kind of ID across them
(consented IDs for visitors, user IDs for users); otherwise each website or app counts its own people. Filters select
visits, as in funnels: only actions of matching visits count. The table holds aggregates only.

API: `POST /api/v1/sites/{id}/retention` with
`{"from":"2026-10-01","to":"2026-11-30","granularity":"week","by":"user","entry":{"type":"event_name","value":"workout"},"return":{"type":"event_name","value":"workout"}}`
(`entry.type`: `first_visit`, `goal_id` or `event_name`; `return.type`: `any_visit`, `goal_id` or `event_name`;
optional `periods` and `filters`; needs `stats:read`); MCP `get_retention`.

For apps, the active-user metrics `dau`, `wau`, `mau` and `stickiness` give the same picture without cohorts
([apps](mobile-apps.md#what-apps-show)).

### Paths

Behavior › Paths shows the sequences of pages (screens in apps) visitors went through, step by step, as a Sankey
diagram: one column per step, each page a bar sized by its visits, ribbons to the pages of the next step. Paths start
at the **entry page** (default), at a chosen page (*From a page*: what visitors did after it) or run backwards to one
(*To a page*: how they got there; the chosen page is on the right). Choose 2 to 10 steps. Each step shows its five
most visited pages; the rest is one *Others* bar. A step's header and each bar say how many paths end there: visitors
who left (forward) or entered there (backward). Hover or focus a bar to highlight its ribbons; the table view lists
every bar with its figures.

One path per visit that started in the date range: its pageviews in order, where the same page twice in a row counts
once, and custom events, outlinks and downloads are skipped. With a chosen page, a visit's path starts (or ends) at its
first pageview of that page; visits without it are left out. Filters select visits, as in funnels. Paths are per
website or app, so groups have none. The figures are aggregates, computed at query time over up to 92 days.

API: `POST /api/v1/sites/{id}/paths` with `{"from":"2026-11-01","to":"2026-11-30","start_page":"/pricing","steps":4}`
(`start_page` or `end_page`, `steps` 2-10, `nodes` 1-20 pages per step, optional `filters`; needs `stats:read`); MCP
`get_paths`.

## Reference

### Snippet attributes

| Attribute | Default | Meaning |
|---|---|---|
| `data-site` | required | Numeric id of the website (`site_id`). Without a valid positive integer the script does nothing. |
| `data-api` | `<script origin>/api/event` | Where events go. Absolute or root-relative (`/stats/event`). Needed when you proxy the script under another path ([first-party serving](first-party.md)); the snippet of a website with a tracking domain sets `https://<tracking domain>/e`. |
| `data-spa` | on | `"false"` turns off automatic pageviews on `history.pushState`, `replaceState` and `popstate`. |
| `data-spa-query` | none | `"ignore"`: an SPA navigation that changes only the query string is no pageview. `"ignore tab page"`: the same, except when one of the listed query keys changes ([single-page apps](#single-page-apps)). |
| `data-exclude` | none | Paths (space or comma separated, `*` matches any characters, the pattern covers the whole path) from which nothing is sent, such as `"/admin/* /account"`. |
| `data-domains` | none | The website's own domains (space or comma separated); links to them **and their subdomains** are no outlinks. Set by the snippet. Separate from `data-cross-domain`. |
| `data-cookie-domain` | none | A registrable domain such as `"example.com"`: after consent, the consent id `adnek_vid` is a first-party cookie on it (SameSite=Lax, Secure, 393 days) instead of `localStorage`, so sibling subdomains share one visitor ([sibling subdomains](multi-domain.md#sibling-subdomains-one-brand-several-hosts)). Set by the snippet when the tracking host is on the website's registrable domain and no other website of the organization is. |
| `data-cross-domain` | none | Hosts (space or comma separated) whose links carry the consented visitor id `adnek_xd`. Set by the snippet from cross-domain linking or from recognizing visitors across websites and apps ([cross-domain linking](#cross-domain-linking)). |
| `data-require-consent` | off | `"true"`: send nothing until `adnek('consent', true)`; events wait in memory ([consent](#consent)). Set by the snippet in consent mode *Required*. |
| `data-cookieless` | off | `"true"`: never read or store a visitor id, even after `adnek('consent', true)`. Set by the snippet in consent mode *Cookieless only* (CNIL preset). |
| `data-consent-mode` | none | `"gcm"`: consent follows the `analytics_storage` updates of Google Consent Mode v2 in the `dataLayer`; loads `adnek-ext.js` ([consent managers](consent-managers.md#google-consent-mode-v2)). Not set by the snippet: add it yourself. |
| `data-hints` | off | `"true"`: read the high-entropy client hints (OS version, Android device model) for device detection, only with consent given before the first pageview and never with `data-cookieless`. |
| `data-heartbeat` | `15` | Seconds until the first heartbeat ([time on page](#time-on-page-and-scroll-depth)). `"0"` turns it off: time is then sent only when the page is hidden or left, without scroll depth. Set to `0` by the snippet when the Behavior feature is off. |
| `data-outlinks`, `data-downloads` | on | `"false"` turns off automatic outlink or download tracking. |
| `data-404` | off | `"true"` on your not-found page template: the first pageview carries `status=404` ([not-found pages](#not-found-pages-404)). |
| `data-vitals`, `data-content` | off | `"true"` loads the extension for Web Vitals or content tracking from next to the script: `/adnek-ext.js`, or `/a-ext.js` for `/a.js` (`<name>-ext.js` for `<name>.js`). Set by the snippet from the Performance and Content features. |
| `data-forms`, `data-media` | off | `"true"` loads the same extension for [form or media analytics](forms-and-media.md). Set by the snippet from the features. |
| `data-errors` | off | `"true"` loads `adnek-errors.js` (`<name>-errors.js`), reports uncaught JavaScript errors and unhandled rejections, and enables `adnek('exception', …)` ([error tracking](errors.md)). Set by the snippet from the Errors feature. |
| `data-release`, `data-env` | none | The version of your code (up to 64 characters) and its environment (up to 32 of `a-z`, `0-9`, `_`, `-`), sent with every error. Set them from your build; the snippet does not ([releases](errors.md#releases-and-environments)). |
| `data-heatmaps`, `data-heatmaps-consent` | off | The percent of page loads that record [heatmaps](heatmaps.md), which load `adnek-hm.js`; `"true"` sends heatmap data only after consent. Set by the snippet from the Heatmaps feature and the privacy profile. |
| `data-recordings`, `data-recordings-text` | off | [Session recordings](recordings.md): the share of consented visits to record in percent, and `"true"` to show page text. After `adnek('consent', true)` the tracker loads `adnek-rec.js` (`<name>-rec.js`). Set by the snippet from the Recordings feature. |
| `data-debug` | off | `"true"` (or `?adnek_debug=1` in the page URL): every event goes by `fetch` and its fate is logged to the browser console, including why the server dropped it ([troubleshooting](#troubleshooting)). For testing; remove it again. |

### JavaScript commands

Call them as `adnek(command, …)`, through the [queue stub](#calling-adnek-before-the-script-has-loaded) when they may
run before the script. The npm package exports the same as functions.

| Command | npm | What it does |
|---|---|---|
| `adnek('pageview', {url?, title?, props?})` | `pageview()` | A pageview, optionally with a virtual URL and title ([manual pageviews](#manual-pageviews)) |
| `adnek('notfound')` | `notFound()` | A pageview with `status=404` |
| `adnek('event', name, {value?, props?})` | `event()` | A custom event ([custom events](#custom-events-values-and-properties)) |
| `adnek('goal', id, revenue?)` | `goal()` | The event `goal:<id>` that a manual goal counts ([goals](#goals-and-funnel-steps-on-events-and-properties)) |
| `adnek('set', props, {scope?})` | `set()` | Sticky properties for the visit or the page ([sticky properties](#sticky-properties-and-content-groups)) |
| `adnek('product_view', item)`, `adnek('cart_update', cart)`, `adnek('order', order)` | `productView()`, `cartUpdate()`, `order()` | [Ecommerce](#ecommerce-product-views-carts-and-orders) |
| `adnek('search', keyword, category?, count?)` | `search()` | An [internal search](#internal-search) |
| `adnek('content', 'impression' \| 'interaction', name, piece?, target?)` | `trackContent()` | [Content tracking](#web-vitals-and-content-tracking) by hand |
| `adnek('consent', granted)`, `adnek('setConsent', granted)` | `consent()` | The visitor's consent decision ([consent](#consent)) |
| `adnek('requireConsent')` | `requireConsent()` | Hold every event until consent, like `data-require-consent="true"`; call it before the first pageview |
| `adnek('optout')`, `adnek('optin')` | `optout()`, `optin()` | [Opt-out](#opt-out) on the tracking host |
| `adnek('setUserId', id \| null)` | `setUserId()` | The signed-in user's pseudonymous id ([user IDs](#user-ids-and-user-profiles)) |
| `adnek('exception', error, {handled?, props?})` | `captureException()` | A caught error; needs `data-errors` ([error tracking](errors.md#report-errors-yourself)) |
| `adnek('getVisitorId', callback)` | `getVisitorId()` (returns it) | The consented visitor id, or `undefined` |
| `adnek('getPage', callback)` | – | The current page's URL and title (empty strings before the first pageview) |

## Troubleshooting

Start with the browser's network tab: every tracked action is one `POST …/api/event` (or `…/e`).

**Settings › Tracking & snippets › Status** (and the first-run card on the Overview) lists the events dropped in the
last hour by reason, with what to do, such as "12 events dropped in the last hour: 9 × Do Not Track or Global Privacy
Control". The counts hold no IP address, user agent or URL (`GET /api/v1/sites/{id}/drops`). They are kept in memory:
with `ADNEK_VALKEY_URL` every collector replica shares them; without it only a process that runs the collector itself
(`ADNEK_ROLES=all`) can show them.

**Debug mode.** Open a page with `?adnek_debug=1`, or add `data-debug="true"` to the snippet. The console then shows
`adnek: pageview accepted`, `adnek: pageview dnt`, `adnek: event held until consent` and so on. The collector answers
a request that carries `adnek_debug=1` with `X-Adnek-Drop: <reason>`, only for that request's own events.
`uid_no_consent`, `uid_disabled` and `uid_no_key` mean the event was kept without its user id. `adnek_debug` is
removed from stored URLs like the other default parameters.

| Symptom | Cause and fix |
|---|---|
| No request at all | Snippet missing, or `data-site` is not a positive integer; an ad blocker ([serve first-party](first-party.md)); the CSP blocks the script (the console shows a CSP error, see [CSP](#content-security-policy-on-your-website)). |
| `400` `unknown site` | Wrong `data-site` id, or the website or app was created after the server started: the collector reloads them every 30 s (`ADNEK_SITE_REFRESH_INTERVAL`) and on a miss. Wait and retry. |
| `400` with another `detail` | The payload breaks a rule ([server-side tracking](server-side.md#fields)); `detail` names it. One invalid event rejects the whole batch. |
| `429` | Too many events from one address (`ADNEK_COLLECTOR_RATE`, [abuse limits](../configuration.md#abuse-limits)). |
| `202` but nothing in reports | The request was dropped on purpose. Debug mode (above) and Settings › Tracking & snippets › Status name the reason; see the table below. |
| Headless tests not counted | Headless Chrome sends `HeadlessChrome` in its user agent and is dropped as a bot. Set a normal user agent in Playwright or Puppeteer (`userAgent` option), as `examples/website/e2e` does. |
| Testing with curl | `curl`'s default agent is a bot: pass `-A 'Mozilla/5.0 …'` ([server-side tracking](server-side.md)). |
| Data shows up late | Events are written in batches (every 1 s by default, `ADNEK_INGEST_FLUSH_INTERVAL`); Realtime refreshes every 5 s. More than a few seconds means the worker lags: check the `adnek` logs and `/readyz`. |
| `503` from `/api/event` | Queue or daily salt unavailable (startup, NATS or Postgres down). Browsers do not retry beacons; check `/readyz`. |
| All visitors from one place, few visitors | adnek sees your proxy's IP. Set `ADNEK_TRUSTED_PROXIES` to the proxy CIDRs and make the proxy send `X-Forwarded-For` ([first-party serving](first-party.md)). |
| SPA route changes missing | `data-spa="false"` is set, a hash router (fragments are ignored), `data-spa-query="ignore"` and only the query changed, the path is in `data-exclude`, or the router changes the URL without the History API: send `adnek('pageview')` yourself. |
| Every route counted twice | Remove your own `adnek('pageview')` calls on route change; the tracker already counts them. |
| Outlink or download missing | Not an `<a href>` (for example `window.open`), a non-http link, or a same-host link without a file extension: send an event yourself. |
| Feature data missing (heatmaps, forms, errors, recordings) | The snippet on the page is older than the feature switch: copy it again. Behind a proxy, the extension files (`<name>-ext.js`, `-hm.js`, `-errors.js`, `-rec.js`) must be proxied too ([first-party serving](first-party.md#proxy-through-your-website)). |

Drop reasons, counted in `adnek_collector_dropped_total{source,reason}` on `:9090/metrics` (`source` names the
endpoint). Every one of them is answered `202`:

| Reason | Why |
|---|---|
| `optout` | The request carries the tracking host's opt-out cookie `adnek_ignore`. |
| `bot` | A known bot, crawler, link preview, monitor, script or headless browser, or no user agent. Status names the kind ([bot filtering](#bot-filtering)). |
| `dnt` | `DNT: 1` or `Sec-GPC: 1` with `respect_dnt` on. |
| `ip`, `user_agent` | The exclusion lists in Settings › Privacy, often your own office IP. |
| `host` | The page URL's host is not the website's domain, a subdomain of it or one of its allowed hosts (Settings › Privacy), such as a staging host or `localhost`. |
| `tracking_host` | Strict host check is on and the event did not arrive through the website's tracking host ([multi-domain](multi-domain.md)). |
| `consent` | Consent mode *Required* and the event has no consent; or heatmap data without consent where the privacy profile needs it. |
| `no_key`, `key_origin` | No token or key while *Accept events without a key* is off, or a key sent from an origin it does not allow ([server-side tracking](server-side.md#credentials)). |
| `stale` | An [app event](mobile-apps.md) queued on the device for more than 24 hours. |
| `exception_rate` | More errors per second than the website's limit ([error tracking](errors.md#limits)). |
| `feature` | Heatmap data from an old snippet after the Heatmaps feature was turned off. |
| `site_deleted` | The website or app is in the trash ([restorable for 30 days](../api.md#delete-and-restore-websites-and-apps)). |
| `ping`, `unsupported` | The [compatible tracking endpoint](compatibility.md) only. |

### Bot filtering

The collector drops bot requests before it reads them (`202`, nothing stored as a visit). It recognises a bot by its
user agent:

- **The bot list:** about 1,500 patterns from the community list
  [crawler-user-agents](https://github.com/monperrus/crawler-user-agents) (MIT), embedded in the binary and updated
  with adnek releases. No request leaves your server.
- **Rules for bots the list does not know yet:** any word ending in `bot` (not CUBOT phones), `crawler`, `spider`,
  `headless`, `curl/`, `wget/`, `python-requests`, words ending in `preview` (a bare "Preview" is a beta browser), and
  an empty user agent. User agents starting with `adnek-` (the app SDKs and your own backends) are never bots.

Link previews (Slack, WhatsApp, Facebook, LinkedIn, Discord, …) count as bots: they fetch a page to draw a card, and no
person reads it. In-app browsers of these apps send a normal browser user agent and are counted.

Settings › Tracking & snippets › Status shows the bots dropped in the last hour per website by kind:

| Kind (`X-Adnek-Drop`) | What it is |
|---|---|
| Search engines (`bot_search`) | Googlebot, Bingbot, Applebot, YandexBot, … |
| AI crawlers and agents (`bot_ai`) | GPTBot, ClaudeBot, PerplexityBot, CCBot, and agents that fetch a page for a user (ChatGPT-User) |
| Link previews (`bot_preview`) | Slack, WhatsApp, Telegram, Facebook, X, LinkedIn, Discord, Pinterest |
| Uptime and speed monitors (`bot_monitor`) | UptimeRobot, Pingdom, Site24x7, Lighthouse, WebPageTest |
| Scripts and headless browsers (`bot_automation`) | Headless Chrome, PhantomJS, curl, wget, HTTP libraries (`python-requests`, `Go-http-client`, `okhttp`, `axios`, `node-fetch`, …) |
| Other crawlers (`bot_crawler`) | SEO tools, ad verification, security scanners, archives, feed readers, unknown `…bot` agents |
| No user agent (`bot_no_ua`) | Requests without a `User-Agent` header |

Pageviews of dropped bots are kept as bot hits for the [Bots and AI traffic reports](bots-and-ai.md). Bots that do not
run JavaScript appear there only from [server logs](server-logs.md) or [Cloudflare](cloudflare.md).
`adnek_collector_dropped_total` counts them all under `reason="bot"`. Your own automated tests show up under "Scripts
and headless browsers": give them a normal browser user agent. [Server-side tracking](server-side.md) must forward the
visitor's user agent, also because an HTTP library's default agent is dropped.

**Suspected bots in reports.** Some bots send a real browser user agent (headless browsers with a spoofed agent, uptime
checks that load the page in a browser). The visit dimension **Suspected bot** (`visit_bot`) flags visits with 3 or more
actions within 1 second, faster than a person clicks. Filter `visit_bot` is `not suspected` to leave them out, or save
that as a segment. It is computed at query time, so it applies to past visits too. It is a heuristic: a page that sends
several events on load and redirects at once can trip it.

adnek does not drop datacenter IP ranges: visitors behind cloud proxies (many company networks) and VPNs would be
dropped with them, and no small, permissively licensed range list is kept current.

## What has been verified

Run against the production compose stack (`docker-compose.prod.yml`, Caddy with `tls internal`, isolated project) on
2026-12-10:

- `examples/website/e2e` (Playwright 1.65, Chromium) passed: 7 pageviews (`/`, `/about.html`, `/privacy.html`,
  `/app/`, `/app/reports` twice via `pushState` + `popstate`, `/app/settings`), the `signup_click` event with
  `props.plan = pro`, 1 outlink, 1 download, 1 visit with channel `email` and entry page `/`, 0 pageviews while opted
  out, 1 visit after consent; all read back through `POST /api/v1/query`.

Sticky properties, content groups, Google Consent Mode, manual goals and URL rewrite rules are newer than this run and
covered by unit and integration tests only.
