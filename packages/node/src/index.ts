// @adnek/node: sends server exceptions to adnek's ingest endpoint (POST /api/v1/ingest/events, secret token). Zero
// dependencies (fetch, Node 18+). Never throws into the app: events are batched (max 50) and sent in the background
// with a 2 s timeout, retried on 429/5xx and network errors, dropped on 400 (only the invalid ones) and 401.
import { randomUUID } from 'node:crypto'
import { createRequire } from 'node:module'
import { hostname } from 'node:os'

/** Prop values; each is sent as a string of at most 256 characters, at most 30 props per exception. */
export type Props = Record<string, string | number | boolean | null | undefined>

/** The parts of a request (node:http IncomingMessage, Express, Fastify's request.raw) that are read. */
export interface RequestLike {
  url?: string
  originalUrl?: string
  baseUrl?: string
  protocol?: string
  route?: { path?: unknown }
  ip?: string
  app?: { get?: (setting: string) => unknown }
  headers: Record<string, string | string[] | undefined>
  socket?: { remoteAddress?: string; encrypted?: boolean } | null
}

export interface Options {
  /** Base URL of your adnek instance, e.g. "https://analytics.example.com". */
  endpoint: string
  /** Secret ingest token (adks_…, permission ingest:write on the site). Keep it on the server. */
  token: string
  /** Numeric id of the website. */
  site: number
  /** Release of your code, at most 64 characters; default the ADNEK_RELEASE environment variable. */
  release?: string
  /** Environment, at most 32 characters a-z 0-9 _ -, e.g. "production"; default ADNEK_ENV. */
  env?: string
  /**
   * Behind your own reverse proxy: take the visitor's IP from X-Forwarded-For, the entry your proxy appended (the
   * rightmost; earlier entries come from the client and can be forged). A number is the count of proxies that append
   * to it, e.g. 2 for a CDN in front of a load balancer; true is 1. Express apps with 'trust proxy' set use req.ip
   * anyway. Default false.
   */
  trustProxy?: boolean | number
  /** URL of errors outside a request (jobs, startup); default http://<host name>/. */
  url?: string
  /** Milliseconds a captured error may wait for others to share its request; default 1000. */
  flushInterval?: number
}

export interface CaptureOptions {
  /** The request that failed: its URL (without query), the visitor's IP and User-Agent, to join their visit. */
  req?: RequestLike
  /** false for an error your code did not handle (shown as unhandled); default true. */
  handled?: boolean
  /** Route template such as "/users/:id" (at most 200 characters); Express routes are read from req. */
  route?: string
  /** Context such as the HTTP status, sent like event props (never personal data). */
  props?: Props
}

export interface Adnek {
  /** Queues an exception event; never throws. */
  captureException(error: unknown, options?: CaptureOptions): void
  /** Sends what is queued; resolves when done or given up (never rejects). Call it before a planned exit. */
  flush(): Promise<void>
  /** Express error middleware: app.use(adnek.expressErrorHandler) after your routes; reports status >= 500. */
  expressErrorHandler(
    err: unknown,
    req: RequestLike,
    res: unknown,
    next: (err?: unknown) => void,
  ): void
  /** Fastify hook: app.addHook('onError', adnek.fastifyOnError); reports status >= 500. */
  fastifyOnError(
    request: { raw: RequestLike; routeOptions?: { url?: string } },
    reply: unknown,
    error: unknown,
  ): Promise<void>
  /**
   * Reports uncaught exceptions and unhandled rejections. Without other listeners for them, the process then prints
   * the error and exits with code 1, as Node does by default, once the event is sent (or failed). Returns a function
   * that removes the listeners.
   */
  captureUncaught(): () => void
}

type Err = { name?: unknown; message?: unknown; stack?: unknown; cause?: unknown; errors?: unknown }
type Event = Record<string, unknown>

// Sent as sdk with every event (node/<version>, from package.json one level above src/ and dist/); left out when a
// bundler moved the code away from it.
const SDK = (() => {
  try {
    return `node/${createRequire(import.meta.url)('../package.json').version}`
  } catch {
    return undefined
  }
})()

