// adnek browser tracker. Wire format: see internal/collector (POST /api/event).
// Never throws into the host page; the only global is window.adnek.

type Opts = { value?: unknown; props?: unknown }
type Payload = { type: string; [field: string]: unknown }
type Rec = Record<string, unknown>
type Command = ((...args: unknown[]) => void) & { q?: ArrayLike<unknown>[]; l?: 1 }

const DOWNLOAD =
  /\.(7z|apk|avi|bz2|csv|deb|dmg|docx?|epub|exe|gz|iso|mkv|mov|mp3|mp4|msi|odp|ods|odt|pdf|pkg|pptx?|rar|rpm|tar|tgz|wav|xlsx?|xz|zip)$/i
const PROP_KEY = /^[\w.-]{1,64}$/

// Returns the auto-tracked link type for a click on <a>, or undefined.
export function linkType(a: HTMLAnchorElement): 'outlink' | 'download' | undefined {
  const u = new URL(a.href)
  if (!/^https?:$/.test(u.protocol)) return
  if (a.hasAttribute('download') || DOWNLOAD.test(u.pathname)) return 'download'
  if (u.host !== location.host) return 'outlink'
}

// Reports whether a link leads to another of the hosts (or their subdomains) of a cross-domain site.
export const xdHost = (a: HTMLAnchorElement, hosts: string[]) =>
  a.host !== location.host && hosts.some((h) => a.hostname === h || a.hostname.endsWith(`.${h}`))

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

// localStorage throws when blocked (sandboxed iframe, strict privacy settings).
// ponytail: blocked storage means no consent vid and no opt-out flag; nothing else to fall back to.
const store = <T>(fn: (s: Storage) => T): T | undefined => {
  try {
    return fn(localStorage)
  } catch {
    return undefined
  }
}

const hex = (bytes: Uint8Array) =>
  Array.from(bytes, (x) => x.toString(16).padStart(2, '0')).join('')

// Strips the fragment: anchor jumps are not pageviews.
// ponytail: hash-based routers are not tracked; add a data-hash option if someone needs it.
const page = () => location.href.split('#')[0]

