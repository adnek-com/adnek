# Compatibility with existing tracking code

adnek accepts requests in the Matomo/Piwik tracking HTTP API format at `/matomo.php` and `/piwik.php`. Websites and
apps that already send data in that format, through the JavaScript tracker, a mobile or server SDK (for example iOS,
Android, PHP or Java) or plain HTTP requests, can send it to adnek by changing only the tracker URL and the site id (in adnek: the id of the website or app, `site_id`).

Requests on these paths go through the same validation, bot filter and privacy rules of the website or app as
[`POST /api/event`](server-side.md).

## How to point existing code at adnek

1. Add the website or app in adnek and note its id (`site_id`, Settings › Tracking & snippets). `idsite` must be
   that id; there is no mapping from other ids.
2. Set the tracker URL to `https://analytics.example.com/matomo.php` (your adnek host) and the site id to the adnek id.
   For the JavaScript tracker:

   ```js
   var _paq = window._paq = window._paq || [];
   _paq.push(['setTrackerUrl', 'https://analytics.example.com/matomo.php']);
   _paq.push(['setSiteId', '12']);            // the adnek site id
   _paq.push(['trackPageView']);
   _paq.push(['enableLinkTracking']);
   ```

   adnek does not serve that JavaScript tracker file; keep loading it from where you load it today. In the SDKs, set
   the URL and the site id where you configure them.
3. With a Content-Security-Policy, allow the adnek host in `connect-src` (and `img-src` for image requests).

To send the same hits to a second endpoint at the same time, the JavaScript tracker's `addTracker` takes a URL and a
site id: `_paq.push(['addTracker', 'https://analytics.example.com/matomo.php', 12])`.

## What is supported

| Request | adnek |
|---|---|
| Transport | GET image requests, POST with parameters in the query string or a form body (XHR, `sendBeacon`), and bulk requests `{"requests":["?idsite=…&rec=1…",…]}` with up to 50 entries. `rec=1` is required. |
| `url`, `urlref`, `action_name` | Page URL, referrer and title. URL and referrer lose the excluded query parameters of the website or app as usual. |
| `res`, `lang`, `ua` | Screen, language (else `Accept-Language`), user agent (else the `User-Agent` header). The bot filter and user-agent exclusions apply to the effective agent. |
| `dimensionN` | Custom property `dimensionN` (at most 30 properties per event, values cut to 256 characters); name it in Settings › Custom dimensions. |
| `e_c`, `e_a`, `e_n`, `e_v` | Custom event named `<category>/<action>` with properties `category`, `action`, `name` and value `e_v`. `e_c` and `e_a` are both required. |
| `link`, `download` | Outlink or download with that target URL. |
| `search`, `search_cat`, `search_count` | Internal search: a pageview with those properties. |
| `idgoal` (> 0), `revenue` | Custom event `goal:<idgoal>` with value `revenue`. Create an adnek goal that matches it (match type *manual* with the same id, or *event name* `goal:<id>`). URL-based goals are evaluated by adnek's own goal definitions. |
| `idgoal=0` with `ec_id` | Ecommerce order: `ec_id` (order id), `revenue`, `ec_st`, `ec_tx`, `ec_sh`, `ec_dt` (subtotal, tax, shipping, discount), `ec_items` (up to 100 items). An order id the same visitor re-sends counts once. |
| `idgoal=0` without `ec_id` | Cart update with `revenue` as the cart total and `ec_items`. |
| `_pks`, `_pkn`, `_pkc`, `_pkp` | Product page view (SKU, name, category, price). |
| `c_n`, `c_p`, `c_t`, `c_i` | Content impression, or content interaction when `c_i` is set. |
| `ping=1` | Heartbeat: extends the visit so its duration includes time on the last page; never counted as an action and never starts a visit (dropped after the visit ended). |
| `action_name` starting with `404/` | Pageview marked as a not-found page, like `adnek('notfound')`. |
| `_rcn`, `_rck` | Stored campaign name and keyword, used when the page URL carries no campaign parameter. |
| `uadata` | User-Agent Client Hints, used for device detection and never stored. |
| `send_image=0` | Answered with `204`; otherwise a 1×1 GIF. Bulk requests answer `{"status":"success","tracked":n,"invalid":m}`. |