const PROP_KEY = /^[\w.-]{1,64}$/

const isError = (x: unknown): x is Err =>
  x instanceof Error ||
  /(Error|Exception)\]$/.test(Object.prototype.toString.call(x)) ||
  (typeof (x as Err)?.message === 'string' && typeof (x as Err)?.stack === 'string')

const nameOf = (e: Err) =>
  String(e.name || (e as { constructor?: { name?: string } }).constructor?.name || 'Error').slice(
    0,
    200,
  )

// The stack (50 lines), then each cause and AggregateError child (max 10) as "Caused by: <name>: <message>" and its
// stack, 5 levels deep; seen breaks cycles.
const trace = (e: Err, seen: WeakSet<object>, d = 0): string => {
  seen.add(e)
  let s = `${e.stack || ''}`.split('\n', 50).join('\n')
  for (const c of [e.cause, ...(Array.isArray(e.errors) ? e.errors.slice(0, 10) : [])])
    if (d < 5 && isError(c) && !seen.has(c))
      s += `\nCaused by: ${nameOf(c)}: ${c.message}\n${trace(c, seen, d + 1)}`
  return s
}

// The props the collector accepts (max 30, valid key, string value of at most 256 characters).
const clean = (p: Props) => {
  const out: Record<string, string> = {}
  for (const [k, v] of Object.entries(p))
    if (Object.keys(out).length < 30 && PROP_KEY.test(k) && v != null)
      out[k] = String(v).slice(0, 256)
  return out
}

const header = (req: RequestLike, name: string) => {
  const v = req.headers[name]
  return Array.isArray(v) ? v[0] : v
}

const statusOf = (err: unknown) => {
  const e = err as { status?: unknown; statusCode?: unknown } | null
  const s = Number(e?.status ?? e?.statusCode)
  return s >= 400 && s < 600 ? s : 500
}

// Unref'd: a retry wait never keeps the process alive.
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms).unref())

