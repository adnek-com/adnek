# Consent managers: connecting your consent tool to adnek

Ready-made callbacks that pass the analytics (statistics) choice from a consent management platform (CMP) to
adnek's consent API, for Usercentrics, Cookiebot, OneTrust, Klaro, consentmanager.net, Borlabs Cookie (WordPress) and
Google Consent Mode v2. The API itself is described in
[Tracking › Privacy](README.md#privacy-cookieless-by-default-consent-optional); what each consent mode means legally is
in [Privacy and compliance](../privacy-and-compliance.md#3-consent-in-the-tracker). This is not legal advice.

Every recipe comes down to two calls:

```js
adnek('consent', true)  // the visitor agreed: read (or create) the consent id adnek_vid
adnek('consent', false) // the visitor declined or withdrew: delete the id
```

## Before you start

**Pick the website's consent mode** (Settings › Privacy › Consent) to match your legal assessment:

| Mode | Snippet | Before consent and after a decline | Use a recipe from this page? |
|---|---|---|---|
| *Optional* (Standard and Strict EU presets) | the default snippet | counted cookieless, nothing read or stored on the device | Yes: the CMP decides only about the consent id, so returning visitors are recognised across days. |
| *Required* | add `data-require-consent="true"` | nothing is sent; events of the current page wait in memory until consent | Yes: the CMP decides whether the visitor is counted at all. |
| *Cookieless only* (CNIL preset) | the snippet from Settings › Tracking, with `data-cookieless="true"` | counted cookieless; consent is never used | No: the tracker ignores `adnek('consent', …)`, so the website needs no CMP entry for adnek. |

**Add adnek to the CMP** as a service (or vendor) named `adnek` in its statistics, analytics or performance category.
In *optional* mode describe what consent changes: "recognises returning visitors with a random id stored in your
browser (`adnek_vid`)". Let the CMP report the choice to adnek; do **not** let it block or delay `adnek.js` itself (no
prior-consent markup or auto-blocking rule on the script): the tracker already reads and stores nothing on the device
until `adnek('consent', true)`, and blocking it loses the cookieless counting of *optional* mode and the waiting
pageview of *required* mode.

**Put the recipe in `<head>`**, after the queue stub and before the CMP's own script (unless the recipe says
otherwise), so that the CMP's first event on page load is not missed. Calls made before `adnek.js` has loaded are
queued, so the first pageview already carries the consent id:

```html
<script>window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) }</script>
<script>/* the recipe for your CMP */</script>
<!-- the CMP's script -->
<script defer src="https://analytics.example.com/adnek.js" data-site="1"></script>
```

Under a strict Content-Security-Policy put both into one of your own script files.

**What every recipe does:**

| Moment | Call | *Optional* mode | *Required* mode |
|---|---|---|---|
| The visitor accepts | `adnek('consent', true)` | the id is created; counting moves from cookieless to the id and the open visit continues | the waiting events of the page go out with the id; counting starts |
| The visitor withdraws or declines | `adnek('consent', false)` | the id is deleted; counting continues cookieless (a new visit) | waiting events are dropped; nothing is sent until the next consent |
| A later page load with consent stored | `adnek('consent', true)` | the stored id is read; the visitor is recognised | events are sent with the id |
| A later page load with a decline stored | `adnek('consent', false)` | a leftover id is deleted; cookieless counting | nothing is sent |
| A page load before any decision | nothing | cookieless counting | events wait in memory until the visitor decides |

