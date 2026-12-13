# Error tracking

adnek records the JavaScript errors your visitors hit in the browser and the errors your backend raises while
serving them. It groups them by cause and ties them to the visits, pages, browsers and releases it already knows
about. You see which errors are new, which ones came back after a fix, and which pages and conversions they touch.
Alerts, webhooks, the REST API and MCP cover them too.

It is deliberately small. adnek stores **the error type, its message, the stack trace and the page or request URL
without its query string**, and nothing around them: no request or response bodies, headers or cookies, no form
values, no local variables, no click or console breadcrumbs, no screenshots and no session replay. The visit's own
pageviews and events are the context, for people who may see visits.

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout.

## Turn it on

1. Turn on the feature **Errors** in Settings › Features of the website. It shows the Errors report and adds
   `data-errors="true"` to the snippet in Settings › Tracking & snippets. New websites with the *Web app* preset
   start with it on. <!-- verify: feature name "Errors" (constant `errors`), Settings › Features, snippet builder adds data-errors when the feature is on, saas preset on -->
2. Copy the snippet again, or add the attributes yourself:

   ```html
   <script defer src="https://analytics.example.com/adnek.js" data-site="1"
           data-errors="true" data-release="2026.12.13+3f9a1c2" data-env="production"></script>
   ```

| Attribute | Meaning |
|---|---|
| `data-errors` | `"true"`: capture uncaught errors and unhandled promise rejections, and accept `adnek('exception', …)`. It loads the tracking extension (`/adnek-ext.js`, or `<name>-ext.js` next to a renamed script) like `data-vitals` does. |
| `data-release` | Optional: the version of your code, up to 64 characters, e.g. a date, a version number or a commit hash. Set it from your build. |
| `data-env` | Optional: the environment, up to 32 characters of `a-z`, `0-9`, `_` and `-`, e.g. `production` or `staging`. |

The collector accepts exception events whether the feature is on or not, as for every feature: it decides what
the reports show, not what is stored. Without `data-errors` the tracker captures nothing.
<!-- verify: collector accepts exceptions with the feature off; adnek('exception') is ignored without data-errors (handled by adnek-ext.js) -->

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

<!-- verify: npm init options `errors`, `release`, `env`; export name `captureException` and its options (same as adnek('exception') third argument) -->

## What is captured

- **Uncaught errors** (`window` `error` events) and **unhandled promise rejections** are reported as *unhandled*
  (`props.fatal = "1"`). A rejection with something other than an `Error` becomes the type `UnhandledRejection` with
  the value as its message.