export function createAdnek(o: Options): Adnek {
  const api = new URL('api/v1/ingest/events', o.endpoint.replace(/\/?$/, '/')).href
  const release = o.release ?? process.env.ADNEK_RELEASE
  const env = (o.env ?? process.env.ADNEK_ENV)?.toLowerCase()
  const fallbackUrl = o.url ?? `http://${hostname().toLowerCase()}/`
  const interval = o.flushInterval ?? 1000
  const hops = Number(o.trustProxy ?? 0)
  const queue: Event[] = []
  let timer: ReturnType<typeof setTimeout> | undefined
  let warned = false

  // Sends batch, retrying 429, 5xx, network errors and timeouts up to `retries` times (Retry-After, else 1, 2, 4 s).
  const post = async (batch: Event[], retries: number): Promise<void> => {
    for (let attempt = 0; batch.length; attempt++) {
      let wait = -1
      try {
        const r = await fetch(api, {
          method: 'POST',
          headers: { Authorization: `Bearer ${o.token}`, 'Content-Type': 'application/json' },
          body: JSON.stringify(batch),
          signal: AbortSignal.timeout(2000),
        })
        const text = await r.text()
        if (r.status === 400) {
          // The whole batch was rejected; drop the invalid events and send the rest.
          let invalid: { index?: number }[] = []
          try {
            invalid = JSON.parse(text).invalid ?? []
          } catch {}
          const bad = new Set(invalid.map((i) => i.index))
          const rest = batch.filter((_, i) => !bad.has(i))
          if (rest.length === batch.length) return // no usable list: drop the batch
          batch = rest
          attempt--
          continue
        }
        if (r.status === 413 && batch.length > 1) {
          const half = batch.length >> 1
          await Promise.all([post(batch.slice(0, half), retries), post(batch.slice(half), retries)])
          return
        }
        if (r.status !== 429 && r.status < 500) {
          if (r.status === 401 && !warned) {
            warned = true
            console.warn('adnek: the ingest token was rejected (401); exceptions are not sent')
          }
          return
        }
        const ra = r.headers.get('retry-after')
        if (ra && Number.isFinite(+ra)) wait = Math.min(+ra * 1000, 60_000)
      } catch {
        // network error or timeout: retried
      }
      if (attempt >= retries) return
      await sleep(wait >= 0 ? wait : 1000 * 2 ** attempt)
    }
  }

  const send = async (retries: number) => {
    clearTimeout(timer)
    timer = undefined
    const all: Promise<void>[] = []
    while (queue.length) all.push(post(queue.splice(0, 50), retries))
    await Promise.all(all)
  }
  const flush = () => send(3)

  const captureException = (error: unknown, c: CaptureOptions = {}) => {
    try {
      const e = isError(error) ? error : undefined
      const req = c.req
      let url = fallbackUrl
      let ip: string | undefined
      let ua: string | undefined
      let route = c.route
      if (req) {
        const host = header(req, 'host')
        const path = (req.originalUrl ?? req.url ?? '/').split(/[?#]/)[0]
        const proto = req.protocol ?? (req.socket?.encrypted ? 'https' : 'http')
        if (host) url = `${proto}://${host}${path}`
        // The entry the trusted proxy appended, counted from the right (the leftmost with fewer entries).
        const list = hops
          ? (header(req, 'x-forwarded-for')?.split(',') ?? []).map((s) => s.trim()).filter(Boolean)
          : []
        const fwd = req.app?.get?.('trust proxy')
          ? req.ip // Express already walked X-Forwarded-For by its own setting
          : list[Math.max(0, list.length - hops)]
        ip = (fwd || req.socket?.remoteAddress || '').replace(/^::ffff:/, '') || undefined
        ua = header(req, 'user-agent')
        if (!route && typeof req.route?.path === 'string')
          route = (req.baseUrl ?? '') + req.route.path
      }
      if (queue.length >= 1000) return // the endpoint is down or slow: drop rather than grow
      queue.push({
        site: o.site,
        type: 'exception',
        name: e ? nameOf(e) : 'NonError',
        stack: e ? trace(e, new WeakSet()).slice(0, 16384) : undefined,
        props: clean({
          ...c.props,
          message: e
            ? String(e.message)
            : error && typeof error === 'object'
              ? `Object with keys: ${Object.keys(error).join(', ')}`
              : String(error),
          fatal: c.handled === false ? '1' : '0',
        }),
        url: url.slice(0, 2048),
        route: route?.slice(0, 200),
        release: release?.slice(0, 64),
        env: env?.slice(0, 32),
        ip,
        ua,
        // A visitor who asked not to be tracked (DNT or Global Privacy Control) is honoured as in the browser.
        dnt:
          req && (header(req, 'dnt') === '1' || header(req, 'sec-gpc') === '1') ? true : undefined,
        ts: Date.now(),
        eid: randomUUID(), // kept across retries: the server stores the event once
        sdk: SDK,
      })
      if (queue.length >= 50) void flush()
      else timer ??= setTimeout(flush, interval).unref()
    } catch {
      // never break the app
    }
  }

  // Unref'd timers do not keep the process alive; what is queued goes out when the event loop drains, in one attempt
  // (2 s timeout, no retry waits), so the exit is never held up for long.
  process.on('beforeExit', () => {
    if (queue.length) void send(0)
  })

  return {
    captureException,
    flush,
    expressErrorHandler(err, req, _res, next) {
      const status = statusOf(err)
      if (status >= 500) captureException(err, { req, handled: false, props: { status } })
      next(err)
    },
    async fastifyOnError(request, _reply, error) {
      const status = statusOf(error)
      if (status >= 500)
        captureException(error, {
          req: request.raw,
          handled: false,
          route: request.routeOptions?.url,
          props: { status },
        })
    },
    captureUncaught() {
      const fatal = (type: string) => (err: unknown) => {
        captureException(err, { handled: false })
        if (process.listenerCount(type) > 1) return // someone else decides
        void send(0).finally(() => {
          console.error(err)
          process.exit(1)
        })
      }
      const ex = fatal('uncaughtException')
      const rej = fatal('unhandledRejection')
      process.on('uncaughtException', ex)
      process.on('unhandledRejection', rej)
      return () => {
        process.off('uncaughtException', ex)
        process.off('unhandledRejection', rej)
      }
    },
  }
}
