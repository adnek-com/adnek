// adnek tracker extension (adnek-ext.js): Web Vitals, content tracking, cross-domain links and error capture.
// adnek.js loads it only for data-vitals, data-content, data-cross-domain, data-errors or debug mode, so sites
// without them never pay for its bytes. It talks to the tracker through the command API (and the error buffer).

import { xdHost } from './tracker'

type adnek = (...args: unknown[]) => void
const cmd: adnek = (...a) => (window as unknown as { adnek?: adnek }).adnek?.(...a)
const page = () => location.href.split('#')[0]

// Web Vitals from PerformanceObserver; the tracker sends the latest values once, when the page is first hidden.
// ponytail: INP is the slowest interaction (web.dev's p98 differs only on pages with 50+ interactions) and LCP/FCP
// of prerendered pages count from navigation start, not activation.
export function vitals(): void {
  const v = (k: string, n: number) => cmd('vitals', { [k]: Math.round(n * 1000) / 1000 })
  const obs = (
    type: string,
    fn: (e: PerformanceEntry & Record<string, number>) => void,
    o = {},
  ) => {
    try {
      new PerformanceObserver((l) => {
        for (const e of l.getEntries()) fn(e as PerformanceEntry & Record<string, number>)
      }).observe({ type, buffered: true, ...o })
    } catch {
      // entry type not supported by this browser
    }
  }
  const nav = performance.getEntriesByType('navigation')[0] as
    | PerformanceNavigationTiming
    | undefined
  if (nav) v('ttfb', Math.max(0, nav.responseStart))
  obs('paint', (e) => e.name === 'first-contentful-paint' && v('fcp', e.startTime))
  obs('largest-contentful-paint', (e) => v('lcp', e.startTime))
  // CLS: the largest session window of shifts (gaps < 1 s, window < 5 s) without recent input.
  let cls = 0
  let sum = 0
  let first = 0
  let prev = 0
  obs('layout-shift', (e) => {
    if (e.hadRecentInput) return
    if (sum && e.startTime - prev < 1000 && e.startTime - first < 5000) sum += e.value
    else {
      sum = e.value
      first = e.startTime
    }
    prev = e.startTime
    if (sum > cls) {
      cls = sum
      v('cls', cls)
    }
  })
  let inp = 0
  obs(
    'event',
    (e) => {
      if (e.interactionId && e.duration > inp) {
        inp = e.duration
        v('inp', inp)
      }
    },
    { durationThreshold: 40 },
  )
}

const SEL = '[data-adnek-content]'

// The name, piece and target of a content block: data-adnek-content(-piece|-target), else the first image's
// src and the block's link.
export function contentInfo(el: Element): string[] {
  const a = (k: string) => el.getAttribute(`data-adnek-content${k}`)
  const link = (el.closest('a[href]') || el.querySelector('a[href]')) as HTMLAnchorElement | null
  return [
    a('') || '',
    a('-piece') || el.querySelector('img')?.src || '',
    a('-target') || link?.href || '',
  ].map((s) => s.slice(0, 256))
}

// Content tracking: an impression when at least half of a block is visible (once per block and page), an
// interaction on a click inside it.
export function content(): void {
  const seen = new WeakMap<Element, string>()
  const io = new IntersectionObserver(
    (es) => {
      for (const e of es) {
        if (e.isIntersecting && seen.get(e.target) !== page()) {
          seen.set(e.target, page())
          cmd('content', 'impression', ...contentInfo(e.target))
        }
      }
    },
    { threshold: 0.5 },
  )
  let pending = false
  const scan = () => {
    pending = false
    for (const el of document.querySelectorAll(SEL)) io.observe(el)
  }
  scan()
  // Blocks added later (SPA views, lazy sections): rescan at most twice a second.
  new MutationObserver(() => {
    if (!pending) pending = !!setTimeout(scan, 500)
  }).observe(document.documentElement, { childList: true, subtree: true })
  document.addEventListener(
    'click',
    (e) => {
      const el = (e.target as Element | null)?.closest?.(SEL)
      if (el) cmd('content', 'interaction', ...contentInfo(el))
    },
    { capture: true, passive: true },
  )
}

// Cross-domain linking (§6): a click on a link to another of the site's domains adds the consented visitor id and
// the time (adnek_xd=<id>.<unix seconds, base 36>); the tracker there adopts it if it is under 2 minutes old.
// Without consent (cookieless) nothing is added: the cookieless id is per site, so the visit continues anyway.
export function crossDomain(hosts: string[]): void {
  const decorate = (e: MouseEvent) => {
    const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null
    if (!a || !xdHost(a, hosts)) return
    // The tracker's consent id (set only by adnek('consent', true) on this page): the extension reads no storage.
    let vid: string | undefined
    cmd('getVisitorId', (v: string | undefined) => {
      vid = v
    })
    const u = new URL(a.href)
    u.searchParams.delete('adnek_xd')
    if (vid) u.searchParams.set('adnek_xd', `${vid}.${Math.floor(Date.now() / 1e3).toString(36)}`)
    a.href = u.href
  }
  document.addEventListener('click', decorate, { capture: true, passive: true })
  document.addEventListener('auxclick', decorate, { capture: true, passive: true })
}

