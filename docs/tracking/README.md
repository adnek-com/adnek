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
| [Mobile and desktop apps](mobile-apps.md) | App SDKs (Flutter), app sites, crash reports and the app wire protocol |
| [Compatibility with existing tracking code](compatibility.md) | Send data from existing tracking code and SDKs by changing the tracker URL |
| [Privacy and compliance](../privacy-and-compliance.md) | Presets (Standard, CNIL exemption, Strict EU), consent, GDPR tools |

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout. If the site has a
**tracking domain** (a subdomain of the site's own domain served by adnek, e.g. `analytics.example.org` for
`www.example.org`), use that host instead wherever this guide loads `adnek.js` or posts events: the snippet in
Settings › Tracking & snippets already does. Setup: [multi-domain tracking](multi-domain.md).

## The snippet

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

`adnek bootstrap` prints it with your site id (`site id:` line); the site list in the UI shows it too.
The script is about 5.6 KB minified (2.7 KB gzipped), sets no cookies, has no dependencies and never throws into your page.
Put it in `<head>`. `defer` and `async` both work; `defer` keeps execution order with your own deferred scripts.

| Attribute | Default | Meaning |
|---|---|---|
| `data-site` | required | Numeric site id. Without a valid positive integer the script does nothing. |
| `data-api` | `<script origin>/api/event` | Where events are sent. Absolute or root-relative (`/stats/event`). Needed when you proxy the script under another path ([first-party serving](first-party.md)). |
| `data-spa` | on | `"false"` disables automatic pageviews on `history.pushState` / `replaceState` / `popstate`. |
| `data-outlinks` | on | `"false"` disables automatic outlink tracking (clicks on `http(s)` links to another host). |
| `data-404` | off | `"true"` on your not-found page template: the first pageview carries `status=404` ([not-found pages](#not-found-pages-404)). |
| `data-heartbeat` | 15 | Seconds until the first heartbeat: while the page is visible and the visitor used mouse, touch, keyboard or scroll since the last request, the engaged time so far is sent after 15 s, then after 30, 60, 120 and every 240 s. Keeps time on page and visit duration when a tab or browser is killed. `"0"` turns it off (time is then sent only when the page is hidden or left). |
| `data-require-consent` | off | `"true"`: send nothing until `adnek('consent', true)`; events wait in memory ([consent](#privacy-cookieless-by-default-consent-optional)). Same as queuing `adnek('requireConsent')`. |
| `data-downloads` | on | `"false"` disables automatic download tracking (links with a `download` attribute or a file extension such as `.pdf`, `.zip`, `.docx`, `.mp4`, `.csv`, `.dmg`, `.exe`). |
| `data-cookieless` | off | `"true"`: the tracker never stores a visitor id, even after `adnek('setConsent', true)`, and removes one from an earlier consent. The snippet of sites in consent mode *cookieless* (CNIL preset) carries it ([consent](#privacy-cookieless-by-default-consent-optional)). |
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

Each event carries the page URL (max 2048 characters), the referrer, the page title, the screen size
(`1920x1080`) and `navigator.language`. It is sent with `navigator.sendBeacon` (falling back to
`fetch(…, {keepalive: true, credentials: 'omit'})`) as `text/plain` JSON, so the browser sends no CORS preflight and
no cookies.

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

Set `document.title` before navigating if you want the new title on the pageview. Most routers update the title
after the URL, so the pageview carries the previous title; reports group by path anyway.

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

### Plain HTML / server-rendered sites

Put the snippet in the shared `<head>` template. Nothing else is needed.

### Manual pageviews

For routers that do not use the History API (hash routers, iframes, virtual pageviews), turn automatic SPA
tracking off and send pageviews yourself after the URL changed:

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1" data-spa="false"></script>
```

```js
window.adnek('pageview') // uses the current location.href, referrer and title
```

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
| `value` | Finite number (e.g. revenue in the site currency). Anything else is dropped. |
| `props` | Up to 30 keys matching `^[A-Za-z0-9_.-]{1,64}$`; values become strings of at most 256 characters. The tracker silently drops invalid keys and `null` values so one bad prop cannot reject the event. |

Query them as the `event_name` dimension, the `events` metric and `props.<key>` dimensions, e.g.
`{"metrics":["events"],"dimensions":["props.plan"],"filters":[{"dimension":"event_name","op":"eq","values":["purchase"]}]}`.
Goals of type `event_name` turn an event into a conversion with an optional fixed value.

Never put personal data (e-mail addresses, names, user ids) into event names or props.

### Ecommerce: product views, carts and orders

Track a shop with three calls. Amounts are in the site's currency
(Site › General); turn on the **Ecommerce** module in Settings › Site › Features (the Shop profile does it) to see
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
| `order_id` | 1–100 characters, required for orders. An order the same visitor sends again (same site, order id and visitor, e.g. a reloaded thank-you page) is dropped by the worker (`adnek_ingest_duplicate_orders_total`). Another visitor sending the same id is kept as another order, so nobody can claim upcoming order ids to suppress the real ones; cookieless visitor ids change daily, so a reload on a later day counts again. |
| `revenue`, `subtotal`, `tax`, `shipping`, `discount`, `price` | Numbers from 0 to 10¹². `revenue` is the grand total you report; adnek does not recompute it. |
| `currency` | ISO 4217 in upper case; defaults to the site currency, and any other currency is rejected (no conversion). |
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

- A link is an **outlink** when its host (including port) differs from the page's host; `www.example.com` and
  `example.com` are different hosts.
- A link is a **download** when it has the `download` attribute or its path ends in a known file extension. A
  download link to another host counts as a download, not as an outlink.
- Only `http:` and `https:` links count (`mailto:`, `tel:` and `javascript:` are ignored).
- Turn either off with `data-outlinks="false"` / `data-downloads="false"`, then send your own with
  `adnek('event', 'outbound', { props: { url } })` if you need a filter.

### Not-found pages (404)

A 404 is a pageview with the property `status=404`, so it still counts as a pageview and shows up in every page
report. Report it with the dimension `page_status` (Pages › Status: pick "404 Not found", then Paths lists the
broken URLs; the referrer shows who links to them).

- **Server-rendered sites:** put `data-404="true"` on the snippet of the not-found template only. The page's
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

## Privacy: cookieless by default, consent optional

**Without consent (the default)** adnek stores no identifier on the visitor's device. The collector derives the visitor
id as `HMAC-SHA256(daily secret salt, site id, IP, user agent)` truncated to 64 bits. The salt rotates every day at
midnight in the site's time zone (sites of a group that shares cookieless ids: in the zone of its member with the
lowest site id), where the site's daily reports cut anyway, and old salts are deleted after a few days, so the id
cannot be linked across days or sites and cannot be reversed to an IP. A visit that is open at local midnight still
ends there, and its continuation counts as a new visit of a new visitor.
Until 2026-12-11 the salt rotated at UTC midnight for every site, which split visits and double-counted visitors in
the middle of the local day of sites outside UTC. On the day this fix is deployed, sites outside UTC see one extra
rotation: ids switch from the UTC-date salt to the local-date salt at the deploy, so visitors active across that
moment count twice that day only.
The raw IP never leaves the collector process: events carry it anonymised (IPv4 /24, IPv6 /48) for the geo lookup,
or not at all with the site setting "store no IP". Sensitive URL parameters (`email`, `token`, `password`, …) are
removed before storage. Full list and settings: [Privacy and compliance › Privacy defaults](../privacy-and-compliance.md#privacy-defaults).

**GDPR / ePrivacy notes (not legal advice).** In the default mode no identifier is stored on the device; only the
visitor's own opt-out choice is remembered, and only when they opt out. Precisely: before each event the tracker reads
two `localStorage` keys of its own, the opt-out flag `adnek_ignore` (written only by `adnek('optout')`) and the consent
id `adnek_vid` (written only after consent); with neither present it sends a cookieless event. Storing an opt-out the
visitor asked for is generally treated as strictly necessary for a service the user requested. With
`data-cookieless="true"` (Cookieless only mode, CNIL preset) the tracker never writes `adnek_vid`, whatever the page
calls. On that basis the ePrivacy consent requirement for cookies and similar storage is usually considered not to
apply to the default mode, and the data is aggregated and pseudonymous. You still process personal data briefly (the IP in memory), so name adnek in your privacy policy,
state the legal basis (usually legitimate interest, Art. 6(1)(f) GDPR), the retention period (site setting, default
25 months) and offer the opt-out below. If you self-host, you are the only controller and no data leaves your server.

**With consent** the tracker stores a random 64-bit id in `localStorage` (`adnek_vid`) and sends it with every
event (`consent: true`). The collector then uses it as the visitor id, so returning visitors are recognised across
days. Use it only after the visitor agreed (that storage needs consent under ePrivacy):

```js
adnek('consent', true)  // visitor accepted: create (or keep) the id
adnek('consent', false) // visitor declined or withdrew: delete the id, back to cookieless counting
```

The consent state lives in `localStorage` only; call `adnek('consent', …)` from your consent banner or CMP
callback. A visitor who declines is still counted cookielessly, which is the point of the default mode.
`adnek('setConsent', true|false)` is the same command under the name most consent platforms expect, and
`adnek('requireConsent')` (queued before the script loads) equals `data-require-consent="true"`. The site's
**Consent** setting (Settings › Privacy, [privacy and compliance](../privacy-and-compliance.md)) is enforced on the server too: in
*Required* mode the collector drops events without consent, in *Cookieless only* mode it ignores the consent id
(and the snippet's `data-cookieless="true"` keeps the tracker from storing one; replace the snippet on your pages
after switching a site to this mode).
Reports can be filtered by the `consent` dimension (`consented` / `anonymous`).

**Consent required for any tracking** (`data-require-consent="true"`): if your legal assessment says even the
cookieless mode needs consent, the tracker sends nothing until `adnek('consent', true)`. Pageviews and events of
the current page wait in memory (at most 30, each with the URL and title it happened on) and go out with the
consent id once the visitor agrees; `adnek('consent', false)` drops them. After consent the stored id makes later
page loads send at once; withdrawing (`adnek('consent', false)`) deletes it, and nothing is sent again until the
next consent. So in this mode there is no cookieless counting at all: visitors who decline or ignore the banner
are not counted. Loading the snippet only after
consent works too, but loses the page on which the visitor agreed.

**Opt-out** for your privacy policy. `adnek('optout')` stores `adnek_ignore=1` in `localStorage` (and deletes the
consent id); the tracker then sends nothing from this browser. `adnek('optin')` undoes it. The copy-paste widget
from Settings › Privacy:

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
  try { box.checked = localStorage.getItem('adnek_ignore') !== '1' } catch (e) {}
  box.addEventListener('change', function () { window.adnek(box.checked ? 'optin' : 'optout'); show() });
  show();
})();
</script>
```

Blocked `localStorage` (sandboxed iframes, some privacy modes) means no consent id and no opt-out flag; counting
stays cookieless.

**Visits log and visitor profiles** (Behavior › Visits log, `GET /api/v1/sites/{id}/visits`, `…/visits/{visit_id}`,
`…/visitors/{visitor_id}`) show single visits: time, duration, pages, source, city/region/country as text, device,
browser and OS family, converted goals and orders. They never show an IP address (it is not stored), the user agent,
full URLs with query strings or custom properties, and the stored visitor id never leaves the server: the UI and API
use opaque, site-bound keys ("Visitor 3fK9xQ"). A cookieless visitor id lives one day (midnight to midnight in the
site's time zone), so a profile without
consent covers one day; with consent (`adnek_vid`) it covers the last 366 days. Access needs the `visits:read`
permission (Owner, Admin, Site admin, or the visitor data add-on) and the site switch Settings › Site › General ›
Visitor log (on by default; turn it off to keep visitor-level data out of reach entirely). Every view is written to
the audit log, with visitor ids only as a keyed hash. MCP clients get no visitor-level tools until the org policy for
it exists.

### Do Not Track and Global Privacy Control

With the site setting `respect_dnt` (default **on**) the collector drops every request with `DNT: 1` or
`Sec-GPC: 1`. Browsers send these headers themselves (Firefox, Brave, DuckDuckGo, Safari with some settings, any
browser with a GPC extension). The response is still `202`, so the page cannot tell. Turn it off per site in
Settings › Privacy or `PATCH /api/v1/sites/{id}/privacy {"respect_dnt": false}` if your legal basis allows it.

## Content-Security-Policy on your website

If your site sends a CSP, allow the adnek host for the script and for the beacon:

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
preflight cached 24 h), so any website can embed the script and send events. The tracker never sends credentials.
adnek's own security headers (CSP, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`, HSTS on
HTTPS) do not restrict this: no `Cross-Origin-Resource-Policy` is sent.

## Tracking extensions

**Custom dimensions.** Send a property with any event or pageview (`adnek('event', 'signup', { props: { plan:
'pro' } })`), then name it in Settings › Custom dimensions with scope *action* (each action's
value) or *visit* (the visit's first value). Reports: Traffic › Custom dimensions; query ids `props.plan` /
`visit_props.plan`.

**Site search.** Pageviews whose URL carries a search parameter (default `q`, `query`, `s`, `search`, `keyword`;
Settings › Tracking & snippets › Site search) are searches automatically. For searches without URL parameters, or to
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

**Cross-domain linking** (visitors who consented, on sites with several domains): turn on Privacy › Link visits
across domains, list the other domains under Allowed hosts, and copy the snippet again (it gains
`data-cross-domain`). Cookieless visits need nothing: they continue across a site's domains anyway.

**User IDs** (with consent, Privacy › Keep user IDs, `ADNEK_SECRET_KEY` set):

```js
adnek('setUserId', 'customer-4711') // after login; adnek('setUserId', null) after logout
```

adnek stores only a keyed hash of the id, never the id itself. The tracker sends the id only with consent (a stored
visitor id), so with `data-cookieless` or before consent it never leaves the browser. Reports: Traffic › User IDs
(needs the visitor-data permission).

## Troubleshooting

Start with the browser's network tab: every tracked action is one `POST …/api/event` (type `ping`/`beacon`).

| Symptom | Cause and fix |
|---|---|
| No request at all | Snippet missing or `data-site` not a positive integer; ad blocker ([serve first-party](first-party.md)); CSP blocks the script (console shows a CSP error, see [CSP](#content-security-policy-on-your-website)); opted out in this browser (`localStorage.adnek_ignore === '1'`, run `adnek('optin')`). |
| `400` `unknown site` | Wrong site id, or the site was created after the server started: the collector reloads sites every 30 s (`ADNEK_SITE_REFRESH_INTERVAL`) and on a miss. Wait and retry. |
| `400` other `detail` | The payload breaks a rule ([server-side tracking](server-side.md)); the `detail` names it. One invalid event rejects the whole batch. |
| `202` but nothing in reports | The request was dropped on purpose; a `202` never tells which. Reasons, counted in `adnek_collector_dropped_total{source,reason}` on `:9090/metrics` (`source` names the endpoint): **bot** (user agent empty or containing `bot`, `crawler`, `spider`, `headless`, `preview`, `curl`, `wget`, `python-requests`), **dnt** (`DNT: 1` / `Sec-GPC: 1` with `respect_dnt` on), **ip** / **user_agent** (the site's exclusion lists, often your own office IP), **host** (the page URL's host is not the site domain, a subdomain of it or one of the site's allowed hosts in Settings › Privacy, e.g. a staging host or `localhost`), **stale** (an [app event](mobile-apps.md) queued on the device for more than 24 hours), and for the [compatible tracking endpoint](compatibility.md) only **ping** / **unsupported**. |
| Headless tests not counted | Headless Chrome sends `HeadlessChrome` in its user agent and is dropped as a bot. Set a normal user agent in Playwright/Puppeteer (`userAgent` option), as `examples/website/e2e` does. |
| Testing with curl | `curl`'s default agent is a bot: pass `-A 'Mozilla/5.0 …'` ([server-side tracking](server-side.md)). |
| Data shows up late | Events are written in batches (default every 1 s, `ADNEK_INGEST_FLUSH_INTERVAL`); the realtime view refreshes every 5 s. More than a few seconds means the worker lags: check `adnek` logs and `/readyz`. |
| `503` from `/api/event` | Queue or daily salt unavailable (startup, NATS/Postgres down). Beacons are not retried by browsers; check `/readyz`. |
| All visitors from one place, few visitors | The IP seen by adnek is your proxy's. Set `ADNEK_TRUSTED_PROXIES` to the proxy CIDR(s) and make the proxy send `X-Forwarded-For` ([first-party serving](first-party.md)). |
| SPA route changes missing | `data-spa="false"` set, a hash router (fragments are ignored) or the router replaces the URL without the History API: send `adnek('pageview')` manually. |
| Every route counted twice | Remove your own `adnek('pageview')` calls on route change; the tracker already counts them. |
| Outlink/download missing | Not an `<a href>` (e.g. `window.open`), non-http link, or the link is same-host without a file extension: send an event manually. |

## What has been verified

Run against the production compose stack (`docker-compose.prod.yml`, Caddy with `tls internal`, isolated project)
on 2026-12-10:

- `examples/website/e2e` (Playwright 1.65, Chromium) passed: 7 pageviews (`/`, `/about.html`, `/privacy.html`,
  `/app/`, `/app/reports` twice via `pushState` + `popstate`, `/app/settings`), the `signup_click` event with
  `props.plan = pro`, 1 outlink, 1 download, 1 visit with channel `email` and entry page `/`, 0 pageviews while
  opted out, 1 visit after consent; all read back through `POST /api/v1/query`.
