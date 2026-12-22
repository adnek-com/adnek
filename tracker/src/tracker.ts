// adnek browser tracker. Wire format: see internal/collector (POST /api/event).
// Never throws into the host page; the only global is window.adnek.

type Opts = { value?: unknown; props?: unknown }
type Payload = { type: string; [field: string]: unknown }
type Rec = Record<string, unknown>
// The tracker and its version, e.g. web/1.4.0 (scripts/build.mjs and vitest.config.ts define it).
declare const __ADNEK_SDK__: string
type Command = ((...args: unknown[]) => void) & {
  q?: ArrayLike<unknown>[]
  l?: 1
  d?: unknown[][]
  e?: unknown[] | 0
  x?: (p: Rec) => void
}

const DOWNLOAD =
  /\.(7z|apk|avi|bz2|csv|deb|dmg|docx?|epub|exe|gz|iso|mkv|mov|mp3|mp4|msi|odp|ods|odt|pdf|pkg|pptx?|rar|rpm|tar|tgz|wav|xlsx?|xz|zip)$/i
const PROP_KEY = /^[\w.-]{1,64}$/

// Reports whether a host name is one of hosts or a subdomain of one.
const inHosts = (h: string, hosts: string[]) => hosts.some((d) => h === d || h.endsWith(`.${d}`))

// Returns the auto-tracked link type for a click on <a>, or undefined. Links to the site's own domains
// (data-domains, subdomains included) are no outlinks.
export function linkType(
  a: HTMLAnchorElement,
  own: string[] = [],
): 'outlink' | 'download' | undefined {
  const u = new URL(a.href)
  if (!/^https?:$/.test(u.protocol)) return
  if (a.hasAttribute('download') || DOWNLOAD.test(u.pathname)) return 'download'
  if (u.host !== location.host && !inHosts(u.hostname, own)) return 'outlink'
}

// Reports whether a link leads to another of the hosts (or their subdomains) of a cross-domain site.
export const xdHost = (a: HTMLAnchorElement, hosts: string[]) =>
  a.host !== location.host && inHosts(a.hostname, hosts)

// Keeps only what the collector accepts (max 30 keys, valid key, string value <= 256 chars),
// so one bad prop cannot get the whole event rejected.
export function cleanProps(p: unknown): Record<string, string> | undefined {
  if (!p || typeof p !== 'object') return
  const out: Record<string, string> = {}
  let n = 0
  for (const [k, v] of Object.entries(p)) {
    if (n < 30 && PROP_KEY.test(k) && v != null) {
      out[k] = String(v).slice(0, 256)
      n++
    }
  }
  return n ? out : undefined
}

// Ecommerce values: finite numbers only, strings cut to the collector's limits; the collector checks the rest
// (ranges, integer quantities, the site currency) and rejects an event with a bad value.
const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)
const str = (v: unknown, n: number) => (v == null || v === '' ? undefined : String(v).slice(0, n))

export function item(o: unknown) {
  const i = (o || {}) as Rec
  return {
    sku: str(i.sku, 100),
    name: str(i.name, 200),
    category: str(i.category, 200),
    price: num(i.price),
    quantity: num(i.quantity),
  }
}

// adnek('product_view', {sku, name, category, price}), adnek('cart_update', {items, total}),
// adnek('order', {id, revenue, subtotal, tax, shipping, discount, currency, items}).
export function ecommerce(type: string, o: Rec): Payload {
  if (type === 'product_view') return { type, items: [item(o)] }
  return {
    type,
    order_id: str(o.id, 100),
    revenue: num(type === 'order' ? o.revenue : o.total),
    subtotal: num(o.subtotal),
    tax: num(o.tax),
    shipping: num(o.shipping),
    discount: num(o.discount),
    currency: str(o.currency, 3),
    items: Array.isArray(o.items) ? o.items.slice(0, 100).map(item) : [],
  }
}

const hex = (bytes: Uint8Array) =>
  Array.from(bytes, (x) => x.toString(16).padStart(2, '0')).join('')

