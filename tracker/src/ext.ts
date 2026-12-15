// adnek tracker extension (adnek-ext.js): Web Vitals, content tracking, form and media analytics, consent mode.
// adnek.js loads it only for data-vitals, data-content, data-forms, data-media, data-cross-domain, data-consent-mode or
// debug mode, so sites without them never pay for its bytes. It talks to the tracker through the public command API
// only.

import { forms } from './forms'
import { media } from './media'
import { trackerTag, xdHost } from './tracker'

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

// Google Consent Mode v2 (data-consent-mode="gcm", docs/tracking/consent-managers.md): consent follows
// analytics_storage of every gtag('consent', 'update', …) in the dataLayer, the ones before this script loaded and the
// later ones. 'default' is no decision (and may depend on the visitor's region), so it changes nothing. push is
// wrapped, not replaced, so a tag manager that wraps it too keeps working, whichever loads first.
export function gcm(): void {
  const w = window as unknown as { dataLayer?: unknown[] }
  w.dataLayer ||= []
  const dl = w.dataLayer
  const seen = (c: unknown) => {
    const a = c as { 0?: unknown; 1?: unknown; 2?: { analytics_storage?: unknown } } | null
    const s = a?.[0] === 'consent' && a[1] === 'update' && a[2]?.analytics_storage
    if (s === 'granted' || s === 'denied') cmd('consent', s === 'granted')
  }
  dl.forEach(seen)
  const push = dl.push
  dl.push = (...a) => {
    a.forEach(seen)
    return push.apply(dl, a)
  }
}

export function initExt(): void {
  const data = trackerTag('ext')?.dataset || {}
  if (data.vitals === 'true' && 'PerformanceObserver' in window) vitals()
  if ('IntersectionObserver' in window) {
    if (data.content === 'true') content()
    if (data.forms === 'true') forms(cmd)
    if (data.media === 'true') media(cmd)
  }
  if (data.crossDomain) crossDomain(data.crossDomain.split(/[\s,]+/))
  if (data.consentMode === 'gcm') gcm()
  const d = (window as unknown as { adnek?: { d?: unknown[][] } }).adnek?.d
  if (d) debug(d)
}
