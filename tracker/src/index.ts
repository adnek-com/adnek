// @adnek/tracker: the adnek browser tracker as an ES module with types (README.md). The same code as adnek.js and
// adnek-ext.js, adnek-hm.js and adnek-errors.js; init() takes the snippet's data- attributes as options. Use it instead of
// the snippet, not with it.

import { errors } from './errors'
import { content, crossDomain, debug, gcm, vitals } from './ext'
import { forms } from './forms'
import { heatmaps } from './hm'
import { media } from './media'
import { hmOn, init as start } from './tracker'

/** Prop values; each is sent as a string of at most 256 characters, at most 30 props per call. */
export type Props = Record<string, string | number | boolean | null | undefined>

/** The options of init(): the snippet's data- attributes (docs/tracking/README.md#the-snippet). */
export interface Options {
  /** Numeric id of the website (data-site). */
  site: number
  /** The event endpoint, e.g. "https://m.example.com/e" or "https://analytics.example.com/api/event" (data-api). */
  api: string
  /** Send nothing until consent(true) (data-require-consent). */
  requireConsent?: boolean
  /** Never read or store a visitor id, whatever the page calls (data-cookieless). */
  cookieless?: boolean
  /** Registrable domain whose subdomains share the consent id as a cookie (data-cookie-domain). */
  cookieDomain?: string
  /** The website's own domains: links to them and their subdomains are no outlinks (data-domains). */
  domains?: string[]
  /** Hosts whose links carry the consented visitor id (data-cross-domain). */
  crossDomain?: string[]
  /** Automatic pageviews on History API navigation; default true (data-spa). */
  spa?: boolean
  /** "ignore" or "ignore <key> …": query-only navigations are no pageview (data-spa-query). */
  spaQuery?: string
  /** Paths (* = any characters) from which nothing is sent (data-exclude). */
  exclude?: string[]
  /** Seconds until the first heartbeat, 0 = off (also no scroll depth); default 15 (data-heartbeat). */
  heartbeat?: number
  /** High-entropy client hints, with consent before the first pageview (data-hints). */
  hints?: boolean
  /** Automatic outlink and download tracking; default true (data-outlinks, data-downloads). */
  outlinks?: boolean
  downloads?: boolean
  /** Web Vitals and content tracking (data-vitals, data-content). */
  vitals?: boolean
  content?: boolean
  /** Percent of page loads that capture heatmap data, 1-100 (data-heatmaps); send it only with consent if the
   * website's privacy profile asks for it (data-heatmaps-consent). */
  heatmaps?: number
  heatmapsConsent?: boolean
  /** Form and media analytics (data-forms, data-media; docs/tracking/forms-and-media.md). */
  forms?: boolean
  media?: boolean
  /** 'gcm': consent follows Google Consent Mode v2's analytics_storage updates (data-consent-mode). */
  consentMode?: 'gcm'
  /** Log every request and the server's verdict to the console (data-debug). */
  debug?: boolean
  /** The first pageview is a not-found page (data-404). */
  notFound?: boolean
  /** Capture uncaught errors and unhandled rejections, and send captureException() calls (data-errors). */
  errors?: boolean
  /** Release of your code sent with exceptions, at most 64 characters, e.g. "2026.12.13+abc123" (data-release). */
  release?: string
  /** Environment sent with exceptions, at most 32 characters a-z 0-9 _ -, e.g. "production" (data-env). */
  env?: string
}

/** Options of captureException(). */
export interface CaptureOptions {
  /** false for an error your code did not handle (shown as unhandled); default true. */
  handled?: boolean
  /** Context such as the area of the app, sent like event props (never personal data). */
  props?: Props
}

export interface Item {
  sku?: string
  name?: string
  category?: string
  price?: number
  quantity?: number
}

export interface Order {
  id: string
  revenue: number
  subtotal?: number
  tax?: number
  shipping?: number
  discount?: number
  currency?: string
  items?: Item[]
}