// Heatmaps (adnek-hm.js): inside the adnek UI's overlay (framed, #adnek-heatmap=<UI origin>) a page counts nothing;
// elsewhere data-heatmaps="<percent>" of page loads capture clicks, moves and scroll reach (docs/tracking/heatmaps.md).
export const hmOverlay = () => /^#adnek-heatmap=/.test(location.hash) && parent !== window
export const hmOn = (d: Record<string, string | undefined>) =>
  hmOverlay() || Math.random() * 100 < +(d.heatmaps || 0)

// The tag of the tracker an extension (<name>-<n>.js, see load in init) was loaded for: the script whose src its own
// was made from, so another vendor's script[data-site] earlier in the page is not taken; else the first
// script[data-site]. Extensions read the snippet's attributes (data-release, data-env, …) from it.
export const trackerTag = (n: string) => {
  const me = (document.currentScript as HTMLScriptElement | null)?.src.replace(`-${n}.js`, '.js')
  return (Array.from(document.scripts).find((s) => s.src === me) ||
    document.querySelector('script[data-site]')) as HTMLScriptElement | null
}

// Strips the fragment: anchor jumps are not pageviews.
// ponytail: hash-based routers are not tracked; add a data-hash option if someone needs it.
const page = () => location.href.split('#')[0]

