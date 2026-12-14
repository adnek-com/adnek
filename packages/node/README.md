# @adnek/node

Error tracking for Node.js servers that use adnek: Express and Fastify error handlers, uncaught exceptions and
unhandled rejections, sent as exception events to your adnek instance. Zero dependencies, Node 18 or later
(`fetch`).

```sh
npm install @adnek/node
```

```ts
import { createAdnek } from '@adnek/node'

const adnek = createAdnek({
  endpoint: 'https://analytics.example.com', // your adnek instance
  token: process.env.ADNEK_TOKEN ?? '', // a secret ingest token (adks_…) with ingest:write on the website
  site: 1,
  release: process.env.GIT_SHA, // default: ADNEK_RELEASE
  env: 'production', // default: ADNEK_ENV
})

// Express: after your routes
app.use(adnek.expressErrorHandler)

// Fastify
fastify.addHook('onError', adnek.fastifyOnError)

// Uncaught exceptions and unhandled rejections (opt-in)
adnek.captureUncaught()

// By hand, with or without a request
adnek.captureException(err, { req, route: '/users/:id', props: { job: 'import' } })
```

Express and Fastify errors are reported when their status is 500 or more (`err.status` / `err.statusCode`, default
500), with the route template and `props.status`; client errors (4xx) are not. `captureUncaught()` keeps Node's
behaviour: without other listeners the process prints the error and exits with code 1, once the event has been sent.
Call `await adnek.flush()` before a planned exit; the queue is also sent when the event loop drains, in one attempt
without retries, and retry waits never keep the process alive.

## Linking an error to the visit

With `req`, the visitor's IP address and User-Agent go along as `ip` and `ua`, so adnek joins the error to the
visitor's open visit exactly as for their pageviews (cookieless, nothing extra in the browser); an error never starts
a visit of its own. The IP is the socket's address; behind your own reverse proxy set `trustProxy: true` to take the
`X-Forwarded-For` entry that proxy appended instead (the rightmost: entries to its left come from the client and can be
forged). With several proxies that each append, give their number, e.g. `trustProxy: 2` for a CDN in front of a load
balancer. Express apps with `app.set('trust proxy', …)` use `req.ip`. A visitor who sends `DNT: 1` or `Sec-GPC: 1` is
honoured as in the browser.

## What is sent

The error type, its message (256 characters) and stack (50 lines, 16 KiB, with `Caused by:` causes), the request
URL without query string and fragment, the route, the visitor's IP (anonymised by adnek, never stored) and User-Agent,
release, environment, your props and the package version as `sdk` (`node/<version>`). Never request or response
bodies, cookies or other headers. Keep personal data out of error messages.

## Delivery

Events wait at most `flushInterval` (1 s) and go out in batches of up to 50, with a 2 s timeout per request. `429`,
`5xx` and network errors are retried three times (after `Retry-After`, else 1, 2 and 4 s); on `400` only the events
the server lists as invalid are dropped and the rest resent; `401` (wrong token) logs one warning. Each event carries a
random id (`eid`) that stays the same in retries, so the server stores it once. At most 1000 events
wait while the endpoint is unreachable. Nothing is ever thrown into your app.

Licence: MIT.
