# Error tracking

adnek records the JavaScript errors your visitors hit in the browser and the errors your backend raises while
serving them. It groups them by cause and ties them to the visits, pages, browsers and releases it already knows
about. You see which errors are new, which ones came back after a fix, and which pages and conversions they touch.
Alerts, webhooks, the REST API and MCP cover them too.

adnek stores **the error type, its message, the stack trace and the page or request URL without its query string**,
and nothing around them: no request or response bodies, headers or cookies, no form
values, no local variables, no click or console breadcrumbs, no screenshots and no session replay. The visit's own
pageviews and events are the context, for people who may see visits.

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout.

## Turn it on

1. Turn on the feature **Errors** in Settings › Features of the website. It shows the Errors report and adds
   `data-errors="true"` to the snippet in Settings › Tracking & snippets. New websites with the *Web app or SaaS*
   preset start with it on.
2. Copy the snippet again, or add the attributes yourself:

   ```html
   <script defer src="https://analytics.example.com/adnek.js" data-site="1"
           data-errors="true" data-release="2026.12.13+3f9a1c2" data-env="production"></script>
   ```

| Attribute | Meaning |
|---|---|
| `data-errors` | `"true"`: capture uncaught errors and unhandled promise rejections, and accept `adnek('exception', …)`. It loads the error capture script from next to the tracker (`/adnek-errors.js`, about 1 KB gzipped; `/a-errors.js` for `/a.js`, `<name>-errors.js` next to a renamed or proxied script, see [first-party serving](first-party.md)). |
| `data-release` | Optional: the version of your code, up to 64 characters (longer is cut), e.g. a date, a version number or a commit hash. Set it from your build; the snippet in Settings does not carry it. |
| `data-env` | Optional: the environment, up to 32 characters of `a-z`, `0-9`, `_` and `-` (lower-cased), e.g. `production` or `staging`. Any other value is left out. |

The collector accepts exception events whether the feature is on or not, as for every feature: it decides what
the reports show, not what is stored. Without `data-errors` the tracker captures nothing, and `adnek('exception', …)`
does nothing.

**With the npm package** [`@adnek/tracker`](../../tracker/README.md), pass the same as options:

```ts
import { captureException, init } from '@adnek/tracker'

init({ site: 1, api: 'https://analytics.example.com/api/event', errors: true, release: '2026.12.13+3f9a1c2', env: 'production' })

try {
  await submitOrder()
} catch (error) {
  captureException(error, { props: { step: 'payment' } })
  showRetry()
}
```