// Debug mode (docs/tracking/README.md#troubleshooting): adnek.js leaves each request in adnek.d; it is sent here with
// adnek_debug=1, and the collector's answer (X-Adnek-Drop: why it dropped the event, else accepted) goes to the console.
export function debug(q: unknown[][]): void {
  const send = ([api, body, type]: unknown[]) =>
    fetch(`${api}?adnek_debug=1`, {
      method: 'POST',
      body: body as string,
      keepalive: true,
      credentials: 'include',
      headers: { 'Content-Type': 'text/plain' },
    }).then(
      (r) =>
        console.info(
          'adnek:',
          type,
          r.headers.get('X-Adnek-Drop') || (r.ok ? 'accepted' : r.status),
        ),
      (e) => console.info('adnek:', type, e),
    )
  for (const a of q.splice(0)) send(a)
  q.push = (...a) => {
    for (const x of a) send(x)
    return 0
  }
}

type Err = { name?: unknown; message?: unknown; stack?: unknown; cause?: unknown; errors?: unknown }

// Errors that are not the site's: browser extensions (a frame anywhere), ResizeObserver loop notices, wallet and ad
// script redefinitions, autofill and Android WebView bridges.
// (-extension: covers chrome-, moz-, safari- and safari-web-extension://, masked-url: Safari's webkit-masked-url:.)
const NOISE =
  /-extension:|masked-url:|ResizeObserver loop|property:? '?(googletag|ethereum|solana)|Extension context inv|_AutofillCallback|Java object is gone/

// An error of any realm (instanceof fails across iframes): its tag, or a string message and stack.
export const isError = (x: unknown): x is Err =>
  /(Error|Exception)\]$/.test({}.toString.call(x)) ||
  (typeof (x as Err)?.message === 'string' && typeof (x as Err)?.stack === 'string')

const nameOf = (e: Err) => String(e.name || e.constructor?.name || 'Error').slice(0, 200)

// The stack of e (50 lines), then its cause and AggregateError children (max 10), each as "Caused by: <name>:
// <message>" and its own stack, 5 levels deep; seen breaks cycles.
const trace = (e: Err, seen: WeakSet<object>, d = 0): string => {
  seen.add(e)
  let s = `${e.stack || ''}`.split('\n', 50).join('\n')
  for (const c of [e.cause, ...(Array.isArray(e.errors) ? e.errors.slice(0, 10) : [])])
    if (d < 5 && isError(c) && !seen.has(c))
      s += `\nCaused by: ${nameOf(c)}: ${c.message}\n${trace(c, seen, d + 1)}`
  return s
}

// Error capture (data-errors): takes over the tracker's buffer q of uncaught error and unhandledrejection events and
// adnek('exception', error, {handled, props}) calls ([error, opts]), then gets each new one through q.push. send is
// the tracker's exception sender (it cleans the props; consent hold, debug mode and beacon like every event). An
// uncaught error is fatal ("unhandled"), a manual one only with handled: false. Noise is dropped; one event per name,
// message and first frame, at most 10 per page load (SPA navigations do not reset it).
export function errors(
  q: unknown[],
  send: (p: Record<string, unknown>) => void,
  release?: string,
  env?: string,
): void {
  const sent = new Set<string>()
  // ponytail: release (max 64) and env (max 32, a-z 0-9 _ -) are sent as given, env lower-cased; the collector checks.
  env = env?.toLowerCase()
  const take = (x: unknown) => {
    try {
      const m = Array.isArray(x)
      const ev = x as ErrorEvent & PromiseRejectionEvent
      const er = !m && ev.type === 'error'
      // An error event without an error: "Script error." of a cross-origin script loaded without
      // crossorigin="anonymous" (nothing to group), or not an ErrorEvent (resource load errors do not reach the
      // tracker's window listener anyway).
      if (er && ev.error == null) return
      const [e, o = {}] = (m ? x : [er ? ev.error : ev.reason]) as [
        unknown,
        { handled?: unknown; props?: object }?,
      ]
      const err = isError(e) ? e : 0
      const name = err ? nameOf(err) : m || er ? 'NonError' : 'UnhandledRejection'
      // A thrown non-error: its text, or the keys of an object (never its values); no stack (it would be ours).
      const message = err
        ? String(err.message)
        : e && typeof e === 'object'
          ? `Object with keys: ${Object.keys(e).join(', ')}`
          : String(e)
      const stack = err ? trace(err, new WeakSet()).slice(0, 16384) : ''
      if (NOISE.test(message + stack)) return
      const sig = name + message + stack.match(/.*:\d+:\d+/) // the first frame
      if (sent.has(sig) || sent.size > 9) return
      sent.add(sig)
      send({
        name,
        stack: stack || undefined,
        release,
        env,
        props: { ...o.props, message, fatal: m && o.handled !== false ? '0' : '1' },
      })
    } catch {
      // never break the host page (hostile getters)
    }
  }
  const early = q.splice(0)
  q.push = (...a) => {
    for (const x of a) take(x)
    return 0
  }
  q.push(...early)
}

export function initExt(): void {
  const data =
    (document.querySelector('script[data-site]') as HTMLScriptElement | null)?.dataset || {}
  if (data.vitals === 'true' && 'PerformanceObserver' in window) vitals()
  if (data.content === 'true' && 'IntersectionObserver' in window) content()
  if (data.crossDomain) crossDomain(data.crossDomain.split(/[\s,]+/))
  const w = (
    window as unknown as {
      adnek?: { d?: unknown[][]; e?: unknown[]; x?: (p: Record<string, unknown>) => void }
    }
  ).adnek
  if (w?.e) errors(w.e, w.x as () => void, data.release, data.env) // the tracker sets e and x together
  if (w?.d) debug(w.d)
}