**Not supported:** other custom actions (requests marked `ca=1` that are none of the above, such as media or form
analytics) are answered like accepted hits and counted as dropped with reason `unsupported`. Custom variables
(`_cvar`, `cvar`), plugin flags and other unknown parameters are ignored; the hit itself still counts. Bulk entries
must be query strings; the array-of-objects form is rejected.

**Limits and errors:** at most 64 KB per request and 50 entries per bulk body. Invalid entries in a bulk body are
skipped and counted in `invalid`; a single invalid request gets `400` with a problem-JSON `detail` (unknown website or app,
missing `rec`, relative `url`, …). Titles, names and property values are cut to their limits rather than rejected.

## Privacy

The same rules as for adnek's own tracker apply:

- **Visitor id only with consent.** A request with `consent=1` (sent by the JavaScript tracker once consent was given
  through its consent API) uses `_id` as the visitor id. Without it, adnek uses its cookieless daily hash and ignores
  `_id`. Do Not Track and Global Privacy Control are honoured.
- **User id** (`uid`) is kept only with consent and when the **Keep user IDs** switch of the website or app is on, and is stored as
  a keyed hash, never raw.
- **No overrides from the client.** `cip`, `cid`, `country`, `region`, `city`, `lat`, `long` and `token_auth`
  are ignored: the public endpoint never takes identity or address from the client. `cdt` (the time of a queued
  request) counts only within the last 24 hours, like `ts` on `/api/event`: a later time counts as now, an older
  request is dropped (reason `stale`). Replaying web server logs through this endpoint (Matomo's `import_logs.py`
  sends each line's time as `cdt`) therefore stores only the lines of the last 24 hours. For older traffic use adnek's
  own [log import](server-logs.md) (`adnek import-logs`): it takes the same nginx and Apache log formats, keeps each
  line's time, stores bots separately and can be run again without counting twice. Server-side SDKs should
  therefore pass `ua` and `lang` per visitor, or use [`POST /api/event`](server-side.md) behind a trusted proxy that
  forwards `X-Forwarded-For`.
- The endpoint reads only the tracking host's [opt-out cookie](README.md#opt-out): a visitor who opted out with
  `adnek('optout')` is not tracked here either. Cross-origin requests get their `Origin` echoed with
  `Access-Control-Allow-Credentials: true`, because the JavaScript tracker sends requests with credentials.

Details of the consent modes: [Privacy and compliance](../privacy-and-compliance.md).

> **Mobile apps via Matomo SDKs: limits**
>
> - **Host check.** The mobile SDKs send URLs such as `http://com.example.shop/catalog`. Add the bundle id or package
>   name as an allowed host of the website or app (Settings › Privacy), or add an [app](mobile-apps.md) with it as
>   domain; otherwise the requests are dropped (reason `host`).
> - **Visitors.** Without `consent=1` the SDK's `_id` is ignored and the visitor is the cookieless daily hash of
>   address and user agent. Behind carrier-grade NAT many devices share both, so app visitors are undercounted. A
>   stable visitor id needs consent.
> - **Time.** `cdt` counts for requests queued up to 24 hours; older queued requests are dropped. There is no clock
>   correction for devices with a wrong clock.
> - **Ignored:** `cid`, `token_auth` and the other overrides above, the SDKs' custom variables and plugin requests
>   (media and form analytics, `ca=1` without an event). App version, platform and crash reports need adnek's own
>   protocol ([mobile apps](mobile-apps.md)).

## Routing

Both paths are collector paths, like `/api/event`: the compose stack's Caddy forwards them to adnek, the Helm chart's
Ingress routes them to the collector, and the websites' [tracking hosts](multi-domain.md) serve them. With
[first-party serving](first-party.md), proxy them like the other collector paths. Requests are counted in
`adnek_collector_events_total` and `adnek_collector_dropped_total` with the label `source="matomo"`.

---

Matomo and Piwik are trademarks of their respective owners.
adnek is an independent project and is not affiliated with or endorsed by them.