- **Errors you report yourself** ([below](#report-errors-yourself)) are *handled* unless you say otherwise.
- Each report carries the error's type (`TypeError`), its message (cut to 256 characters), its stack (cut to 16 KiB
  and 50 frames), the `cause` chain (up to 5 levels, appended as `Caused by: …`; up to 10 errors of an
  `AggregateError`), the page URL, and `release` and `env` when set. Values thrown that are no `Error` (a string, an
  object) become the type `NonError` without a stack.
- Failed loads of images, scripts and styles are no JavaScript errors and are not reported.

<!-- verify: tracker limits — 50 frames client side, 5 cause levels, 10 AggregateError children, NonError/UnhandledRejection type names -->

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

**Duplicates and caps.** An error with the same type, message and first stack line is sent once per page load, so an
error in a loop costs one event. At most **10 errors per page load** are sent; route changes in a single-page app do
not reset the count. Errors go through the same queue as pageviews, so consent applies to them unchanged
([privacy](#privacy)). <!-- verify: manual adnek('exception') calls count against the same dedupe and 10-per-page cap -->

Errors raised before `adnek.js` runs are not seen. Between `adnek.js` and its extension, errors are held and sent
once the extension has loaded. <!-- verify: early buffer in adnek.js covers errors between adnek.js and adnek-ext.js -->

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
| `props` | Custom properties, by the rules of [event properties](README.md#custom-events-values-and-properties). The keys adnek sets itself (`message`, `fatal`, `source`, `release`, `env`, `route`, `grouping`) are ignored. |

<!-- verify: reserved prop keys are dropped/overwritten (not rejected) for client-sent props -->

TypeScript: extend the `Window` declaration from the [tracking guide](README.md#react-vite-create-react-app-react-router)
with `(cmd: 'exception', error: unknown, opts?: { handled?: boolean; props?: Props }): void`.

## Frameworks

Every framework has one place where errors end up that it caught itself. Hook adnek in there. Errors the framework
does not catch still reach the browser's handler and are captured by `data-errors` without code.

The optional package **`@adnek/errors`** contains the same few lines for each framework
(`@adnek/errors/react`, `…/vue`, `…/svelte`, `…/angular`). The snippets below need no package.
<!-- verify: package name @adnek/errors, subpath entry names, published to npm -->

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

<!-- verify: AdnekErrorBoundary export and `fallback` prop -->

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
  const { captureException } = await import('@adnek/node')
  await captureException(error, {
    url: `https://example.com${request.path.split('?')[0]}`,
    route: context.routePath,
    ip: String(request.headers['x-forwarded-for'] ?? '').split(',')[0].trim(),
    ua: String(request.headers['user-agent'] ?? ''),
  })
}
```

<!-- verify: @adnek/node captureException option names url/route/ip/ua and that it is awaitable -->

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
[`@adnek/node`](#nodejs-express-fastify) (`url`: `event.url.origin + event.url.pathname`, `route`:
`event.route.id`, `ip`: `event.getClientAddress()`).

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
agent (`ip`, `ua`) and allows any `http(s)` URL as `url`, such as your API host.
<!-- verify: ingest token creation path in the UI (design mentions "Organization › Tokens") -->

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
| `route` | Optional: the route template (`/orders/{id}`, `/users/:id`), up to 200 characters. Accepted with a token only. |
| `release`, `env` | Optional, as in the browser. |
| `ip`, `ua` | The visitor's IP address and user agent, so the error joins the visit ([linking](#link-backend-errors-to-the-visit)). |

Custom props such as `status` (the HTTP status) follow the rules of
[event properties](README.md#custom-events-values-and-properties). adnek marks the error's source as *server*
itself, from the token. <!-- verify: route is token-only and silently dropped otherwise; props.status is a plain custom prop (not reserved) -->

Rules for every integration: send in the background with a timeout of about 2 seconds, never let reporting throw
into the request, batch up to 50 events, retry `429` and `5xx` with backoff, drop the batch on `400`. Full, tested
versions of the snippets below are in `packages/snippets/` of the adnek repository.
<!-- verify: packages/snippets/ exists with go/python/php files after merge -->

### Node.js (Express, Fastify)

`@adnek/node` has no dependencies and uses `fetch` (Node.js 18+):

```js
import { captureException, errorHandler, init } from '@adnek/node'

init({
  endpoint: 'https://analytics.example.com',
  site: 1,
  token: process.env.ADNEK_INGEST_TOKEN,
  release: process.env.GIT_SHA,
  env: 'production',
})

// Express: after your routes, before your own error handler
app.use(errorHandler())

// Fastify
fastify.addHook('onError', async (request, reply, error) => captureException(error, { request }))
```

It reports `uncaughtException` and `unhandledRejection` of the process as well, and takes the request's URL,
route, IP address and user agent from `request`. <!-- verify: @adnek/node API — init options (endpoint/site/token/release/env), errorHandler(), captureException(error, {request}), process hooks, published on npm -->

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
   ([user IDs](README.md#tracking-extensions)).

An error never starts a visit of its own. Without an open visit it is stored without one (a crawler hitting a broken
API, a nightly job): it counts in the error figures, affected visitors included (all errors of a backend that does
not forward the visitor's IP address and user agent count as one visitor per day), but adds no visit or visitor to
the traffic figures, and visit-based figures such as *error-free visits* count only errors linked to a visit. Errors
are passive: they do not change the bounce rate or the number of actions. <!-- verify: visitless exceptions (session_id 0) and exception in PassiveTypesSQL (mobile-apps.md already updated to match) -->

## How errors are grouped

adnek puts errors with the same cause into one group, so a bug that hit 3,000 visitors is one row:

- **Same error type at the same place in your code.** adnek reads the stack trace, keeps the frames from your own
  code (it skips frames from browser extensions, `node_modules`, the standard library, vendored packages and the
  runtime) and uses the file and function names of the first five of them.
- **Line numbers, columns and build hashes are ignored**, so a deploy does not split a group: `app.3f9a1c.js` and
  `app.8b2e07.js` count as the same file, and so do build ids in paths.
- **Minified code is grouped coarser.** When the top frame comes from minified code (one- or two-letter function
  names, a `.min.` file), adnek groups by the error type, its message and the file name, because minified names and
  positions change with every build. Two different bugs with the same message in the same bundle can then share a
  group.
- **Network and chunk-load errors form one group each**: `Failed to fetch` and its variants in every browser are one
  group per type, failed code-split chunks are one group. Their cause is the network or a deploy, not a line of code.
- **Without a usable stack**, the type and the message decide. Numbers, ids, e-mail addresses, URLs, dates and quoted
  values in the message are replaced by placeholders first, so `Order 4711 not found` and `Order 4712 not found` are
  one group. Quoted names that look like code stay: in `Cannot read properties of undefined (reading 'id')` the
  property name is the bug.

Stacks from browsers, Node.js, Deno, Go, Python, PHP, Java and .NET are read frame by frame. The rules carry a
version: a later improvement applies to new errors only, so existing groups never split after an upgrade. Grouping
cannot be set from the client. <!-- verify: grouping version "2" wording; JVM/.NET parsers shipped in the first build -->

## Releases and environments

`release` and `env` are optional fields on every event; adnek keeps them on errors only. Set them in the snippet
(`data-release`, `data-env`), in `init()` of the npm package, or in your backend integration (from your build's
commit hash, e.g. `GIT_SHA`). Apps use their app version as the release when none is sent.

- The Errors report filters by release and environment, so staging noise stays out of production figures.
- A group shows the first and the last release it was seen in: "new in 2026.12.13", "still in the latest release".
- Marking a group **resolved in release X** lets adnek tell a real regression (the error in a later release) from
  stragglers that still run the old code.
- One stack trace is kept per group and release (the latest wins).

## The Errors report

**Errors** sits next to Performance in the navigation once the feature is on. <!-- verify: navigation placement (Behavior › Errors?) and labels -->

- **Key figures:** errors, unhandled errors, error-free visits and affected visitors.
- **Groups:** type and message, source (Browser or Server), events, affected visitors, first seen, last release and
  a trend line. Filter by source, release, environment, browser and page. Groups first seen within the last 7 days
  are marked *New*.
- **Group detail:** the figures and a chart for the group, its top pages and browsers, the latest stack trace with
  its release, first and last seen, the releases it occurred in, and **Copy as Markdown** for a ticket.

Apps show the same report under App › Crashes, labelled *Crashes* and *Crash-free*.

The data is in the catalog for queries, dashboards and the Explorer: the metrics `exceptions`, `crashes` (unhandled
errors on websites) and `crash_free_visits` / `crash_free_visitors` (error-free on websites), and the event-level
dimensions `exception_type`, `exception_fingerprint` (the group), `exception_source` (`browser`, `server`, `app`),
`exception_release`, `exception_env` and `exception_route`.

### States

Each group has a state, so the list works as a to-do list:

| State | Meaning |
|---|---|
| Open | The default. |
| Resolved | You fixed it, optionally "in release X". |
| Regressed | Set by adnek when a resolved group occurs again: in a release after X, or at all when no release was given. It can alert. |
| Ignored | Forever, until a date, or until n more events. Ignored groups still count in the figures but leave the default list and never alert. |

Changing a state needs the permission `config:write` on the website.

## Alerts, webhooks, API and MCP

**Alerts** (Settings › Site › Alerts, [alert conditions](../api-and-mcp.md#alert-conditions)):

- **New error group** (`condition: new_error_group`): one message per error group first seen in the last hour,
  several new groups in one message (up to 10 listed, "+ n more"). A group that was silent for 14 days and comes
  back counts as new. <!-- verify: check interval (hourly), 14-day silence rule, batching -->
- **Error spike**: a preset of *A number looks unusual* (`unusual`) on the metric `exceptions`, optionally filtered by
  group or source.

**Webhooks** (Settings › Site › Webhooks, [event webhooks](../api-and-mcp.md#event-webhooks-goal-reached-and-orders)): the
kind `error_group` posts when a new group appears and when a group regresses, to Slack, Microsoft Teams or a signed
webhook. The payload carries the website, the group, its type and message, the first release and a link; no
visitor data, no stack. Treat the message as untrusted text. <!-- verify: webhook event type names (e.g. error_group.new / error_group.regressed) and payload field names -->

**REST** (permission `stats:read` for reading):

| Operation | Endpoint |
|---|---|
| List groups | `GET /api/v1/sites/{id}/error-groups?from=&to=&source=&state=&release=&env=&filter=&segment_id=&limit=`: fingerprint, type, message, source, events, unhandled, visitors, first and last seen, first and last release, state. `filter` takes the report filters in segment syntax (`country==DE;page==%2Fcheckout`, as in the web UI's address), `segment_id` a saved segment: events and visitors then count only matching exceptions, and groups without one are left out |
| One group | `GET /api/v1/sites/{id}/exceptions/{fingerprint}`: the above plus the latest stack trace, environment, route and the state's details |
| Set the state | `PUT /api/v1/sites/{id}/error-groups/{fingerprint}/state` with `{"state": "resolved", "resolved_in_release": "2026.12.13"}` (`open`, `resolved` or `ignored`; `ignored_until`, `ignore_count`); needs `config:write` |

**MCP:** `list_error_groups` (groups sorted by events, with first and last seen and source: "what broke since the
last deploy?"; `filters` and `segment_id` as in `query`), `get_exception` (one group with its stack trace) and `set_error_group_state` (a write tool, available
when MCP write tools are allowed, [MCP](../api-and-mcp.md#mcp-connect-claude-chatgpt-and-other-ai-clients)). Error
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
| `release` / `env` / `route` | 64 / 32 / 200 characters |
| Browser | 10 errors per page load, each distinct error once |
| Per website | `ADNEK_EXCEPTION_RATE` errors per second (default 50, burst 500); more are dropped with the reason `exception_rate` in Settings › Tracking & snippets › Status ([abuse limits](../configuration.md#abuse-limits)) |
| Ingest token | `ADNEK_INGEST_RATE` / `ADNEK_INGEST_BURST` events per second per token (default 200, burst 2,000) ([server-side tracking](server-side.md#credentials)) |
| Request | 1–50 events, 64 KiB body |
| Stack traces kept | one per group and release |

<!-- verify: ADNEK_EXCEPTION_RATE default 50/s and the burst variable name (ADNEK_EXCEPTION_BURST?) default 500; ADNEK_INGEST_RATE/_BURST defaults 200/2000; both documented in configuration.md -->

Not yet: source maps. Minified code groups by the coarse rule above until they arrive.