`captureException(error, { handled, props })` takes the same options as `adnek('exception', …)` ([below](#report-errors-yourself)).

## What is captured

- **Uncaught errors** (`window` `error` events) and **unhandled promise rejections** are reported as *unhandled*
  (`props.fatal = "1"`).
- **Errors you report yourself** ([below](#report-errors-yourself)) are *handled* unless you say otherwise.
- Each report carries the error's type (`TypeError`), its message (cut to 256 characters), its stack (cut to 16 KiB
  and 50 lines), the `cause` chain (up to 5 levels, appended as `Caused by: …`; up to 10 errors of an
  `AggregateError`), the page URL, and `release` and `env` when set.
- A value that is no `Error` has no stack. A promise rejected with one becomes the type `UnhandledRejection`, any
  other thrown or reported one (a string, an object) the type `NonError`. The message is the value as text, for an
  object only its keys (`Object with keys: code, detail`), never its values.
- Failed loads of images, scripts and styles are no JavaScript errors and are not reported.

**Filtered in the browser** (never sent), because they are not your code's errors or carry no information:

- errors whose stack has a frame from a browser extension (`chrome-extension://`, `moz-extension://`,
  `safari-extension://`, `safari-web-extension://`, `webkit-masked-url:`);
- well-known noise from extensions, wallets, ad scripts and in-app browsers, such as `Extension context invalidated`,
  redefinitions of `ethereum` or `solana`, `Cannot redefine property: googletag`, `_AutofillCallbackHandler` and
  `Java object is gone`;
- `ResizeObserver loop limit exceeded` and `ResizeObserver loop completed with undelivered notifications` (harmless
  browser warnings);
- `Script error.` without a stack (next section).

Network errors (`Failed to fetch`, `Load failed`, `NetworkError when attempting to fetch resource.`) and failed
code-split chunks (`ChunkLoadError`, `Failed to fetch dynamically imported module`) **are** sent: they are real
failures for the visitor, often right after a deploy. Each kind forms one group ([grouping](#how-errors-are-grouped)).

**Duplicates and caps.** An error with the same type, message and first stack frame is sent once per page load, so
an error in a loop costs one event. At most **10 errors per page load** are sent; route changes in a single-page app
do not reset the count. Both apply to errors you report yourself as well. Errors go through the same queue as
pageviews, so consent applies to them unchanged ([privacy](#privacy)), and they go out only after the page's first
pageview (on a prerendered page, once it is shown).

Errors raised before `adnek.js` runs are not seen. Between `adnek.js` and `adnek-errors.js`, up to 30 errors are held
and sent once `adnek-errors.js` has loaded.

### "Script error." from scripts on another host

When a script from another origin (a CDN, a separate static host) throws, the browser hides the details from the
page and reports only `Script error.` with no stack. adnek drops these, so errors in such scripts do not show up at
all. To see them, load the script with `crossorigin="anonymous"`:

```html
<script defer src="https://static.example.com/app.3f9a1c.js" crossorigin="anonymous"></script>
```

and serve it with a CORS header that allows your pages, e.g. `Access-Control-Allow-Origin: *` (or your page's
origin). Both are needed: with the attribute but without the header the browser refuses to run the script.

## Report errors yourself

For errors your code catches, and for framework error handlers:

```js
try {
  await checkout()
} catch (error) {
  adnek('exception', error, { props: { step: 'payment' } })
}

adnek('exception', error, { handled: false }) // an error your code could not recover from
```

| Option | Meaning |
|---|---|
| `handled` | Default `true`. `false` counts the error as *unhandled*, like an uncaught one. |
| `props` | Custom properties, by the rules of [event properties](README.md#custom-events-values-and-properties). The keys adnek sets itself (`message`, `fatal`, `source`, `release`, `env`, `route`, `grouping`, `fingerprint`) are overwritten or dropped, never rejected. |

TypeScript: extend the `Window` declaration from the [tracking guide](README.md#react-vite-create-react-app-react-router)
with `(cmd: 'exception', error: unknown, opts?: { handled?: boolean; props?: Props }): void`.

## Frameworks

Every framework has one place where errors end up that it caught itself. Hook adnek in there. Errors the framework
does not catch still reach the browser's handler and are captured by `data-errors` without code.

The optional package [**`@adnek/errors`**](../../packages/errors/README.md) contains the same few lines for each
framework: `AdnekErrorBoundary` from `@adnek/errors/react`, `AdnekVue` from `…/vue`, `adnekHandleError` from
`…/svelte` and `AdnekErrorHandler` from `…/angular`; each entry also exports `captureException`. The snippets below
need no package.

### React and Next.js

React 19 reports errors its error boundaries catch, and errors no boundary catches, through options of the root:

```tsx
createRoot(document.getElementById('root')!, {
  onCaughtError: (error) => window.adnek?.('exception', error),
  onUncaughtError: (error) => window.adnek?.('exception', error, { handled: false }),
}).render(<App />)
```

With the package, an error boundary that reports what it catches:

```tsx
import { AdnekErrorBoundary } from '@adnek/errors/react'

<AdnekErrorBoundary fallback={<p>Something went wrong.</p>}>
  <Checkout />
</AdnekErrorBoundary>
```

`fallback` is a node or a function of `{ error, reset }`; errors the boundary catches count as unhandled.

Next.js App Router: report from `app/global-error.tsx` (and `app/error.tsx` for segments):

```tsx
'use client'
import { useEffect } from 'react'

export default function GlobalError({ error, reset }: { error: Error & { digest?: string }; reset: () => void }) {
  useEffect(() => {
    window.adnek?.('exception', error, { handled: false })
  }, [error])
  return (
    <html>
      <body>
        <p>Something went wrong.</p>
        <button onClick={() => reset()}>Try again</button>
      </body>
    </html>
  )
}
```

Errors in server components, route handlers and server actions happen on the server: report them with
`onRequestError` in `instrumentation.ts` and [`@adnek/node`](#nodejs-express-fastify):

```ts
// instrumentation.ts
export async function onRequestError(error: unknown, request: { path: string; headers: Record<string, string | string[] | undefined> }, context: { routePath: string }) {
  if (process.env.NEXT_RUNTIME !== 'nodejs') return
  const { adnek } = await import('./lib/adnek') // createAdnek({ …, trustProxy: true }), see Node.js below
  adnek.captureException(error, {
    req: { url: request.path, headers: request.headers, protocol: 'https' },
    route: context.routePath,
    handled: false,
  })
  await adnek.flush()
}
```

`request` has no socket, so the visitor's address comes from `X-Forwarded-For` (`trustProxy`).

### Vue and Nuxt

```ts
// main.ts
const app = createApp(App)
const previous = app.config.errorHandler
app.config.errorHandler = (err, instance, info) => {
  window.adnek?.('exception', err, { handled: false, props: { info } })
  if (previous) previous(err, instance, info)
  else console.error(err)
}
app.mount('#app')
```

Nuxt, as a client plugin:

```ts
// plugins/adnek-errors.client.ts
export default defineNuxtPlugin((nuxtApp) => {
  nuxtApp.hook('vue:error', (err, _instance, info) => {
    window.adnek?.('exception', err, { handled: false, props: { info } })
  })
})
```

### Svelte and SvelteKit

SvelteKit, for errors during loading and rendering in the browser:

```ts
// src/hooks.client.ts
import type { HandleClientError } from '@sveltejs/kit'

export const handleError: HandleClientError = ({ error, status }) => {
  if (status !== 404) window.adnek?.('exception', error, { handled: false })
}
```

`hooks.server.ts` has the same hook (`HandleServerError`) for errors on the server: report those with
[`@adnek/node`](#nodejs-express-fastify):

```ts
// src/hooks.server.ts
import type { HandleServerError } from '@sveltejs/kit'
import { adnek } from '$lib/server/adnek' // createAdnek({ … }), see Node.js below

export const handleError: HandleServerError = ({ error, event, status }) => {
  if (status === 404) return
  adnek.captureException(error, {
    req: {
      url: event.url.pathname,
      protocol: event.url.protocol.slice(0, -1),
      headers: Object.fromEntries(event.request.headers),
      socket: { remoteAddress: event.getClientAddress() },
    },
    route: event.route.id ?? undefined,
    handled: false,
  })
}
```

Svelte 5 without SvelteKit, for a part of the page:

```svelte
<svelte:boundary onerror={(error) => window.adnek?.('exception', error)}>
  <Checkout />
  {#snippet failed(error, reset)}<button onclick={reset}>Try again</button>{/snippet}
</svelte:boundary>
```

### Angular

Angular catches every error in components and services and passes it to its `ErrorHandler`:

```ts
// adnek-error-handler.ts
import { ErrorHandler, Injectable } from '@angular/core'

@Injectable()
export class AdnekErrorHandler implements ErrorHandler {
  handleError(error: unknown): void {
    ;(window as any).adnek?.('exception', error, { handled: false })
    console.error(error)
  }
}

// app.config.ts
export const appConfig = { providers: [{ provide: ErrorHandler, useClass: AdnekErrorHandler }] }
```

## Backends

Backends send their errors to [`POST /api/v1/ingest/events`](server-side.md) with an **ingest token**: a service
token with the permission `ingest:write`, limited to the website (Settings › Organization › Service accounts, or
`adnek token create --org-id 1 --name "API errors" --scopes ingest:write --site-ids 1`). Keep it in your server's
secrets; never put it into a page or an app. The token lets the backend pass on the visitor's IP address and user
agent (`ip`, `ua`) and allows any `http(s)` URL as `url`, such as your API host. A personal token (`adkp_…`), an
unknown or revoked token, or one without `ingest:write` on any website gets `401` for the whole request; a token that
does not cover the event's website gets `400` for that event.

An exception from a backend:

```json
{
  "site": 1, "type": "exception", "name": "KeyError",
  "props": { "message": "'customer_id'", "fatal": "1", "status": "500" },
  "stack": "Traceback (most recent call last):\n  File \"/app/orders.py\", line 42, in create\n    ...",
  "url": "https://api.example.com/orders", "route": "/orders/{id}",
  "release": "2026.12.13+3f9a1c2", "env": "production",
  "ip": "203.0.113.7", "ua": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 …"
}
```

| Field | Meaning |
|---|---|
| `name` | The exception type, 1–200 characters. |
| `props.message` | The message, cut to 256 characters. |
| `props.fatal` | `"1"` for an error that reached your framework's error handler or crashed the request, `"0"` for one you caught and reported. |
| `stack` | The stack trace as your language prints it, cut to 16 KiB. |
| `url` | The request URL; the query string and fragment are removed anyway. For jobs without a request, a URL that names the job, e.g. `https://worker.example.com/jobs/nightly-invoices`. |
| `route` | Optional: the route template (`/orders/{id}`, `/users/:id`), up to 200 characters (longer is cut). With a token only: without one it is a `400` on `/api/v1/ingest/events` and ignored on `/api/event`. |
| `release`, `env` | Optional, as in the browser. |
| `ip`, `ua` | The visitor's IP address and user agent, so the error joins the visit ([linking](#link-backend-errors-to-the-visit)). |

Custom props such as `status` (the HTTP status) follow the rules of
[event properties](README.md#custom-events-values-and-properties). adnek marks the error's source as *server*
itself, from the token.

Rules for every integration: send in the background with a timeout of about 2 seconds, never let reporting throw
into the request, batch up to 50 events, retry `429` and `5xx` with backoff, and on `400` drop the events the
response lists in `invalid` and send the rest again. Complete, tested versions of the Go, Python and PHP snippets
below, with batching, retries and proxy handling, are in [`packages/snippets/`](../../packages/snippets/README.md):
copy the file into your project.

### Node.js (Express, Fastify)

`@adnek/node` has no dependencies and uses `fetch` (Node.js 18+):

```js
import { createAdnek } from '@adnek/node'

export const adnek = createAdnek({
  endpoint: 'https://analytics.example.com',
  site: 1,
  token: process.env.ADNEK_INGEST_TOKEN ?? '',
  release: process.env.GIT_SHA, // default: ADNEK_RELEASE
  env: 'production', // default: ADNEK_ENV
  // trustProxy: true, // behind your own reverse proxy: the X-Forwarded-For entry it appended
})

// Express: after your routes, before your own error handler
app.use(adnek.expressErrorHandler)

// Fastify
fastify.addHook('onError', adnek.fastifyOnError)

// Uncaught exceptions and unhandled rejections of the process (opt-in)
adnek.captureUncaught()

// By hand, with or without a request
adnek.captureException(error, { req, route: '/orders/:id', props: { job: 'import' } })
```

Express and Fastify errors with a status of 500 or more are reported as unhandled, with the route template and
`props.status`; client errors (4xx) are not. With `req`, the request URL without query string, the visitor's IP
address (the socket's, or with `trustProxy` the `X-Forwarded-For` entry your proxy appended) and user agent go
along, and `DNT: 1` or `Sec-GPC: 1` is honoured. `captureException` never throws: it queues the event, and the queue
goes out within a second in batches of up to 50. Call `await adnek.flush()` before a planned exit and at the end of
a serverless function. `captureUncaught()` keeps Node's behaviour: without other listeners the process prints the
error and exits once the event is sent. Details: [`@adnek/node`](../../packages/node/README.md).

### Go (`net/http`)

```go
// Recover reports a panic in a handler to adnek and answers 500.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			ip, _, _ := net.SplitHostPort(r.RemoteAddr) // behind a proxy: the visitor's address from X-Forwarded-For
			body, _ := json.Marshal(map[string]any{
				"site": 1, "type": "exception", "name": fmt.Sprintf("%T", v), "stack": string(debug.Stack()),
				"props": map[string]string{"message": fmt.Sprint(v), "fatal": "1"},
				"url":   "https://" + r.Host + r.URL.Path, "route": r.Pattern,
				"release": os.Getenv("GIT_SHA"), "env": "production", "ip": ip, "ua": r.UserAgent(),
			})
			go sendToAdnek(body)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}()
		next.ServeHTTP(w, r)
	})
}

func sendToAdnek(body []byte) {
	req, _ := http.NewRequest(http.MethodPost, "https://analytics.example.com/api/v1/ingest/events", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+os.Getenv("ADNEK_INGEST_TOKEN"))
	if res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req); err == nil {
		res.Body.Close()
	}
}
```

For errors you handle yourself, send the same body with `"fatal": "0"`, the error's type (`fmt.Sprintf("%T", err)`)
and `err.Error()` as message.

### Python (ASGI and WSGI)

```python
import json, os, threading, traceback, urllib.request

def report_to_adnek(exc, url, route=None, ip=None, ua=None):
    body = json.dumps({
        "site": 1, "type": "exception", "name": type(exc).__name__,
        "props": {"message": str(exc)[:256], "fatal": "1"},
        "stack": "".join(traceback.format_exception(exc)),
        "url": url, "route": route, "release": os.environ.get("GIT_SHA"), "env": "production",
        "ip": ip, "ua": ua,
    }).encode()
    req = urllib.request.Request("https://analytics.example.com/api/v1/ingest/events", body, {
        "Content-Type": "application/json", "Authorization": "Bearer " + os.environ["ADNEK_INGEST_TOKEN"]})

    def send():
        try:
            urllib.request.urlopen(req, timeout=2).close()
        except Exception:
            pass
    threading.Thread(target=send, daemon=True).start()


class AdnekMiddleware:  # ASGI: app = AdnekMiddleware(app), e.g. FastAPI, Starlette
    def __init__(self, app):
        self.app = app

    async def __call__(self, scope, receive, send):
        try:
            await self.app(scope, receive, send)
        except Exception as exc:
            if scope["type"] == "http":
                h = dict(scope["headers"])
                url = f'{scope["scheme"]}://{h.get(b"host", b"").decode()}{scope["path"]}'
                report_to_adnek(exc, url, ip=(scope.get("client") or [None])[0], ua=h.get(b"user-agent", b"").decode())
            raise


def adnek_wsgi(app):  # WSGI: application = adnek_wsgi(application)
    from wsgiref.util import request_uri

    def wrapped(environ, start_response):
        try:
            return app(environ, start_response)
        except Exception as exc:
            report_to_adnek(exc, request_uri(environ, include_query=False),
                            ip=environ.get("REMOTE_ADDR"), ua=environ.get("HTTP_USER_AGENT"))
            raise
    return wrapped
```

`traceback.format_exception(exc)` with one argument needs Python 3.10. Frameworks that turn exceptions into a 500
page before the middleware sees them (Django, Flask) need their own hook as well: Django's `got_request_exception`
signal, Flask's `@app.errorhandler(Exception)`.

### PHP

```php
function adnek_exception(Throwable $e, bool $fatal = false): void {
    $body = json_encode([
        'site' => 1, 'type' => 'exception', 'name' => get_class($e),
        'props' => ['message' => mb_substr($e->getMessage(), 0, 256), 'fatal' => $fatal ? '1' : '0'],
        'stack' => $e->getTraceAsString(),
        'url' => 'https://' . ($_SERVER['HTTP_HOST'] ?? 'cli.example.com') . strtok($_SERVER['REQUEST_URI'] ?? '/', '?'),
        'release' => getenv('GIT_SHA') ?: null, 'env' => 'production',
        'ip' => $_SERVER['REMOTE_ADDR'] ?? null, 'ua' => $_SERVER['HTTP_USER_AGENT'] ?? null,
    ]);
    $ch = curl_init('https://analytics.example.com/api/v1/ingest/events');
    curl_setopt_array($ch, [
        CURLOPT_POST => true, CURLOPT_POSTFIELDS => $body, CURLOPT_RETURNTRANSFER => true, CURLOPT_TIMEOUT => 2,
        CURLOPT_HTTPHEADER => ['Content-Type: application/json', 'Authorization: Bearer ' . getenv('ADNEK_INGEST_TOKEN')],
    ]);
    curl_exec($ch);
    curl_close($ch);
}

set_exception_handler(function (Throwable $e): void {
    http_response_code(500);
    echo 'Internal error';
    if (function_exists('fastcgi_finish_request')) fastcgi_finish_request(); // the visitor does not wait for the report
    adnek_exception($e, true);
});
```

Fatal errors (out of memory, a missing class) are no exceptions: report them from `register_shutdown_function` with
`error_get_last()`. Frameworks with their own handler (Laravel's `reportable`, Symfony's `kernel.exception` event, a
PSR-15 middleware) call `adnek_exception()` from there.

## Link backend errors to the visit

A backend error is most useful next to the visit it broke. adnek joins it to the visitor's open visit, in this order
of preference:

1. **Nothing extra (cookieless).** Forward the visitor's IP address and user agent as `ip` and `ua`. The collector
   computes the same daily visitor id from them as for the browser's pageview, so the error joins that visit. No
   identifier travels from the browser. This works whenever the browser called your backend directly, so your
   backend sees the same address and user agent as adnek does (behind a proxy, take the address from its
   `X-Forwarded-For`).
2. **Consented visitor id.** With the visitor's consent, the page reads the id and sends it to your backend, for
   example in a header your API client adds:

   ```js
   adnek('getVisitorId', (vid) => { if (vid) api.defaults.headers['X-Adnek-Vid'] = vid })
   ```

   The backend sends it as `vid` with `"consent": true`. The callback gets nothing without consent, and adnek never
   adds such a header on its own. With the npm package: `getVisitorId()`.
3. **User id.** For signed-in users with consent and *Keep user IDs* on, send `uid`, as the browser does
   ([user IDs](README.md#user-ids-and-user-profiles)).

An error of a website or backend never starts a visit of its own. Without an open visit it is stored without one (a
crawler hitting a broken API, a nightly job). An app's exception is different: it joins the open visit or starts one,
so a crash sent with the next launch still makes a crashed visit ([apps](mobile-apps.md)). Errors are passive either
way: they do not change the bounce rate or the number of actions in the visitor log.

Traffic figures (visitors, users, real-time, journeys, retention) count only events in a visit, so an error without
one adds no visit or visitor there. Error figures count every error, with a visit or without: `exceptions`,
`crashes` and `exception_visitors` (all errors of a backend that does not forward the visitor's IP address and user agent count as one visitor per day). Only the visit-based shares, *error-free visits* (`crash_free_visits`) and
`crash_free_visitors`, count only errors linked to a visit.

## How errors are grouped

adnek puts errors with the same cause into one group, so a bug that hit 3,000 visitors is one row:

- **Same error type at the same place in your code.** adnek parses the stack trace by its format, keeps the frames
  from your own code (it skips frames from browser extensions, `node_modules`, the standard library, vendored
  packages and the runtime; without any frame of your own it takes the first library frames) and uses the file and
  function names of the first five of them. Java traces add the types of their `Caused by:` exceptions.
- **Line numbers, columns and build hashes are ignored**, so a deploy does not split a group: file names lose their
  build hashes (`app.3f9a1c.js` and `app.8b2e07.js`, `index-DiwrgTda.js` and `index-B_x9Lk2a.js` count as one file),
  and version and build-id directories in paths count as one.
- **Minified and anonymous code is grouped coarser.** When the top frame comes from minified code (one- or two-letter
  function names, a `.min.` file) or has no function name, adnek groups by the error type, its message and the file
  name, because minified names change with every build and a missing name would merge unrelated errors of one
  bundle. Two different bugs with the same message in the same file can then share a group.
- **Network and chunk-load errors form one group each**: in the browser, `Failed to fetch` and its variants in every
  browser, `AbortError` and `NetworkError` are one group per type, and failed code-split chunks and dynamic imports
  are one group. Their cause is the network or a deploy, not a line of code.
- **Without a usable stack**, the type and the message decide. Numbers, ids, e-mail addresses, URLs, dates and quoted
  values in the message are replaced by placeholders first, so `Order 4711 not found` and `Order 4712 not found` are
  one group. Quoted names that look like code stay: in `Cannot read properties of undefined (reading 'id')` the
  property name is the bug. The coarse minified rule uses the message the same way.

These rules (grouping version 2) read stacks from browsers, Node.js, Deno, Go, Python, PHP, Java (Android apps
included) and .NET frame by frame. Other app stacks (Flutter/Dart, Apple, Kotlin/Native, C++, Rust) keep the app
grouping from [apps](mobile-apps.md): the type and the first five stack lines without numbers. Each event stores the
version that grouped it and stored events are never regrouped, so a later change of the rules does not rewrite past
groups. Grouping cannot be set from the client.

## Releases and environments

`release` and `env` are optional fields on every event; adnek keeps them on errors only. Set them in the snippet
(`data-release`, `data-env`), in `init()` of the npm package, or in your backend integration (from your build's
commit hash, e.g. `GIT_SHA`). Apps use their app version as the release when none is sent.

- The Errors report filters by release and environment, so staging noise stays out of production figures.
- A group shows the first and the last release it was seen in, and its detail page the releases it occurred in.
- Marking a group **resolved in release X** lets adnek tell a real regression (the error in a later release) from
  stragglers that still run the old code.
- One stack trace is kept per group and release (the latest wins).

## The Errors report

**Errors** sits under Behavior, after Performance, once the feature is on.

- **Key figures:** Exceptions, Unhandled, Error-free visits and Visitors with errors.
- **Groups:** type and message, source (Browser or Server), events, affected visitors, first seen, last release and
  state. Filter by source, state (all but ignored by default), release and environment. Groups first seen within the
  last 7 days are marked *New*.
- **Group detail:** the figures and a chart for the group, its releases, top pages and browsers, the latest stack
  trace with its release, first and last seen, the state, and **Copy as Markdown** for a ticket.

Apps show the same report under App › Crashes, labelled *Crashes* and *Crash-free*.

The data is in the catalog for queries, dashboards and the Explorer: the metrics `exceptions`, `crashes` (*Unhandled*
on websites), `crash_free_visits` (*Error-free visits* on websites), `crash_free_visitors` and `exception_visitors`
(*Visitors with errors*), and the event-level dimensions `exception_type`, `exception_fingerprint` (the group),
`exception_source` (`browser`, `server`, `app`), `exception_release`, `exception_env` and `exception_route`.

### States

Each group has a state, so the list works as a to-do list:

| State | Meaning |
|---|---|
| Open | The default. |
| Resolved | You fixed it, optionally "in release X". |
| Regressed | Set by adnek when a resolved group occurs again in release X, in a release first seen after the resolution, or without a release; at all when no release was given. Errors of older releases (clients not updated yet) leave it resolved. It can alert. |
| Ignored | Forever, until a date, or until n more events. Ignored groups still count in the figures but leave the default list and never alert. |

Changing a state needs the permission `annotations:write` on the website, which comes with `config:write`.

## Alerts, webhooks, API and MCP

**Alerts** (Settings › Alerts, [alert conditions](../alerts-and-webhooks.md#alert-conditions)):

- **New errors** (`condition: new_error_group`): one message for every complete period of the rule with new or
  regressed error groups, listing up to 10 (type, message, events) and how many more. A group is new when it was
  first seen in the period or comes back after 14 or more days without an exception; a resolved group counts when it
  regressed in the period. Ignored groups never alert; quiet periods send nothing.
- **Error spike**: a preset of *A number looks unusual* (`unusual`) on the metric `exceptions`, optionally filtered by
  group or source.

**Webhooks** (Settings › Webhooks, [event webhooks](../alerts-and-webhooks.md#event-webhooks-goals-orders-refunds-and-errors)): the
kind `error_group` posts `error_group.new` when a group is new (first seen, or back after 14 silent days) and
`error_group.regressed` when a resolved group regresses, to Slack, Microsoft Teams or a signed webhook. adnek checks
every 5 minutes over the last hour and posts at most 20 new groups per website and check (the rest follow in the next
checks); ignored groups never post. `ADNEK_WEBHOOK_MAX_PER_HOUR` applies as to other event webhooks. The
payload's `error_group` carries `fingerprint`, `type`, `message`, `source`, `events`, `first_seen`, `first_release`,
`last_release` and `state`, next to the website and a link; no visitor data, no stack. Treat type, message and
releases as untrusted text.

**REST** (permission `stats:read` for reading):

| Operation | Endpoint |
|---|---|
| List groups | `GET /api/v1/sites/{id}/error-groups?from=&to=&source=&state=&release=&env=&filter=&segment_id=&limit=`: fingerprint, type, message, source, events, unhandled, visitors, first and last seen, first and last release, state. `filter` takes the report filters in segment syntax (`country==DE;page==%2Fcheckout`, as in the web UI's address), `segment_id` a saved segment: events and visitors then count only matching exceptions, and groups without one are left out |
| One group | `GET /api/v1/sites/{id}/exceptions/{fingerprint}`: the above plus the latest stack trace, environment, route and the state's details |
| Set the state | `PUT /api/v1/sites/{id}/error-groups/{fingerprint}/state` with `{"state": "resolved", "resolved_in_release": "2026.12.13"}` (`open`, `resolved` or `ignored`; `ignored_until`, `ignore_count`, `note`); needs `annotations:write` (part of `config:write`) |

**MCP:** `list_error_groups` (groups sorted by events, with first and last seen and source: "what broke since the
last deploy?"; `filters` and `segment_id` as in `query`), `get_exception` (one group with its stack trace) and `set_error_group_state` (a write tool, available
when the organization's MCP policy includes Configuration, [MCP](../mcp.md)). Error
types, messages, stacks, routes and releases come from your visitors' browsers and are marked as untrusted text for
the AI client.

## Privacy

Error reports follow the same rules as pageviews: the website's consent mode, Do Not Track and Global Privacy
Control, IP and user agent exclusions, the bot filter and the retention period apply unchanged, and the raw IP
address never leaves the collector.

| Never stored | How |
|---|---|
| Request and response bodies, headers, cookies, form values | Not part of the event format; the integrations do not read them. |
| Query strings and fragments | Removed by the collector from the page URL of error events and from every URL inside the type, message, stack and route. |
| E-mail addresses, IP addresses, long numbers | Replaced in type, message, stack and route by `<email>`, `<ip>` and `<num>` ([scrubbing](mobile-apps.md#privacy)). |
| Local variables, breadcrumbs, DOM, console output, screenshots | Not collected. |

- **Consent.** In the browser an error report is an analytics event like a pageview. With
  `data-require-consent="true"` it waits for consent and is dropped when the visitor declines; in cookieless mode it
  goes out without an identifier. adnek does not treat error reports as exempt from your consent setup. Reports from
  your backend involve no access to the visitor's device; their link to a visit uses the same daily cookieless id.
- **Retention.** Error events are deleted with the website's other events. Stack traces are stored once per group
  and release, not per visitor, and are deleted with the retention period and with the website.
- **GDPR erasure** ([GDPR tools](../privacy-and-compliance.md#4-gdpr-tools-data-subject-requests)) deletes the
  person's error events, and the stored stack trace of a group when that person's error was the latest one.
- **Keep personal data out of error messages.** Scrubbing is pattern-based. Do not build messages like
  `` `No order for ${user.email}` `` or `Invalid IBAN DE89…`; use ids that mean nothing outside your system, or none.

**Privacy notice.** Name error tracking in your privacy notice, for example:

> When a page of this website or one of our servers runs into a technical error, we record the type of error, its
> message, where in our code it occurred, the address of the page without its parameters, and the browser and device
> type, using our self-hosted analytics software. We use this only to find and fix faults. [Legal basis, retention
> period.]

This is not legal advice; check the wording and the legal basis with your data protection officer.

## Limits

| What | Limit |
|---|---|
| Exception type (`name`) | 1–200 characters |
| Message (`props.message`) | 256 characters, longer is cut |
| Stack (`stack`) | 16 KiB, longer is cut (the tracker also cuts to 50 frames) |
| `release` / `env` / `route` | 64 / 32 / 200 characters; a longer release or route is cut, an invalid env left out |
| Browser | 10 errors per page load, each distinct error once; 30 held before the extension loads |
| Per website or app | `ADNEK_EXCEPTION_RATE` / `ADNEK_EXCEPTION_BURST` errors per second (default 50, burst 500), counted separately for requests with an ingest token and for all others; more are dropped with the reason `exception_rate` in Settings › Tracking & snippets › Status ([abuse limits](../configuration.md#abuse-limits)) |
| Ingest token | `ADNEK_INGEST_RATE` / `ADNEK_INGEST_BURST` events per second per token (default 200, burst 2,000) ([server-side tracking](server-side.md#credentials)) |
| Request | 1–50 events, 64 KiB body |
| Stack traces kept | one per group and release |

Not yet: source maps. Minified code groups by the coarse rule above until they arrive.