export function init(): void {
  const w = window as unknown as { adnek?: Command }
  if (w.adnek?.l) return // loaded twice
  const script = (document.currentScript ||
    document.querySelector('script[data-site]')) as HTMLScriptElement | null
  if (!script) return
  const data = script.dataset
  const site = Number(data.site)
  if (!(site > 0 && Number.isInteger(site))) return
  const api = data.api || (script.src && `${new URL(script.src).origin}/api/event`)
  if (!api) return
  let last = ''
  // data-404="true" (on the 404 template): the first pageview carries status=404.
  let notFound = data['404'] === 'true'
  // data-require-consent="true" or adnek('requireConsent') before the first pageview: events wait in memory
  // (max 30) until adnek('setConsent', true); with a stored consent id (an earlier consent) they go out at
  // once. granted covers blocked storage for this page.
  let held: object[] | undefined = data.requireConsent === 'true' ? [] : undefined
  let granted = false
  // Tracking extensions: user id, engaged time, Web Vitals from adnek-ext.js.
  let uid: string | undefined
  let shown = document.hidden ? 0 : Date.now() // visible since (0 = hidden)
  let engaged = 0 // visible ms of the current page up to `shown`
  let pv = '' // id of the page in `last`: its engagement reports share it, the server keeps their max (§3)
  let act = 0 // last user input (heartbeat)
  let timer: ReturnType<typeof setTimeout> | undefined
  // data-heartbeat: first heartbeat after this many seconds (default 15, 0 = off), doubling up to 4 minutes.
  const hb = Number(data.heartbeat ?? 15) * 1e3
  // High-entropy User-Agent Client Hints (Chromium), sent with pageviews for device detection (§10).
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
  // adds it): no visitor id is ever stored, whatever the page calls, and one from an earlier consent is removed.
  const noId = data.cookieless === 'true'
  if (noId) store((s) => s.removeItem('adnek_vid'))
  if (xvid) store((s) => s.getItem('adnek_vid') && s.setItem('adnek_vid', xvid))

  const post = (ev: object) => {
    if (store((s) => s.getItem('adnek_ignore')) === '1') return
    const vid = store((s) => s.getItem('adnek_vid')) || undefined
    if (held && !vid && !granted) {
      if (held.length < 30) held.push(ev)
      return
    }
    sentAt = Date.now()
    // The user id only goes with consent (a stored visitor id), like the collector keeps it: never cookieless.
    const body = JSON.stringify({ ...ev, consent: !!vid, vid, uid: vid && uid })
    if (navigator.sendBeacon?.(api, new Blob([body], { type: 'text/plain' }))) return
    fetch(api, {
      method: 'POST',
      body,
      keepalive: true,
      credentials: 'omit',
      headers: { 'Content-Type': 'text/plain' },
    }).catch(() => {})
  }

  // Page fields are taken now, so a held event keeps the page it happened on.
  const send = (p: Payload) => {
    try {
      post({
        site,
        url: location.href.slice(0, 2048),
        ref: document.referrer.slice(0, 2048) || undefined,
        title: document.title.slice(0, 512) || undefined,
        screen: `${screen.width}x${screen.height}`,
        lang: navigator.language,
        ...p,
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
    const v = b !== 1 && vitals && Object.keys(vitals).length ? cleanProps(vitals) : undefined
    if (v) vitals = undefined
    if (last && (ms > 0 || v) && Date.now() - sentAt < 174e4)
      send({ type: 'page_engagement', url: last, name: pv, engaged: Math.round(ms), props: v })
  }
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
  addEventListener('visibilitychange', () => {
    if (document.hidden) flush()
    shown = document.hidden ? 0 : Date.now()
  })
  addEventListener('pagehide', flush)

  const pageview = (nf?: boolean) => {
    flush()
    last = page()
    engaged = 0
    pv = Date.now().toString(36)
    beat(hb)
    send({ type: 'pageview', uadata, props: nf || notFound ? { status: '404' } : undefined })
    notFound = false
  }
  const auto = () => {
    if (page() !== last) pageview()
  }

  const cmd: Command = (type, a, b, c, d) => {
    try {
      // adnek('goal', id, revenue?) is Matomo's trackGoal: the event goal:<id> that manual goals count.
      if (type === 'goal' && /^[1-9]\d{0,9}$/.test(String(a)))
        [type, a, b] = ['event', `goal:${a}`, { value: b }]
      if (type === 'pageview') pageview()
      else if (type === 'notfound') pageview(true)
      else if (type === 'event' && typeof a === 'string' && a) {
        const o = (b || {}) as Opts
        send({
          type,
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
      } else if (type === 'setUserId') uid = a ? String(a).slice(0, 200) : undefined
      else if (type === 'vitals') vitals && Object.assign(vitals, a)
      else if (type === 'requireConsent') held ||= []
      else if (type === 'consent' || type === 'setConsent') {
        granted = a === true
        store((s) =>
          granted && !noId
            ? xvid
              ? s.setItem('adnek_vid', xvid)
              : s.getItem('adnek_vid') ||
                s.setItem('adnek_vid', hex(crypto.getRandomValues(new Uint8Array(8))))
            : s.removeItem('adnek_vid'),
        )
        // Consent sends what waited; a refusal drops it.
        for (const ev of held?.splice(0) || []) if (granted) post(ev)
      } else if (type === 'optout') {
        // Opting out also forgets the consent id.
        store((s) => {
          s.setItem('adnek_ignore', '1')
          s.removeItem('adnek_vid')
        })
      } else if (type === 'optin') store((s) => s.removeItem('adnek_ignore'))
    } catch {
      // never break the host page (e.g. hostile props getters)
    }
  }
  cmd.l = 1
  const queued = w.adnek?.q || []
  w.adnek = cmd
  for (const args of queued) cmd(...Array.from(args))

  if (data.spa !== 'false') {
    for (const m of ['pushState', 'replaceState'] as const) {
      const orig = history[m]
      history[m] = function (this: History, ...args: Parameters<History['pushState']>) {
        orig.apply(this, args)
        auto()
      }
    }
    addEventListener('popstate', auto)
  }

  const outlinks = data.outlinks !== 'false'
  const downloads = data.downloads !== 'false'
  const onClick = (e: MouseEvent) => {
    if (e.button > 1) return // auxclick also fires for right-click
    try {
      const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null
      if (!a) return
      // A link to another domain of the site is no outlink (adnek-ext.js adds the consented id to it, §6).
      if (xdHost(a, xdHosts)) return
      const t = linkType(a)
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

  // Web Vitals, content tracking and link decoration live in adnek-ext.js (§8), loaded only when enabled.
  if ((data.vitals === 'true' || data.content === 'true' || xdHosts[0]) && script.src) {
    const x = document.createElement('script')
    x.src = new URL('adnek-ext.js', script.src).href
    document.head.append(x)
  }

  // Prerendered pages (speculation rules) run scripts the user may never see: count on activation.
  const start = () =>
    (document as Document & { prerendering?: boolean }).prerendering
      ? document.addEventListener('prerenderingchange', auto, { once: true })
      : auto()
  // The first pageview waits for the client hints (a few ms): device fields are taken from a visit's first action.
  const uad = (
    navigator as Navigator & {
      userAgentData?: { getHighEntropyValues(h: string[]): Promise<unknown> }
    }
  ).userAgentData
  if (uad)
    uad
      .getHighEntropyValues(['platformVersion', 'model'])
      .then(
        (h) => (uadata = h),
        () => 0,
      )
      .then(start)
  else start()
}
