# Tracking: adding adnek to a website

How to put adnek on a website, track single-page apps, custom events and ecommerce, handle consent, and debug when
numbers do not show up. Everything here is checked against the tracker (`tracker/src/tracker.ts`) and the collector
(`internal/collector/collector.go`). A working demo with all of it, plus a Playwright test, is in
[`examples/website`](../../examples/website).

More in this section:

| Guide | Contents |
|---|---|
| [First-party serving](first-party.md) | Serve the script and beacon from your own domain through nginx, Caddy, Traefik or a Cloudflare Worker (ad blockers) |
| [Multi-domain tracking](multi-domain.md) | One instance, many websites, each tracked through a subdomain of its own domain |
| [Server-side tracking](server-side.md) | The HTTP API for events from your backend (curl, Node.js, Python, PHP) |
| [Mobile and desktop apps](mobile-apps.md) | App SDKs (Flutter), apps in adnek, crash reports and the app wire protocol |
| [Compatibility with existing tracking code](compatibility.md) | Send data from existing tracking code and SDKs by changing the tracker URL |
| [Consent managers](consent-managers.md) | Callbacks for Usercentrics, Cookiebot, OneTrust, Klaro, consentmanager.net, Borlabs Cookie and Google Consent Mode v2 |
| [Privacy and compliance](../privacy-and-compliance.md) | Presets (Standard, CNIL exemption, Strict EU), consent, GDPR tools |

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout. If the website has a
**tracking domain** (a subdomain of the website's own domain served by adnek, e.g. `analytics.example.org` for
`www.example.org`), use that host instead wherever this guide loads `adnek.js` or posts events: the snippet in
Settings › Tracking & snippets already does. Setup: [multi-domain tracking](multi-domain.md).

## The snippet

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

Copy it from Settings › Tracking & snippets: adnek builds it in one place (the `snippet` field of
`GET /api/v1/sites/{id}`) with every attribute the website's settings call for: `data-require-consent` or
`data-cookieless` from the consent mode, `data-vitals`, `data-content` and `data-heartbeat` from the features,
`data-domains` from its domain and allowed hosts, `data-cookie-domain` when its tracking host is on its own registrable
domain (and no other website of the organization is), and `data-cross-domain` from cross-domain linking or from recognizing visitors across websites and apps.
The first-run card, ⌘K "Copy tracking snippet", the setup wizard and `adnek bootstrap` print the same snippet. After
changing those settings, update the snippet on your pages.
The script is about 6.4 KB minified (3.1 KB gzipped), reads and stores nothing on the device without consent, has no
dependencies and never throws into your page.
Put it in `<head>`. `defer` and `async` both work; `defer` keeps execution order with your own deferred scripts.