type Command = ((...args: unknown[]) => void) & {
  q?: unknown[][]
  d?: unknown[][]
  l?: 1
  e?: unknown[]
  x?: (p: Record<string, unknown>) => void
}
const win = () =>
  typeof window === 'undefined' ? undefined : (window as unknown as { adnek?: Command })

// Calls before init() wait in the snippet's queue (adnek.q), which init() replays.
const cmd = (...args: unknown[]) => {
  const w = win()
  if (!w) return // server-side rendering
  if (!w.adnek) {
    const q: Command = (...a) => {
      q.q = q.q || []
      q.q.push(a)
    }
    w.adnek = q
  }
  w.adnek(...args)
}

/** Starts tracking: the first pageview, then SPA navigations. Call once, in the browser. */
export function init(o: Options): void {
  const w = win()
  if (!w) return
  const cfg: Record<string, string> = {}
  for (const [k, v] of Object.entries(o))
    if (v != null) cfg[k === 'notFound' ? '404' : k] = Array.isArray(v) ? v.join(' ') : String(v)
  try {
    start(cfg)
    if (o.vitals && 'PerformanceObserver' in window) vitals()
    if ('IntersectionObserver' in window) {
      if (o.content) content()
      if (o.forms) forms(cmd)
      if (o.media) media(cmd)
    }
    if (o.crossDomain?.length) crossDomain(o.crossDomain)
    if (o.consentMode === 'gcm') gcm()
    if (w.adnek?.e && w.adnek.x) errors(w.adnek.e, w.adnek.x, o.release, o.env)
    if (w.adnek?.d) debug(w.adnek.d)
    if (hmOn(cfg)) heatmaps(cfg)
  } catch {
    // never break the host page
  }
}

/** A custom event with an optional numeric value and props. */
export const event = (name: string, o?: { value?: number; props?: Props }) => cmd('event', name, o)
/** A manual pageview; url and title replace the page's (virtual pageviews, masked URLs). */
export const pageview = (o?: { url?: string; title?: string; props?: Props }) => cmd('pageview', o)
/** Props merged into every later request (its own props win; null clears one): for the visit (this page load, an
 * SPA's session) or the current page only (docs/tracking/README.md#sticky-properties-and-content-groups). */
export const set = (props: Props, o?: { scope?: 'visit' | 'page' }) => cmd('set', props, o)
/** A pageview of a not-found page (status 404). */
export const notFound = () => cmd('notfound')
/** The event goal:<id> that manual goals count, with an optional revenue. */
export const goal = (id: number, revenue?: number) => cmd('goal', id, revenue)
/** An internal search without a pageview of its own. */
export const search = (keyword: string, category?: string, count?: number) =>
  cmd('search', keyword, category, count)
/** Content tracking by hand: an impression or interaction of a content block. */
export const trackContent = (
  kind: 'impression' | 'interaction',
  name: string,
  piece?: string,
  target?: string,
) => cmd('content', kind, name, piece, target)
export const productView = (item: Item) => cmd('product_view', item)
export const cartUpdate = (cart: { items: Item[]; total?: number; currency?: string }) =>
  cmd('cart_update', cart)
export const order = (o: Order) => cmd('order', o)
/** Consent from your consent tool: true on every page load while it stands, false on refusal or withdrawal. */
export const consent = (granted: boolean) => cmd('consent', granted)
/** Hold events until consent(true), like requireConsent in init(). */
export const requireConsent = () => cmd('requireConsent')
/** Opt this browser out of (or back into) tracking, through the tracking host's opt-out cookie. */
export const optout = () => cmd('optout')
export const optin = () => cmd('optin')
/** A pseudonymous user id (never an e-mail address), sent only with consent; undefined clears it. */
export const setUserId = (id?: string | null) => cmd('setUserId', id)
/** A caught error, sent as an exception event; needs errors: true in init(). */
export const captureException = (error: unknown, o?: CaptureOptions) => cmd('exception', error, o)
/** The consented visitor id, or undefined (no consent, cookieless, or before init()). */
export function getVisitorId(): string | undefined {
  let vid: string | undefined
  if (win()?.adnek?.l)
    cmd('getVisitorId', (v: string | undefined) => {
      vid = v
    })
  return vid
}
