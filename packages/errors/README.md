# @adnek/errors

Error tracking for React, Vue, Svelte and Angular apps that use adnek: an error boundary and framework error handlers
that send what they catch as exception events. Zero dependencies; React is an optional peer dependency of the
`react` entry only. Each entry sends through `window.adnek`, which both the snippet and
[`@adnek/tracker`](../../tracker/)'s `init()` provide, or through a capture function you pass in.

Turn error capture on first: `data-errors="true"` on the snippet, or `init({ errors: true })` with `@adnek/tracker`.
Without it the exceptions are not sent. Uncaught errors and unhandled rejections are then captured already; these
entries add the errors that frameworks catch themselves.

```sh
npm install @adnek/errors
```

## React and Next.js

```tsx
import { AdnekErrorBoundary, captureException } from '@adnek/errors/react'

export function Root() {
  return (
    <AdnekErrorBoundary fallback={({ reset }) => <button onClick={reset}>Try again</button>}>
      <App />
    </AdnekErrorBoundary>
  )
}

// A caught error, handled: true by default:
captureException(err, { props: { area: 'checkout' } })
```

`fallback` is a node or a function of `{ error, reset }`. Errors caught by the boundary count as unhandled. In
Next.js wrap the children of your root layout (a client component), and call `captureException(error)` in
`app/global-error.tsx`.

## Vue and Nuxt

```ts
import { AdnekVue } from '@adnek/errors/vue'

app.use(AdnekVue) // after plugins that set app.config.errorHandler: theirs is still called
```

In Nuxt, register it in a client plugin: `defineNuxtPlugin((nuxt) => { nuxt.vueApp.use(AdnekVue) })`.

## SvelteKit

```ts
// src/hooks.client.ts
import { adnekHandleError } from '@adnek/errors/svelte'

export const handleError = adnekHandleError() // or adnekHandleError({ handler: yourHandleError })
```

Not-found errors (status 404) are not reported. Server-side errors (`hooks.server.ts`) belong to a backend
integration such as [`@adnek/node`](../node/).

## Angular

```ts
import { ErrorHandler } from '@angular/core'
import { AdnekErrorHandler } from '@adnek/errors/angular'

providers: [{ provide: ErrorHandler, useClass: AdnekErrorHandler }]
```

The handler logs every error to the console like Angular's default one.

## With @adnek/tracker and a capture function

`window.adnek` is set by `init()` of `@adnek/tracker`, so the defaults work with the npm package too. To send
elsewhere (tests, a wrapper of your own), pass a function with the signature of `captureException`:

```tsx
import { captureException } from '@adnek/tracker'

const boundary = <AdnekErrorBoundary capture={captureException} fallback="Something went wrong" />
app.use(AdnekVue, { capture: captureException })
export const handleError = adnekHandleError({ capture: captureException })
const provider = { provide: ErrorHandler, useValue: new AdnekErrorHandler(captureException) }
```

## What is sent

The error type, its message (256 characters) and stack (50 lines, with `Caused by:` causes), the page URL and the
release and environment of the snippet (`data-release`, `data-env`). Never local variables, component props or state,
the DOM or console output. Keep personal data out of error messages.

Licence: MIT.