| Attribute | Default | Meaning |
|---|---|---|
| `data-site` | required | Numeric id of the website (`site_id`). Without a valid positive integer the script does nothing. |
| `data-api` | `<script origin>/api/event` | Where events are sent. Absolute or root-relative (`/stats/event`). Needed when you proxy the script under another path ([first-party serving](first-party.md)). |
| `data-spa` | on | `"false"` disables automatic pageviews on `history.pushState` / `replaceState` / `popstate`. |
| `data-spa-query` | none | `"ignore"`: an SPA navigation that changes only the query string (filters, tabs, search as you type) is no pageview. `"ignore tab page"`: the same, except when one of the listed query keys changes ([single-page apps](#single-page-apps)). |
| `data-exclude` | none | Paths (space or comma separated, `*` matches any characters, the pattern covers the whole path) from which nothing is sent, e.g. `"/admin/* /account"`. |
| `data-domains` | none | The website's own domains (space or comma separated); links to them **and their subdomains** are no outlinks, e.g. `"example.com"` on `www.example.com` for links to `app.example.com`. Set by the snippet. Separate from `data-cross-domain`. |
| `data-cookie-domain` | none | A registrable domain such as `"example.com"`: after consent the consent id `adnek_vid` is a first-party cookie on it (SameSite=Lax, Secure, 393 days) instead of `localStorage`, so sibling subdomains share one visitor ([sibling subdomains](multi-domain.md#sibling-subdomains-one-brand-several-hosts)). |
| `data-hints` | off | `"true"`: read the high-entropy client hints (OS version, Android device model) for device detection, only with consent given before the first pageview and never with `data-cookieless`. |
| `data-debug` | off | `"true"` (or `?adnek_debug=1` in the page URL): every event goes by `fetch` and its fate is logged to the browser console, including why the server dropped it ([troubleshooting](#troubleshooting)). For testing; remove it again. |
| `data-outlinks` | on | `"false"` disables automatic outlink tracking (clicks on `http(s)` links to another host). |
| `data-404` | off | `"true"` on your not-found page template: the first pageview carries `status=404` ([not-found pages](#not-found-pages-404)). |
| `data-heartbeat` | 15 | Seconds until the first heartbeat: while the page is visible and the visitor used mouse, touch, keyboard or scroll since the last request, the engaged time so far is sent after 15 s, then after 30, 60, 120 and every 240 s. Keeps time on page and visit duration when a tab or browser is killed. `"0"` turns it off (time is then sent only when the page is hidden or left). |
| `data-require-consent` | off | `"true"`: send nothing until `adnek('consent', true)`; events wait in memory ([consent](#privacy-cookieless-by-default-consent-optional)). Same as queuing `adnek('requireConsent')`. |
| `data-downloads` | on | `"false"` disables automatic download tracking (links with a `download` attribute or a file extension such as `.pdf`, `.zip`, `.docx`, `.mp4`, `.csv`, `.dmg`, `.exe`). |
| `data-cookieless` | off | `"true"`: the tracker never reads or stores a visitor id, even after `adnek('setConsent', true)`. The snippet of websites in consent mode *cookieless* (CNIL preset) carries it ([consent](#privacy-cookieless-by-default-consent-optional)). |
| `data-vitals`, `data-content` | off | `"true"` loads `/adnek-ext.js` for Web Vitals or content tracking ([tracking extensions](#tracking-extensions)). |
| `data-cross-domain` | none | Hosts (space or comma separated) whose links carry the consented visitor id `adnek_xd`; set by the snippet when cross-domain linking is on ([tracking extensions](#tracking-extensions)). |

The script finds its own tag through `document.currentScript`, or the first `script[data-site]` when it is loaded
dynamically. Loaded twice, the second copy does nothing.

What is sent automatically:

- **A pageview** on load. For pages prerendered by speculation rules it waits until the page is actually shown.
- **A pageview per route change** in single-page apps (see [single-page apps](#single-page-apps)). The URL fragment (`#…`) is ignored, so
  anchor jumps and hash routers do not create pageviews.
- **Outlinks and downloads** on click and middle-click (`click` + `auxclick`, captured, passive). The event name is
  the link target URL.

Each event carries the page URL (max 2048 characters), the referrer and the page title; with consent also the screen
size (`1920x1080`) and `navigator.language` (without consent the collector takes the language from the
`Accept-Language` header). It is sent with `navigator.sendBeacon` (falling back to
`fetch(…, {keepalive: true, credentials: 'include'})`) as `text/plain` JSON, so the browser sends no CORS preflight.
**Cookies:** `sendBeacon` always sends the cookies the browser holds for the tracking host. With a tracking host
on your own domain (`analytics.example.com`) that includes every cookie scoped to `.example.com`, such as a
domain-wide session cookie of your app. adnek reads only its own opt-out cookie `adnek_ignore` and ignores the rest,
but they pass through every proxy in front of it: the shipped Caddy configuration (`deploy/compose/Caddyfile`)
removes every other cookie on tracking hosts, and [multi-domain tracking](multi-domain.md#cookies-on-a-tracking-host)
shows the same for nginx and Kubernetes ingress.

### Calling `adnek()` before the script has loaded

Add the queue stub once before any call. Calls made before `adnek.js` runs are replayed in order:

```html
<script>window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) }</script>
```

Under a strict Content-Security-Policy put that line at the top of one of your own script files instead
(the demo does this in `site.js`).

## Single-page apps

With the default `data-spa`, adnek patches `history.pushState` / `replaceState` and listens to `popstate`. A pageview
is sent only when the URL (without fragment) changes. Every router that uses the History API works without code:
React Router, TanStack Router, Next.js, Vue Router, Nuxt, SvelteKit, Angular, Astro view transitions.

The pageview waits one task after the URL change, so routers that set `document.title` right after navigating
(most of them) send the new title. Several URL changes in one task (a redirect: `pushState` and then
`replaceState`) make one pageview, for the final URL.

**Query strings.** Routers often keep filter, tab and search state in the query and update it with `replaceState`
on every keystroke; each change would be a pageview. `data-spa-query="ignore"` makes query-only changes no
pageview (the URL sent still has the query); `data-spa-query="ignore tab"` still counts a change of `?tab=`.
A path change is always a pageview.

**Excluded areas.** `data-exclude="/admin/* /internal/*"` sends nothing at all (no pageview, no event) from
matching paths. `*` matches any characters, including `/`; the pattern must match the whole path.

**IDs in paths.** App paths such as `/workouts/7f3a…` or `/u/anna` fragment the Pages report and can be personal
data. Send a masked virtual URL instead (next section) with `data-spa="false"`, or keep personal data out of paths.

### React (Vite, Create React App, React Router)

`index.html`:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

Custom events from components:

```tsx
declare global {
  interface Window {
    adnek?: (cmd: string, ...args: unknown[]) => void
  }
}

export const track = (name: string, opts?: { value?: number; props?: Record<string, string | number | boolean> }) =>
  window.adnek?.('event', name, opts)

// <button onClick={() => track('signup_click', { props: { plan: 'pro' } })}>Sign up</button>
```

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

`next/script` injects the tag dynamically, so the tracker finds it via `script[data-site]`. Client-side
navigation goes through `history.pushState` and is tracked. Do not add a `useEffect` that calls
`adnek('pageview')` on route change: that double-counts.

### Vue 3 and Nuxt 3

Vue (Vite): put the snippet in `index.html`. Nuxt:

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
`pushState` and is tracked; the script is loaded once and keeps running across navigations.

### Plain HTML / server-rendered websites

Put the snippet in the shared `<head>` template. Nothing else is needed.

### Manual pageviews

For routers that do not use the History API (hash routers, iframes, virtual pageviews), turn automatic SPA
tracking off and send pageviews yourself after the URL changed:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1" data-spa="false"></script>
```

```js
window.adnek('pageview') // uses the current location.href, referrer and title
window.adnek('pageview', { url: '/workouts/:id', title: 'Workout' }) // a virtual or masked URL
window.adnek('pageview', { props: { plan: 'pro', page_type: 'exercise' } }) // with custom properties
```

`url` may be relative to the page; `title` replaces `document.title`; `props` follow the rules of
[event properties](#custom-events-values-and-properties) and can be reported as custom dimensions. Engaged time is
reported for the virtual URL. A virtual pageview with automatic SPA tracking on is counted in addition to the
automatic one, so turn `data-spa` off when you send your own.

The URL fragment is always stripped, so for hash routes use `history.replaceState` to put the route into the path
or query, or accept that all hash routes count as one page.

## Custom events, values and properties

```js
adnek('event', 'signup_click')
adnek('event', 'purchase', { value: 49.9, props: { plan: 'pro', billing: 'yearly' } })
```

| Field | Rules (collector) |
|---|---|
| name | 1–200 characters, required. |
| `value` | Finite number (e.g. revenue in the website's currency). Anything else is dropped. |
| `props` | Up to 30 keys matching `^[A-Za-z0-9_.-]{1,64}$`; values become strings of at most 256 characters. The tracker silently drops invalid keys and `null` values so one bad prop cannot reject the event. |

Query them as the `event_name` dimension, the `events` metric and `props.<key>` dimensions, e.g.
`{"metrics":["events"],"dimensions":["props.plan"],"filters":[{"dimension":"event_name","op":"eq","values":["purchase"]}]}`.
An event's detail page (Events › an event name) shows its properties of the last 30 days as tabs, and the Explorer
and Settings › Custom dimensions suggest the keys; `GET /api/v1/sites/{id}/event-props[?event=<name>]` (MCP
`list_event_props`) lists them, most used first (top 50).

Properties that carry numbers can be added up or averaged: the metrics `sum:props.<key>` and `avg:props.<key>` read
the property as a number (values that are no finite number are skipped; `avg` is empty when none is a number), e.g.
`{"metrics":["sum:props.duration_min","avg:props.duration_min"],"dimensions":["props.type"],"filters":[{"dimension":"event_name","op":"eq","values":["workout_completed"]}]}`.
They count per action, so they do not combine with visit-level metrics such as `bounce_rate`.

### Goals and funnel steps on events and properties

Goals of type `event_name` turn an event into a conversion. Like every goal they are evaluated on the stored events
when a report runs, so a new or changed goal also counts the past.

- **Property conditions:** an event goal, and an event step of a funnel, can require up to 5 property conditions
  that must all hold on the same event: `eq` (is), `neq` (is not; also true when the event lacks the property),
  `contains` and `starts_with`, case-sensitive. Example: `subscription_started` where `plan` is `pro`. Regular
  expressions are not offered (they could make reports slow).
- **Value:** a fixed amount per conversion, or **the event's value** (`value_mode: "event"`): revenue is the `value`
  sent with the converting event (the highest one per visit, since a visit converts a goal once), the fixed amount
  where the event sent none. `adnek('event', 'purchase', { value: 49 })` then books 49.
- **Path patterns:** goals and funnel steps of type `path_matches` match a page path where `*` stands for any
  characters (also `/`), e.g. `/blog/*/comments`; everything else is literal.

API: `POST /api/v1/sites/{id}/goals` with
`{"name":"Pro","match_type":"event_name","match_value":"subscription_started","conditions":[{"key":"plan","op":"eq","value":"pro"}],"value_mode":"event"}`;
funnel steps take `conditions` the same way.


Never put e-mail addresses, names, phone numbers or free text typed by visitors into event names or props. A
pseudonymous customer key (your customer number) is acceptable on consented events; for signed-in users prefer
[user IDs](#tracking-extensions), which store only a keyed hash. Details:
[data inventory › properties](../privacy/data-inventory.md#4-properties-and-personal-data).

### Ecommerce: product views, carts and orders

Track a shop with three calls. Amounts are in the website's currency
(Settings › General); turn on the **Ecommerce** feature in Settings › Features (the *Online shop* preset does it) to see
Sales, Products, Categories and Orders in the UI. Tracking works either way.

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
0–100 items) or `order` (`order_id`, `revenue`, optional `subtotal`, `tax`, `shipping`, `discount`, `currency`,
0–100 items); a `pageview` may carry one item (a product page view). Items are
`{sku, name?, category?, price?, quantity?}`. The collector rejects the event (`400`) when:

| Field | Rule |
|---|---|
| `order_id` | 1–100 characters, required for orders. An order the same visitor sends again (same website, order id and visitor, e.g. a reloaded thank-you page) is dropped by the worker (`adnek_ingest_duplicate_orders_total`). Another visitor sending the same id is kept as another order, so nobody can claim upcoming order ids to suppress the real ones; cookieless visitor ids change daily, so a reload on a later day counts again. |
| `revenue`, `subtotal`, `tax`, `shipping`, `discount`, `price` | Numbers from 0 to 10¹². `revenue` is the grand total you report; adnek does not recompute it. |
| `currency` | ISO 4217 in upper case; defaults to the website's currency, and any other currency is rejected (no conversion). |
| `items` | At most 100. `sku` 1–100 characters, `name` and `category` ≤ 200, `quantity` an integer 1–1,000,000 (default 1). Lines with the same SKU are merged. |

Reports: metrics `revenue`, `orders`, `average_order_value`, `ecommerce_conversion_rate`, `abandoned_carts`,
`revenue_per_visit`, `cart_visits`, `order_visits`, and per product `products_sold`, `product_views` with the
dimensions `product_sku`, `product_name`, `product_category`. Product views are no action of their own, so a
product page still bounces when nothing else happens. Order ids are listed in the Orders log
(`GET /api/v1/sites/{id}/orders`) but are not a query dimension (they can identify a customer in your shop system).

## Outlinks and downloads

Tracked automatically (see the table in [the snippet](#the-snippet)). The event name is the full target URL; sensitive query
parameters are stripped from it like from page URLs. Report them with the `outlinks` / `downloads` metrics and
the `event_name` dimension.

- A link is an **outlink** when its host (including port) differs from the page's host and is not under one of the
  website's own domains in `data-domains` (the snippet sets them: the website's registrable domain and its allowed hosts).
  With `data-domains="example.com"`, links from `www.example.com` to `example.com` or `app.example.com` are internal.
- A link is a **download** when it has the `download` attribute or its path ends in a known file extension. A
  download link to another host counts as a download, not as an outlink.
- Only `http:` and `https:` links count (`mailto:`, `tel:` and `javascript:` are ignored).
- Turn either off with `data-outlinks="false"` / `data-downloads="false"`, then send your own with
  `adnek('event', 'outbound', { props: { url } })` if you need a filter.

### Not-found pages (404)

A 404 is a pageview with the property `status=404`, so it still counts as a pageview and shows up in every page
report. Report it with the dimension `page_status` (Pages › Status: pick "404 Not found", then Paths lists the
broken URLs; the referrer shows who links to them).

- **Server-rendered websites:** put `data-404="true"` on the snippet of the not-found template only. The page's
  pageview carries the status; later SPA navigations from it are normal pageviews.
- **Single-page apps:** the router decides what is "not found", after the URL changed. Track pageviews yourself
  (`data-spa="false"`) and call `adnek('notfound')` instead of `adnek('pageview')` on the not-found route.
  With automatic SPA pageviews, `adnek('notfound')` adds a second pageview for the same URL.

### Campaign parameters

Campaigns are read from the page URL of a visit's first action into the `utm_*` dimensions. Each field takes the
first non-empty parameter of its row, so `utm_*` wins over `mtm_*`, which wins over `pk_*`:

| Dimension | Parameters, highest precedence first |
|---|---|
| `utm_source` | `utm_source`, `mtm_source`, `pk_source` |
| `utm_medium` | `utm_medium`, `mtm_medium`, `pk_medium` |
| `utm_campaign` | `utm_campaign`, `mtm_campaign`, `pk_campaign`; else the campaign id `utm_id`, `mtm_cid`, `pk_cid` |
| `utm_term` | `utm_term`, `mtm_keyword`, `pk_kwd` |
| `utm_content` | `utm_content`, `mtm_content` |

Any campaign parameter makes the visit's channel `campaign` (or `email` with medium `email`, `ai_assistant` with an
AI source) and a new campaign starts a new visit.
Search engines and social networks need no parameters: the dimensions `search_engine` and `social_network` give the
referrer's registrable domain (`google.co.uk`, `facebook.com`) for visits in those channels.

### Internal referrers and referral exclusions

A visit whose referrer is the website itself is no referral: its channel is `direct` and no referrer is stored. That
holds for the website's domain and every host under its registrable domain (`www`, `app` and `timer` of
`example.com`), its tracking host and its allowed hosts, each with subdomains, unless another website of the
organization claims the host more specifically: such visits keep their referrer and show in the channel *Own websites* (`own_websites`). For other
hosts that must never count as a source, typically a payment provider or a sign-in page a visitor returns from
(`checkout.stripe.com`, `accounts.google.com`), add them under Settings › Privacy › **Referral exclusions** (API:
`referral_exclusions` of `PATCH /api/v1/sites/{id}/privacy`, up to 50 hosts). Campaign parameters still win over
both. This applies to new visits; stored visits keep their channel.

## Privacy: cookieless by default, consent optional

**Without consent (the default)** adnek stores no identifier on the visitor's device. The collector derives the visitor
id as `HMAC-SHA256(daily secret salt, site_id, IP, user agent)` truncated to 64 bits. The salt rotates every day at
midnight in the website's time zone, where its daily reports cut anyway (with cookieless visitors
[recognized across websites and apps](../privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps):
in one time zone for the whole organization), and old salts are deleted after a few days, so the id
cannot be linked across days or websites and cannot be reversed to an IP. A visit that is open at local midnight still
ends there, and its continuation counts as a new visit of a new visitor.
Until 2026-12-11 the salt rotated at UTC midnight everywhere, which split visits and double-counted visitors in
the middle of the local day outside UTC. On the day this fix is deployed, websites outside UTC see one extra
rotation: ids switch from the UTC-date salt to the local-date salt at the deploy, so visitors active across that
moment count twice that day only.
The raw IP never leaves the collector process: events carry it anonymised (IPv4 /24, IPv6 /48) for the geo lookup,
or not at all with the setting "store no IP". Sensitive URL parameters (`email`, `token`, `password`, …) are
removed before storage. Full list and settings: [Privacy and compliance › Privacy defaults](../privacy-and-compliance.md#privacy-defaults).

**Device access (not legal advice).** Without consent the tracker reads and stores nothing on the visitor's device:
no cookie, no `localStorage`, no screen size, no `navigator.language`, no client hints. That holds for the default
mode before `adnek('consent', true)` is called on the page, and always with `data-cookieless="true"` (Cookieless only
mode, CNIL preset), whatever the page calls. What a browser sends with every request anyway (IP address, user agent,
`Accept-Language`) reaches the collector; the IP never leaves the collector process. The one thing ever stored without
consent is a visitor's own opt-out, as a cookie of the tracking host and only when they opt out (below). Field by
field, with a legal-basis table per mode: [Data inventory](../privacy/data-inventory.md). On that basis the
ePrivacy consent requirement is commonly considered not to apply to the cookieless mode, and the data is aggregated
and pseudonymous. You still process personal data briefly (the IP in memory), so name adnek in your privacy policy,
state the legal basis (usually legitimate interest, Art. 6(1)(f) GDPR), the retention period (Settings › Privacy, default
25 months) and offer the opt-out below. Check with your data protection officer whether your setup needs consent. If
you self-host, you are the only controller and no data leaves your server.

**With consent** the tracker keeps a random 64-bit id (`adnek_vid`) and sends it with every event (`consent: true`),
together with the screen size and `navigator.language` (and the high-entropy client hints with `data-hints="true"`).
The collector then uses it as the visitor id, so returning visitors are recognised across days. The id lives in
`localStorage` of the page's origin, or with `data-cookie-domain="example.com"` in a first-party cookie on that
domain, so `www`, `app` and `timer.example.com` share it. Use it only after the visitor agreed (that storage needs
consent under ePrivacy):

```js
adnek('consent', true)  // visitor accepted: read (or create) the id
adnek('consent', false) // visitor declined or withdrew: delete the id, back to cookieless counting
```

**Call `adnek('consent', true)` on every page load** while the visitor's consent stands, from your consent banner or
CMP callback (most consent tools report the stored choice on each page load). The tracker reads the stored id only
after this call, never on its own, so a page that does not call it counts cookieless. Queue the call before the script
loads (queue stub above) when your consent tool knows the choice early: then the first pageview carries the id. A
call after the first pageview is fine too: the collector passes the cookieless id along, and the worker continues the
visit under the consent id with its source and campaign ([privacy and compliance](../privacy-and-compliance.md#3-consent-in-the-tracker)).
A visitor who declines is still counted cookielessly, which is the point of the default mode.
Ready-made callbacks for common consent tools and for Google Consent Mode v2: [Consent managers](consent-managers.md).
`adnek('setConsent', true|false)` is the same command under the name most consent platforms expect, and
`adnek('requireConsent')` (queued before the script loads) equals `data-require-consent="true"`. The
**Consent** setting (Settings › Privacy, [privacy and compliance](../privacy-and-compliance.md)) is enforced on the server too: in
*Required* mode the collector drops events without consent, in *Cookieless only* mode it ignores the consent id
(and the snippet's `data-cookieless="true"` keeps the tracker from reading or storing one; replace the snippet on your
pages after switching a website to this mode).
Reports can be filtered by the `consent` dimension (`consented` / `anonymous`).

**Consent required for any tracking** (`data-require-consent="true"`): if your legal assessment says even the
cookieless mode needs consent, the tracker sends nothing until `adnek('consent', true)` on the page. Pageviews and
events of the current page wait in memory (at most 30, each with the URL and title it happened on; engaged-time
reports are not held, the next one after consent carries the page's total) and go out with the consent id once the
visitor agrees; `adnek('consent', false)` drops them. Withdrawing (`adnek('consent', false)`) deletes the id, and
nothing is sent again until the next consent. So in this mode there is no cookieless counting at all: visitors who
decline or ignore the banner are not counted. Loading the snippet only after consent works too, but loses the page on
which the visitor agreed.

**Opt-out** for your privacy policy. `adnek('optout')` asks the tracking host (`POST /api/optout`, next to the
event endpoint) to set its cookie `adnek_ignore=1` (13 months, `HttpOnly`, `Secure`) and deletes the consent id;
`adnek('optin')` (`POST /api/optin`) deletes the cookie. The browser sends that cookie with every later event to the
tracking host, and the collector drops those events (`adnek_collector_dropped_total{reason="optout"}`). The page
itself stores and reads nothing, and the opt-out holds on every website and subdomain that tracks through the same
host ([sibling subdomains](multi-domain.md#sibling-subdomains-one-brand-several-hosts)). It needs a tracking host on
your own domain ([multi-domain tracking](multi-domain.md)) or [first-party serving](first-party.md): an instance on
another domain gets the cookie only where the browser allows third-party cookies (not in Safari). The browser still
sends requests after an opt-out; adnek discards them before processing. The copy-paste widget from Settings › Privacy
shows the state with `GET /api/optout` (`{"opted_out": true}`):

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

Blocked storage (sandboxed iframes, some privacy modes) means no consent id: counting stays cookieless.

**Visits log and visitor profiles** (Behavior › Visits log, `GET /api/v1/sites/{id}/visits`, `…/visits/{visit_id}`,
`…/visitors/{visitor_id}`) show single visits: time, duration, pages, source, city/region/country as text, device,
browser and OS family, converted goals and orders. They never show an IP address (it is not stored), the user agent,
full URLs with query strings or custom properties, and the stored visitor id never leaves the server: the UI and API
use opaque keys bound to the website or app ("Visitor 3fK9xQ"). A cookieless visitor id lives one day (midnight to midnight in its
time zone), so a profile without
consent covers one day; with consent (`adnek_vid`) it covers the last 366 days. Access needs the `visits:read`
permission (Owner, Admin, Admin for the website or app, or the visitor data add-on) and the switch Settings › General ›
Visitor log (on by default; turn it off to keep visitor-level data out of reach entirely). Every view is written to
the audit log, with visitor ids only as a keyed hash. MCP clients get no visitor-level tools until the org policy for
it exists.

### Do Not Track and Global Privacy Control

With the setting `respect_dnt` (default **on**) the collector drops every request with `DNT: 1` or
`Sec-GPC: 1`. Browsers send these headers themselves (Firefox, Brave, DuckDuckGo, Safari with some settings, any
browser with a GPC extension). The response is still `202`, so the page cannot tell. Turn it off per website or app in
Settings › Privacy or `PATCH /api/v1/sites/{id}/privacy {"respect_dnt": false}` if your legal basis allows it.

## Content-Security-Policy on your website

If your website sends a CSP, allow the adnek host for the script and for the beacon:

```
script-src 'self' https://analytics.example.com;
connect-src 'self' https://analytics.example.com;
```

`sendBeacon` and `fetch` are both governed by `connect-src`. With a tracking domain
([multi-domain tracking](multi-domain.md)) the host is your own subdomain, e.g. `https://analytics.example.org` (Settings ›
Tracking & snippets › Data flow shows the exact line). With [first-party serving](first-party.md) both become `'self'` and
nothing needs to be added. The queue stub in [the snippet](#the-snippet) is an inline script: move it into one of your
files or allow it with a hash/nonce. `adnek.js` itself uses no `eval`, no inline styles and injects nothing.

## CORS and cross-origin behaviour

`/adnek.js` and `/api/event` answer `Access-Control-Allow-Origin: *` (`POST, OPTIONS`, `Content-Type` allowed,
preflight cached 24 h), so any website can embed the script and send events. Events are simple requests: the
browser sends them, with the tracking host's cookies (only the opt-out cookie is read), without reading the
response. The opt-out endpoints (`/api/optout`, `/api/optin`) answer the page's own origin with
`Access-Control-Allow-Credentials: true`, as the widget reads `GET /api/optout` with credentials.
adnek's own security headers (CSP, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`, HSTS on
HTTPS) do not restrict this: no `Cross-Origin-Resource-Policy` is sent.

## Tracking extensions

**Custom dimensions.** Send a property with any event or pageview (`adnek('event', 'signup', { props: { plan:
'pro' } })`, `adnek('pageview', { props: { plan: 'pro' } })` with `data-spa="false"`), then name it in Settings › Custom dimensions with scope *action* (each action's
value) or *visit* (the visit's first value). Reports: Traffic › Custom dimensions; query ids `props.plan` /
`visit_props.plan`.

**Internal search.** Pageviews whose URL carries a search parameter (default `q`, `query`, `s`, `search`, `keyword`;
Settings › Tracking & snippets › Internal search) are searches automatically. For searches without URL parameters, or to
report the number of results (searches with 0 results show under *No results*):

```js
adnek('search', 'red mug', 'Kitchen', 0) // keyword, optional category, optional result count
```

**Time on page** is measured automatically: the tracker reports the visible time of each page when it is hidden or
left (Pages › Avg. time on page).

**Web Vitals and content tracking** load an extension (`/adnek-ext.js`, about 1 KB) only when the snippet asks for it:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1" data-vitals="true" data-content="true"></script>

<a href="/sale" data-adnek-content="Hero banner" data-adnek-content-piece="Winter sale">…</a>
```

Content blocks report an impression when half of them is visible (once per page) and an interaction on a click
inside them; piece and target default to the block's first image and link. Manually:
`adnek('content', 'impression' | 'interaction', name, piece, target)`. Web Vitals: Behavior › Performance.

**Cross-domain linking** (visitors who consented, on websites with several domains): turn on Privacy › Link visits
across domains, list the other domains under Allowed hosts, and copy the snippet again (it gains
`data-cross-domain`). Cookieless visits need nothing: they continue across a website's domains anyway.

**User IDs** (with consent, Privacy › Keep user IDs, `ADNEK_SECRET_KEY` set). The tracker keeps the id in memory
only, so **call `setUserId` on every page load while the user is signed in, before the first pageview** (queue it
with the stub, next to `adnek('consent', true)`), and `adnek('setUserId', null)` after logout. A call only after
login covers the rest of that page, not the next one.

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

adnek stores only a keyed hash of the id, never the id itself. The tracker sends the id only with consent (after
`adnek('consent', true)` on the page), so with `data-cookieless` or before consent it never leaves the browser, and
the collector drops ids without consent, without *Keep user IDs* or without `ADNEK_SECRET_KEY`, silently: an empty
Traffic › User IDs report (needs the visitor-data permission) means one of these is missing.

## Troubleshooting

Start with the browser's network tab: every tracked action is one `POST …/api/event` (type `ping`/`beacon`).

**Settings › Tracking & snippets › Status** (and the first-run card on the Overview) lists the events dropped in the
last hour by reason, with what to do, e.g. "12 events dropped in the last hour: 9 × Do Not Track or Global Privacy
Control". The counts hold no IP address, user agent or URL (`GET /api/v1/sites/{id}/drops`). They are kept in
memory: with `ADNEK_VALKEY_URL` every collector replica shares them; without it only a process that runs the
collector itself (`ADNEK_ROLES=all`) can show them.

**Debug mode.** Open a page with `?adnek_debug=1` (or add `data-debug="true"` to the snippet): the console shows
`adnek: pageview accepted`, `adnek: pageview dnt`, `adnek: event held until consent` and so on. The collector answers
a request that carries `adnek_debug=1` with `X-Adnek-Drop: <reason>` (only that request's own fate, never anyone
else's); `uid_no_consent`, `uid_disabled` and `uid_no_key` mean the event was kept without its user id. `adnek_debug`
is removed from stored URLs like the other default parameters.

| Symptom | Cause and fix |
|---|---|
| No request at all | Snippet missing or `data-site` not a positive integer; ad blocker ([serve first-party](first-party.md)); CSP blocks the script (console shows a CSP error, see [CSP](#content-security-policy-on-your-website)). |
| `400` `unknown site` | Wrong `data-site` id, or the website or app was created after the server started: the collector reloads them every 30 s (`ADNEK_SITE_REFRESH_INTERVAL`) and on a miss. Wait and retry. |
| `400` other `detail` | The payload breaks a rule ([server-side tracking](server-side.md)); the `detail` names it. One invalid event rejects the whole batch. |
| `202` but nothing in reports | The request was dropped on purpose; a `202` tells which only in debug mode (above), and Settings › Tracking › Status lists the reasons. Reasons, counted in `adnek_collector_dropped_total{source,reason}` on `:9090/metrics` (`source` names the endpoint): **optout** (the request carries the tracking host's opt-out cookie `adnek_ignore`), **bot** (a known bot, crawler, link preview, monitor, script or headless browser, or no user agent; Status names the kind, see [bot filtering](#bot-filtering)), **dnt** (`DNT: 1` / `Sec-GPC: 1` with `respect_dnt` on), **ip** / **user_agent** (the exclusion lists in Settings › Privacy, often your own office IP), **host** (the page URL's host is not the website's domain, a subdomain of it or one of its allowed hosts in Settings › Privacy, e.g. a staging host or `localhost`), **stale** (an [app event](mobile-apps.md) queued on the device for more than 24 hours), and for the [compatible tracking endpoint](compatibility.md) only **ping** / **unsupported**. |
| Headless tests not counted | Headless Chrome sends `HeadlessChrome` in its user agent and is dropped as a bot. Set a normal user agent in Playwright/Puppeteer (`userAgent` option), as `examples/website/e2e` does. |
| Testing with curl | `curl`'s default agent is a bot: pass `-A 'Mozilla/5.0 …'` ([server-side tracking](server-side.md)). |
| Data shows up late | Events are written in batches (default every 1 s, `ADNEK_INGEST_FLUSH_INTERVAL`); the realtime view refreshes every 5 s. More than a few seconds means the worker lags: check `adnek` logs and `/readyz`. |
| `503` from `/api/event` | Queue or daily salt unavailable (startup, NATS/Postgres down). Beacons are not retried by browsers; check `/readyz`. |
| All visitors from one place, few visitors | The IP seen by adnek is your proxy's. Set `ADNEK_TRUSTED_PROXIES` to the proxy CIDR(s) and make the proxy send `X-Forwarded-For` ([first-party serving](first-party.md)). |
| SPA route changes missing | `data-spa="false"` set, a hash router (fragments are ignored), `data-spa-query="ignore"` and only the query changed, the path is in `data-exclude`, or the router replaces the URL without the History API: send `adnek('pageview')` manually. |
| Every route counted twice | Remove your own `adnek('pageview')` calls on route change; the tracker already counts them. |
| Outlink/download missing | Not an `<a href>` (e.g. `window.open`), non-http link, or the link is same-host without a file extension: send an event manually. |

### Bot filtering

The collector drops bot requests before it reads them (`202`, nothing stored). It recognises a bot by its user
agent:

- **The bot list:** about 1,500 patterns from the community list
  [crawler-user-agents](https://github.com/monperrus/crawler-user-agents) (MIT), embedded in the binary and updated
  with adnek releases. No request leaves your server.
- **Rules for bots the list doesn't know yet:** any word ending in `bot` (not CUBOT phones), `crawler`, `spider`,
  `headless`, `curl/`, `wget/`, `python-requests`, words ending in `preview` (a bare "Preview" is a beta browser), and
  an empty user agent.

Link previews (Slack, WhatsApp, Facebook, LinkedIn, Discord, …) count as bots: they fetch a page to draw a card, and
no person reads it. In-app browsers of these apps send a normal browser user agent and are counted.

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

`adnek_collector_dropped_total` counts them all under `reason="bot"`. Your own automated tests show up under
"Scripts and headless browsers": give them a normal browser user agent (above). [Server-side
tracking](server-side.md) must forward the visitor's user agent, also because an HTTP library's default agent is
dropped.

**Suspected bots in reports.** Some bots send a real browser user agent (headless browsers with a spoofed agent,
uptime checks that load the page in a browser). The visit dimension **Suspected bot** (`visit_bot`) flags visits with 3
or more actions within 1 second, faster than a person clicks: filter `visit_bot` is `not suspected` to leave them out,
or save that as a segment. It is computed at query time, so it applies to past visits too. It is a heuristic: a page
that sends several events on load and redirects at once can trip it.

Datacenter IP ranges are not used: visitors behind cloud proxies (many company networks) and VPNs would be dropped
with them, and no small, permissively licensed range list is kept current.

## What has been verified

Run against the production compose stack (`docker-compose.prod.yml`, Caddy with `tls internal`, isolated project)
on 2026-12-10:

- `examples/website/e2e` (Playwright 1.65, Chromium) passed: 7 pageviews (`/`, `/about.html`, `/privacy.html`,
  `/app/`, `/app/reports` twice via `pushState` + `popstate`, `/app/settings`), the `signup_click` event with
  `props.plan = pro`, 1 outlink, 1 download, 1 visit with channel `email` and entry page `/`, 0 pageviews while
  opted out, 1 visit after consent; all read back through `POST /api/v1/query`.