The tracker reads the stored id only after `adnek('consent', true)` on that page, so a recipe must apply a stored
decision on **every page load**, not only when the visitor changes it. The recipes also never call
`adnek('consent', false)` before the visitor has decided: in *required* mode that would drop the waiting pageview of
the page on which the visitor then agrees (and with it the visit's source and campaign).
Calling `adnek('consent', true)` again is harmless: the id stays the same.

## Usercentrics

For the Web CMP v3, which dispatches `UC_CONSENT` on every page load and after every change. Replace `adnek` with the
service name you gave adnek in the Admin Interface.

```js
// Docs: https://usercentrics.com/docs/web/features/events/uc-consent/ and https://usercentrics.com/docs/consent-status
window.addEventListener('UC_CONSENT', function (e) {
  var s = Object.values(e.detail.services || {}).find(function (s) { return s.name === 'adnek' })
  if (!s) return
  if (s.consent.given) adnek('consent', true)
  else if (s.consent.type === 'EXPLICIT') adnek('consent', false) // IMPLICIT: the visitor has not decided yet
})
```

Accept, withdraw and page load all arrive as `UC_CONSENT`; `consent.type` is `IMPLICIT` until the visitor interacts
with the banner.

## Cookiebot

```js
// Docs: https://www.cookiebot.com/en/developer/ (CookiebotOnConsentReady, Cookiebot.consent.statistics)
window.addEventListener('CookiebotOnConsentReady', function () {
  adnek('consent', !!(window.Cookiebot && Cookiebot.consent.statistics))
})
```

`CookiebotOnConsentReady` fires once the consent state is known, "either from being submitted or loaded from an
existing cookie": on every page load with a stored decision and after each change in the banner or the cookie
declaration. Before the visitor decides it does not fire, so nothing is called.

## OneTrust

Uses the default *Performance* category `C0002`; use the id of the category you put adnek in.

```js
// Docs: https://developer.onetrust.com/onetrust/docs/javascript-events-guide (OneTrustGroupsUpdated)
//       https://developer.onetrust.com/onetrust/docs/javascript-api (OneTrust.IsAlertBoxClosed)
window.addEventListener('OneTrustGroupsUpdated', function (e) {
  if (e.detail.indexOf('C0002') >= 0) adnek('consent', true)
  else if (window.OneTrust && OneTrust.IsAlertBoxClosed()) adnek('consent', false) // only after a decision
})
```

`OneTrustGroupsUpdated` fires each time the script loads and whenever the visitor updates the preferences;
`event.detail` lists the active groups. `IsAlertBoxClosed()` is false while no valid decision exists.

## Klaro

Add adnek as a service to your Klaro configuration. Klaro calls the service `callback` on page load and on every
change; before a decision the value is `false`, so the recipe checks for Klaro's own cookie, which exists only after
the visitor decided.

```js
// Docs: https://klaro.org/docs/integration/annotated-configuration (services[].callback, storageName)
var klaroConfig = {
  // … your settings
  services: [
    {
      name: 'adnek',
      purposes: ['analytics'],
      default: false,
      callback: function (consent) {
        if (consent) adnek('consent', true)
        else if (/(?:^|; )klaro=/.test(document.cookie)) adnek('consent', false)
      },
    },
  ],
}
```

With a custom `storageName` use that name instead of `klaro`; with `storageMethod: 'localStorage'` test
`localStorage.getItem('klaro')` instead of the cookie.

## consentmanager.net

Create adnek as a custom vendor in your vendor list and use its id in place of `s123`. Place this after the
consentmanager.net script.

```js
// Docs: https://www.consentmanager.net/en/books/cmp/page/cmp-events
//       https://www.consentmanager.net/en/books/cmp/page/checking-consent-for-a-vendor
__cmp('addEventListener', ['consent', function () {
  var v = __cmp('getCMPData').vendorConsents || {}
  adnek('consent', !!v['s123'])
}, false], null)
```

The `consent` event fires when the CMP "has gathered consent or a preexisting cookie was found": after each decision
and on every page load with a stored one, never before the visitor decided.

## Borlabs Cookie (WordPress)

For Borlabs Cookie 3. Create a service with the ID `adnek` in the *Statistics* group (Borlabs Cookie › Services), then
print this early in `<head>`, before Borlabs Cookie's script, for example from your theme with
`add_action('wp_head', …, 1)` or a header-code plugin.

```js
// Docs: https://borlabs.io/kb/javascript-api-v3/ (events, BorlabsCookie.Consents.hasConsent)
function adnekBorlabs(saved) {
  if (window.BorlabsCookie.Consents.hasConsent('adnek')) adnek('consent', true)
  else if (saved) adnek('consent', false)
}
window.addEventListener('borlabs-cookie-after-init', function () { adnekBorlabs(false) }) // every page load
window.addEventListener('borlabs-cookie-consent-saved', function () { adnekBorlabs(true) }) // the visitor saved a choice
```

On page load only a granted consent is applied: a stored decline needs no call, because the tracker never reads the
id without `adnek('consent', true)`. A decline or withdrawal saved in the dialog deletes the id.

## Google Consent Mode v2

If your CMP already sets Google Consent Mode (`gtag('consent', 'update', { analytics_storage: … })`), adnek can follow
its `analytics_storage` signal instead of a CMP-specific recipe. Paste this hook after the queue stub, anywhere before
`adnek.js`; it reads consent commands already in the `dataLayer` and the ones pushed later.

```html
<!-- Docs: https://developers.google.com/tag-platform/security/guides/consent (gtag('consent', 'default'|'update', …)) -->
<script>
;(function (dl) {
  function seen(c) {
    // gtag() pushes its arguments object: ['consent', 'update', { analytics_storage: 'granted' | 'denied', … }]
    if (!c || c[0] !== 'consent' || c[1] !== 'update' || !c[2]) return
    if (c[2].analytics_storage === 'granted') adnek('consent', true)
    else if (c[2].analytics_storage === 'denied') adnek('consent', false)
  }
  Array.prototype.forEach.call(dl, seen)
  var push = dl.push
  dl.push = function () {
    Array.prototype.forEach.call(arguments, seen)
    return push.apply(dl, arguments)
  }
})(window.dataLayer = window.dataLayer || [])
</script>
```

- **Accept and withdraw:** the CMP sends `gtag('consent', 'update', …)`; `granted` and `denied` map to `true` and
  `false`.
- **Page load:** CMPs that support Consent Mode send an `update` with the stored decision on every page load; that is
  what the hook applies.
- **`default` is ignored on purpose.** A default is not a decision, and region-specific defaults
  (`region: ['ES', 'US-AK']`) depend on where the visitor is, which the page cannot see. A default of `denied`
  followed by an `update` to `granted` must not delete the id in between. Visitors who never get an `update` are
  counted cookieless (*optional*) or not at all (*required*).
- The hook wraps `dataLayer.push` and calls the previous `push`, so tag managers that wrap it too keep working,
  whichever loads first. It needs no Google tag on the page: a CMP that only writes Consent Mode commands to the
  `dataLayer` is enough.

## Several subdomains

With `data-cookie-domain="example.com"` the consent id is one cookie for `www`, `app` and every other subdomain
([sibling subdomains](multi-domain.md#sibling-subdomains-one-brand-several-hosts)). Store the CMP's decision for the
whole domain as well (most CMPs have a cookie domain setting), so every subdomain reports the same choice: a withdrawal
on one subdomain deletes the shared id for all of them, and a decision stored per host would let another subdomain
create a new one.

## Checking that it works

1. Open the website in a private window and the browser's network tab. Before you decide, each
   `POST …/api/event` body has `"consent":false` (*optional*) or no request is sent (*required*).
2. Accept: the next request carries `"consent":true` and a `vid`. In the console,
   `adnek('getVisitorId', console.log)` prints the id.
3. Reload: the first pageview carries the same `vid`.
4. Withdraw in the CMP: requests show `"consent":false` again (*optional*) or stop (*required*), and
   `adnek('getVisitorId', console.log)` prints `undefined`.

In reports, the `consent` dimension (`consented` / `anonymous`) and the consent rate in Settings › Privacy show the
result.
