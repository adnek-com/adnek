# @adnek/tracker

The adnek browser tracker as an ES module with TypeScript types: privacy-first web analytics, cookieless by default.
It is the same code as the `adnek.js` snippet that every adnek instance serves; use the package instead of the
snippet (not with it) when you bundle your app and want typed calls or no external `script-src` under a strict
Content-Security-Policy. The snippet stays the default way to install adnek
([tracking guide](../docs/tracking/README.md)).

```sh
npm install @adnek/tracker
```

```ts
import { consent, event, init, order, setUserId } from '@adnek/tracker'

// Once, in the browser, before the first render. Copy the values from the snippet in
// Settings › Tracking & snippets: data-site → site, data-api (or the script origin + /api/event) → api,
// data-require-consent → requireConsent, data-cookieless → cookieless, data-domains → domains, …
init({ site: 1, api: 'https://m.example.com/e', requireConsent: true, domains: ['example.com'] })

consent(true) // from your consent tool, on every page load while consent stands
event('signup_click', { value: 49, props: { plan: 'pro' } })
order({
  id: 'A-1001',
  revenue: 49,
  currency: 'EUR',
  items: [{ sku: 'pro', price: 49, quantity: 1 }],
})
setUserId('customer-4711') // a pseudonymous key, sent only with consent
```

Every other call of the snippet's `adnek()` command API has a typed function: `pageview`, `set`, `notFound`, `goal`,
`search`, `trackContent`, `productView`, `cartUpdate`, `requireConsent`, `optout`, `optin`, `getVisitorId` and
`captureException`.

## Error tracking

```ts
import { captureException, init } from '@adnek/tracker'

init({
  site: 1,
  api: 'https://m.example.com/e',
  errors: true,
  release: '2026.12.13+abc123',
  env: 'production',
})

try {
  await checkout()
} catch (err) {
  captureException(err, { props: { area: 'checkout' } }) // handled: true by default
}
```

`errors: true` (the snippet's `data-errors="true"`) captures uncaught errors and unhandled promise rejections as
exception events (unhandled) and sends `captureException()` calls; without it `captureException()` does nothing.
`release` (at most 64 characters) and `env` (at most 32, lower-case `a-z 0-9 _ -`) are sent with every exception. Each
event carries the error type, the message (256 characters) and the stack (50 lines, 16 KiB, with `Caused by:` causes);
never local variables, the DOM or console output. Noise from browser extensions, `ResizeObserver` loop notices and
cross-origin `Script error.` is dropped; an error repeated on a page counts once, and at most 10 are sent per page
load. Exceptions follow the consent rules of every other event and go out after the page's first pageview (on a page
prerendered by speculation rules: once it is shown). Components for React, Vue, Svelte and Angular:
[`@adnek/errors`](../packages/errors/).
Calls before `init()` wait and are sent once it runs; on the server (SSR) every function does nothing.

Without consent the tracker reads and stores nothing on the device, exactly like the snippet. Page views of
single-page apps are tracked automatically through the History API. A React example that typechecks against this
package: [examples/react](../examples/react/).

## Releasing (maintainers)

The package is not published yet. `pnpm --filter @adnek/tracker build` writes `lib/index.js` (ESM) and
`lib/index.d.ts`; `pnpm -r typecheck` checks the React example against them. A release job sets the version and runs:

```sh
pnpm --filter @adnek/tracker version <x.y.z> --no-git-tag-version
pnpm --filter @adnek/tracker publish --access public --no-git-checks   # needs NPM_TOKEN
```

`prepublishOnly` builds first; only `lib/index.js`, `lib/index.d.ts` and this README are packed (`files`).

Licence: AGPL-3.0-only, like the rest of adnek.