// init() reads its options from the snippet's data- attributes; the npm package (index.ts) passes them as cfg
// instead (no script element: no default endpoint, and the package starts the extension itself).
export function init(cfg?: Record<string, string>): void {
  const w = window as unknown as { adnek?: Command }
  if (w.adnek?.l) return // loaded twice
  const script = cfg
    ? undefined
    : ((document.currentScript ||
        document.querySelector('script[data-site]')) as HTMLScriptElement | null)
  const data = cfg || script?.dataset
  if (!data) return
  const site = Number(data.site)
  if (!(site > 0 && Number.isInteger(site))) return
  const api = data.api || (script?.src && `${new URL(script.src).origin}/api/event`)
  if (!api) return
  // Debug mode (data-debug="true" or ?adnek_debug=1): requests wait in dq for the console logger of adnek-ext.js
  // (debug in ext.ts), which sends them and logs their fate.
  const dq =
    data.debug === 'true' || /adnek_debug=1/.test(location.search) ? ([] as unknown[][]) : 0
  // Error tracking (data-errors="true"): uncaught errors and adnek('exception', error, opts) wait in eb (max 30)
  // until adnek-errors.js takes them over (errors.ts), which builds and filters the events. The listeners are
  // not capturing, so load errors of images and scripts (which do not bubble) never reach them. An error event
  // without an error ("Script error.", which adnek-errors.js drops) takes no slot.
  // ponytail: repeats of one error are deduplicated only by adnek-errors.js (no bytes left in adnek.js for it), so an
  // error loop can fill the 30 slots before it loads; dedup here by stack if the budget grows.
  const eb: unknown[] | 0 = data.errors === 'true' ? [] : 0
  const ep = (x: unknown) => eb && (x as ErrorEvent).error !== null && eb.length < 30 && eb.push(x)
  if (eb) for (const t of ['error', 'unhandledrejection']) addEventListener(t, ep)
  // Exceptions wait for the first pageview (on a prerendered page: its activation), so none goes out before it.
  const xq: Payload[] = []
  // The current page: URL and title of the last pageview (a virtual pageview's masked ones). Every later request
  // carries them, whatever location.href and document.title say since, until the next pageview.
  let last = ''
  let lt = ''
  let lk = '' // its key (data-spa-query): an SPA navigation to another key is a pageview
  // data-404="true" (on the 404 template): the first pageview carries status=404.
  let notFound = data['404'] === 'true'
  // data-require-consent="true" or adnek('requireConsent') before the first pageview: events wait in memory
  // (max 30) until adnek('setConsent', true) on this page. granted covers blocked storage for this page.
  let held: Payload[] | undefined = data.requireConsent === 'true' ? [] : undefined
  let granted = false
  // Device access (tracking.md, privacy): without consent on this page the tracker reads and stores nothing on the
  // device. The consent id is read, created or adopted only by adnek('consent', true) and kept in vid; the
  // opt-out is a cookie of the tracking host that the collector honours (adnek('optout')), never read here.
  let vid: string | undefined
  let out = hmOverlay() // opted out on this page, or the heatmap overlay
  // Tracking extensions: user id, engaged time, Web Vitals from adnek-ext.js.
  let uid: string | undefined
  let shown = document.hidden ? 0 : Date.now() // visible since (0 = hidden)
  let engaged = 0 // visible ms of the current page up to `shown`
  let pv = '' // id of the page in `last`: its engagement reports share it, the server keeps their max (§3)
  let act = 0 // last user input (heartbeat)
  let sd = 0 // scroll depth of the page in `last`, % (depth)
  let timer: ReturnType<typeof setTimeout> | undefined
  // data-heartbeat: first heartbeat after this many seconds (default 15, 0 = off), doubling up to 4 minutes.
  const hb = Number(data.heartbeat ?? 15) * 1e3
  // High-entropy User-Agent Client Hints (Chromium), sent with pageviews for device detection (§10); only with
  // data-hints="true" and consent before the first pageview.
  let uadata: unknown
  let sentAt = Date.now()
  let vitals: Rec | undefined = {} // filled by adnek('vitals', …); sent once, with the first engagement
  // Cross-domain linking (§6): links to these hosts carry the consented id; a fresh one on arrival is adopted.
  const xdHosts = data.crossDomain?.split(/[\s,]+/) || []
  const xu = new URL(location.href)
  const xd = /^([0-9a-f]{16})\.(\w+)$/.exec(xu.searchParams.get('adnek_xd') || '')
  const xvid = xd && xdHosts[0] && Date.now() / 1e3 - Number.parseInt(xd[2], 36) < 120 ? xd[1] : ''
  if (xu.searchParams.has('adnek_xd')) {
    xu.searchParams.delete('adnek_xd')
    history.replaceState(history.state, '', xu.href)
  }
  // data-cookieless="true" (sites in consent mode cookieless, e.g. the CNIL preset; the snippet in Settings › Tracking
  // adds it): no visitor id is ever read or stored, whatever the page calls.
  const noId = data.cookieless === 'true'
  // The consent id: localStorage of this origin, or with data-cookie-domain="example.com" a first-party cookie on
  // that domain, shared by its subdomains (SameSite=Lax, Secure, 393 days). vs(v) writes v ('' deletes), then
  // returns what is stored, so blocked storage (sandboxed iframe, privacy settings) reads back as undefined.
  const cd = data.cookieDomain
  const vs = (v?: string) => {
    try {
      if (v != null && cd)
        // biome-ignore lint/suspicious/noDocumentCookie: the Cookie Store API is async and missing in Firefox/Safari
        document.cookie = `adnek_vid=${v};domain=${cd};path=/;max-age=${v ? 34e6 : 0};samesite=lax;secure`
      else if (v != null)
        v ? localStorage.setItem('adnek_vid', v) : localStorage.removeItem('adnek_vid')
      return (
        (cd
          ? /(?:^|; )adnek_vid=(\w+)/.exec(document.cookie)?.[1]
          : localStorage.getItem('adnek_vid')) || undefined
      )
    } catch {}
  }
  // data-exclude="/admin/* /account/*": nothing is sent from pages whose path matches (* = any characters).
  const ex = data.exclude
    ? RegExp(
        `^(${data.exclude
          .trim()
          .split(/[\s,]+/)
          .map((g) => g.replace(/[^\w/*-]/g, '\\$&').replace(/\*/g, '.*'))
          .join('|')})$`,
      )
    : undefined
  // data-spa-query="ignore [key …]": an SPA navigation that changes only the query string (filters, tabs, search as
  // you type) is no pageview, unless one of the listed keys changed.
  const sq = data.spaQuery?.split(/[\s,]+/)
  const key = () => {
    const u = new URL(page())
    return sq?.[0] === 'ignore'
      ? u.origin + u.pathname + sq.map((k) => u.searchParams.get(k))
      : u.href
  }

  // adnek('set', props, {scope: 'page'}): props merged into every later request, whose own props win (null clears
  // one). Visit scope (default) lasts this page load, an SPA's whole session; page scope the page whose key (lk) was
  // current when they were set, so props set during an SPA navigation go with its pageview.
  // ponytail: visit props are not stored across page loads (no device access without consent): multi-page sites set
  // them on every page.
  const vp: Rec = {}
  let pp: Rec = {}
  let pk = ''

  const post = (ev: Payload) => {
    if (out) return
    if (held && !granted) {
      // Engagement reports are not held: the next one after consent carries the page's total (T-16).
      if (ev.type !== 'page_engagement' && held.length < 30) held.push(ev)
      return
    }
    sentAt = Date.now()
    // The user id, screen size and language only go with consent (a stored visitor id): never cookieless. Without
    // them the collector takes the language from the request's Accept-Language header.
    const body = JSON.stringify({
      ...ev,
      consent: !!vid,
      vid,
      uid: vid && uid,
      screen: vid && `${screen.width}x${screen.height}`,
      lang: vid && navigator.language,
      sdk: __ADNEK_SDK__,
    })
    if (dq) return void dq.push([api, body, ev.type])
    if (navigator.sendBeacon?.(api, new Blob([body], { type: 'text/plain' }))) return
    // Credentials like sendBeacon: the tracking host's opt-out cookie must reach the collector.
    fetch(api, {
      method: 'POST',
      body,
      keepalive: true,
      credentials: 'include',
      headers: { 'Content-Type': 'text/plain' },
    }).catch(() => {})
  }

  // Page fields are taken now, so a held event keeps the page it happened on: the current page, before the first
  // pageview the location.
  const send = (p: Payload) => {
    try {
      const url = String(p.url || last || location.href).slice(0, 2048)
      if (!ex?.test(new URL(url).pathname))
        post({
          site,
          ref: document.referrer.slice(0, 2048) || undefined,
          ...p,
          // The request's own props first, so the 30-prop cap never drops them for sticky ones.
          props: cleanProps({
            ...(p.props as Rec),
            ...vp,
            ...(pk === lk && pp),
            ...(p.props as Rec),
          }),
          url,
          title: String(p.title || lt || document.title).slice(0, 512) || undefined,
        })
    } catch {
      // never break the host page
    }
  }

  // Engaged time so far of the page in `last`, sent when it is hidden or left (SPA navigation) and by the heartbeat;
  // the Web Vitals once, never with a heartbeat (b = 1), as INP and CLS grow until the page is hidden.
  // Nothing is sent after 29 idle minutes, so a late report cannot start a visit of its own (default
  // ADNEK_SESSION_TIMEOUT 30 min).
  const flush = (b?: unknown) => {
    if (shown) {
      engaged += Date.now() - shown
      shown = Date.now()
    }
    const ms = Math.min(engaged, 18e5)
    const v = b !== 1 && vitals && Object.keys(vitals).length ? vitals : undefined
    if (v) vitals = undefined
    if (last && (ms > 0 || v) && Date.now() - sentAt < 174e4)
      send({
        type: 'page_engagement',
        url: last,
        name: pv,
        engaged: Math.round(ms),
        // Scroll depth only with the heartbeat on (the Behavior feature; data-heartbeat="0" is off).
        props: cleanProps({ ...v, scroll: hb > 0 ? depth() : null }),
      })
  }
  // Scroll depth (props.scroll): the deepest viewport bottom of the page in % of the document height, so a page that
  // fits the viewport is 100. The collector drops a value outside 0-100 (an empty document).
  const depth = () =>
    (sd = Math.max(
      sd,
      Math.round((100 * (scrollY + innerHeight)) / document.documentElement.scrollHeight),
    ))
  // Heartbeat (§3): while the page is visible and there was input since the last request, the engaged time so far
  // goes out after g ms, then twice as long (max 4 min), restarting per pageview. A killed tab or browser keeps it.
  const beat = (g: number) => {
    clearTimeout(timer)
    if (hb > 0)
      timer = setTimeout(() => {
        if (!document.hidden && act > sentAt) flush(1)
        beat(Math.min(g * 2, 24e4))
      }, g)
  }
  for (const t of ['pointerdown', 'pointermove', 'keydown', 'scroll'])
    addEventListener(t, () => (act = Date.now()), { capture: true, passive: true })
  addEventListener('scroll', depth, { capture: true, passive: true })
  addEventListener('visibilitychange', () => {
    if (document.hidden) flush()
    shown = document.hidden ? 0 : Date.now()
  })
  addEventListener('pagehide', flush)

  // adnek('pageview', {url, title, props}): url and title replace the page's (virtual pageviews, masked URLs).
  const pageview = (nf?: unknown, o: Rec = {}) => {
    flush()
    lk = key()
    last = o.url ? new URL(String(o.url), location.href).href : page()
    lt = (o.title || document.title) as string
    engaged = sd = 0
    pv = Date.now().toString(36)
    beat(hb)
    send({
      type: 'pageview',
      uadata,
      props: cleanProps({ ...(o.props as Rec), ...((nf || notFound) && { status: '404' }) }),
    })
    notFound = false
    xq.splice(0).map(send)
  }
  const auto = () => {
    if (key() !== lk) pageview()
  }

  // Extensions load from next to the script: <name>-<n>.js for <name>.js (adnek.js, the tracking host alias a.js, a
  // proxy's s.js). Session recordings (data-recordings, docs/tracking/recordings.md): adnek-rec.js, once, and only
  // with consent and never in the heatmap overlay (it would record the analyst); it samples and checks the consent
  // itself.
  let rl = 0
  const load = (n: string) => {
    const x = document.createElement('script')
    x.src = (script as HTMLScriptElement).src.replace(/\.js(\?|$)/, `-${n}.js$1`)
    document.head.append(x)
  }
  const rec = () => vid && data.recordings && script?.src && !hmOverlay() && !rl++ && load('rec')

  const cmd: Command = (type, a, b, c, d) => {
    try {
      // adnek('goal', id, revenue?) is Matomo's trackGoal: the event goal:<id> that manual goals count.
      if (type === 'goal' && /^[1-9]\d{0,9}$/.test(String(a)))
        [type, a, b] = ['event', `goal:${a}`, { value: b }]
      if (type === 'pageview') pageview(0, (a || {}) as Rec)
      else if (type === 'notfound') pageview(1)
      // adnek-ext.js reports forms and media as adnek('form' | 'media', name, {value, props}): passive events that
      // stop, like engagement, after 29 idle minutes, so a late one cannot start a visit of its own.
      else if (
        (type === 'event' ||
          (/^(form|media)$/.test(type as string) && Date.now() - sentAt < 174e4)) &&
        typeof a === 'string' &&
        a
      ) {
        const o = (b || {}) as Opts
        send({
          type: type as string,
          name: a.slice(0, 200),
          value: typeof o.value === 'number' && Number.isFinite(o.value) ? o.value : undefined,
          props: cleanProps(o.props),
        })
      } else if (type === 'product_view' || type === 'cart_update' || type === 'order') {
        send(ecommerce(type, (a || {}) as Rec))
      } else if (type === 'search' && a) {
        send({ type, props: cleanProps({ search: a, search_cat: b, search_count: c }) })
      } else if (type === 'content' && (a === 'impression' || a === 'interaction') && b) {
        send({
          type: `content_${a}`,
          props: cleanProps({ content_name: b, content_piece: c, content_target: d }),
        })
      } else if (type === 'heatmap' && a)
        send({ ...(a as Rec), type }) // from adnek-hm.js: {url, hm}
      else if (type === 'set') {
        if ((b as Rec)?.scope !== 'page') Object.assign(vp, a)
        else {
          if (pk !== key()) pp = {}
          pk = key()
          Object.assign(pp, a)
        }
      } else if (type === 'setUserId') uid = a ? String(a).slice(0, 200) : undefined
      else if (type === 'vitals') vitals && Object.assign(vitals, a)
      else if (type === 'requireConsent') held ||= []
      else if (type === 'exception') ep([a, b])
      // Getters take a callback (anything else throws into the catch below): the consented id, else undefined; the
      // current page's URL and title ('' before the first pageview), for adnek-hm.js and adnek-rec.js.
      else if (type === 'getVisitorId') (a as (v?: string) => void)(vid)
      else if (type === 'getPage') (a as (u: string, t: string) => void)(last, lt)
      else if (type === 'consent' || type === 'setConsent') {
        granted = a === true
        // Consent keeps (or creates, or adopts the cross-domain) id; a refusal deletes it. data-cookieless: no access.
        if (!noId)
          vid = vs(granted ? xvid || vs() || hex(crypto.getRandomValues(new Uint8Array(8))) : '')
        // Consent sends what waited; a refusal drops it.
        for (const ev of held?.splice(0) || []) if (granted) post(ev)
        rec()
      } else if (type === 'optout' || type === 'optin') {
        // The tracking host sets (or deletes) its opt-out cookie adnek_ignore; the collector drops every request that
        // carries it, from any site that sends to this host. Opting out also forgets the consent id. The site lets the
        // collector check that an opt-in comes from one of its pages.
        out = type === 'optout'
        if (out && !noId) vid = vs('')
        fetch(new URL(`${type}?site=${site}`, new URL(api, location.href)), {
          method: 'POST',
          credentials: 'include',
          keepalive: true,
        }).catch(() => {})
      }
    } catch {
      // never break the host page (e.g. hostile props getters)
    }
  }
  cmd.l = 1
  if (dq) cmd.d = dq
  // The error buffer and the exception sender of adnek-errors.js (errors.ts), which builds whole events.
  cmd.e = eb
  cmd.x = (p) => (last ? send(p as Payload) : xq.push(p as Payload))
  const queued = w.adnek?.q || []
  w.adnek = cmd
  for (const args of queued) cmd(...Array.from(args))

  // The SPA pageview waits a task, so routers that set document.title right after navigating are covered. Each new
  // history entry keeps its own URL: a pushState or popstate before that task ran (back right after a click) sends
  // the waiting pageview first, so none is lost; a replaceState (a redirect) replaces the waiting one.
  let nav: string[] = []
  let navT: ReturnType<typeof setTimeout> | undefined
  const go = () => {
    clearTimeout(navT)
    if (nav[0] && nav[0] !== lk) pageview(0, { url: nav[1] }), (lk = nav[0])
    nav = []
  }
  const later = (entry: unknown) => {
    entry ? go() : clearTimeout(navT)
    nav = [key(), page()]
    navT = setTimeout(go)
  }
  if (data.spa !== 'false') {
    for (const m of ['pushState', 'replaceState'] as const) {
      const orig = history[m]
      history[m] = function (this: History, ...args: Parameters<History['pushState']>) {
        orig.apply(this, args)
        later(m === 'pushState')
      }
    }
    addEventListener('popstate', later)
  }

  const outlinks = data.outlinks !== 'false'
  const downloads = data.downloads !== 'false'
  // data-domains="example.com": the site's own domains; links to them and their subdomains are no outlinks.
  const own = data.domains?.split(/[\s,]+/)
  const onClick = (e: MouseEvent) => {
    if (e.button > 1) return // auxclick also fires for right-click
    try {
      const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null
      if (!a) return
      // A link to another domain of the site is no outlink (adnek-ext.js adds the consented id to it, §6).
      if (xdHost(a, xdHosts)) return
      const t = linkType(a, own)
      if (t && (t === 'outlink' ? outlinks : downloads)) {
        send({ type: t, name: a.href.slice(0, 2048) })
      }
    } catch {
      // never break the host page
    }
  }
  // auxclick covers middle-click "open in new tab".
  document.addEventListener('click', onClick, { capture: true, passive: true })
  document.addEventListener('auxclick', onClick, { capture: true, passive: true })

  // Web Vitals, content tracking, form and media analytics, link decoration and consent mode live in adnek-ext.js (§8),
  // loaded only when enabled; heatmaps in adnek-hm.js on sampled page loads.
  if (script?.src) {
    if (
      data.vitals === 'true' ||
      data.content === 'true' ||
      data.forms === 'true' ||
      data.media === 'true' ||
      data.consentMode ||
      xdHosts[0] ||
      dq
    )
      load('ext')
    if (hmOn(data)) load('hm')
    if (eb) load('errors') // error capture (data-errors): adnek-errors.js takes over eb
  }

  // Prerendered pages (speculation rules) run scripts the user may never see: count on activation.
  const start = () =>
    (document as Document & { prerendering?: boolean }).prerendering
      ? document.addEventListener('prerenderingchange', auto, { once: true })
      : auto()
  // The first pageview waits for the client hints (a few ms): device fields are taken from a visit's first action.
  // They are read only with data-hints="true" and consent given before the first pageview (never cookieless).
  const uad = (
    navigator as Navigator & {
      userAgentData?: { getHighEntropyValues(h: string[]): Promise<unknown> }
    }
  ).userAgentData
  if (uad && vid && data.hints === 'true')
    uad
      .getHighEntropyValues(['platformVersion', 'model'])
      .then(
        (h) => (uadata = h),
        () => 0,
      )
      .then(start)
  else start()
}
