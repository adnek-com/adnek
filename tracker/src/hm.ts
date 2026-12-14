// adnek heatmaps (adnek-hm.js): capture of clicks, mouse moves and scroll reach on a sampled page load, and the overlay
// that draws a heatmap on the live page inside the adnek UI. adnek.js loads it only for data-heatmaps (sampled) or
// in the overlay, so other pages never pay for its bytes. It talks to the tracker through the command API only, so
// consent, opt-out, data-exclude and debug mode apply as to every event (docs/tracking/heatmaps.md).

type Cmd = (...a: unknown[]) => void
const cmd: Cmd = (...a) => (window as unknown as { adnek?: Cmd }).adnek?.(...a)
// The tracker's current page: URL and title of its last pageview (a virtual pageview's masked ones), '' before it.
const page = () => {
  let p = ['', '']
  cmd('getPage', (u: string, t: string) => (p = [u, t]))
  return p
}
const root = () => document.documentElement
// Clicks count on the control they hit, not on the icon or span inside it.
const CONTROL = 'a,button,input,select,textarea,label,summary,[role=button],[role=link]'
const pct = (a: number, b: number) =>
  b > 0 ? Math.min(100, Math.max(0, Math.round((100 * a) / b))) : 50

// A selector that survives restyling: ids (unless they look generated) and tag positions, never classes.
export function selector(el: Element | null): string {
  const out: string[] = []
  for (; el && el.localName !== 'html' && out.length < 16; el = el.parentElement) {
    if (/^[A-Za-z][\w-]{0,63}$/.test(el.id) && !/\d{3}/.test(el.id)) {
      out.unshift(`#${el.id}`)
      break
    }
    const tag = el.localName
    let i = 0
    let n = 0
    for (const s of el.parentElement?.children || [])
      if (s.localName === tag && ++n && s === el) i = n
    out.unshift(n > 1 ? `${tag}:nth-of-type(${i})` : tag)
  }
  return out.join('>').slice(0, 512)
}

// Capture: per page the clicks ([selector, x and y in % of the element, x in ‰ of the document width, y in px]),
// mouse positions every 100 ms or more on a grid (1 % of the width × 20 px, counted per cell) and the scroll reach.
// A batch goes out every 30 s, when the page is hidden or left, and at 50 clicks; scroll reach as the step since the
// last batch ([from, to] in %), so every page view adds up to one reach. consent: send only with the visitor's
// consent (the site's privacy profile needs it, data-heatmaps-consent).
export function capture(consent: boolean): void {
  let url = page()
  let clicks: unknown[][] = []
  let moves: Record<string, number> = {}
  let reach = 0
  let sent = 0
  let last = 0
  const flush = () => {
    let ok: unknown = !consent
    if (consent) cmd('getVisitorId', (v: unknown) => (ok = v))
    const m = Object.entries(moves).map(([k, n]) => [...k.split(',').map(Number), n])
    if (ok && (clicks[0] || m[0] || reach > sent))
      cmd('heatmap', {
        url: url[0],
        title: url[1],
        hm: { w: innerWidth, c: clicks, m, s: reach > sent ? [sent, reach] : undefined },
      })
    sent = Math.max(sent, reach)
    clicks = []
    moves = {}
  }
  const depth = () => (reach = Math.max(reach, pct(scrollY + innerHeight, root().scrollHeight)))
  // A new pageview (SPA navigation, virtual pageview): what was seen goes out with the old page.
  const at = () => {
    if (`${page()}` === `${url}`) return
    flush()
    url = page()
    reach = sent = 0
    depth()
  }
  depth()
  addEventListener(
    'scroll',
    () => {
      at()
      depth()
    },
    { passive: true },
  )
  document.addEventListener(
    'click',
    (e) => {
      const t = e.target as Element
      const el = t.closest?.(CONTROL) || t.closest?.('svg') || t
      if (!el.getBoundingClientRect) return
      at()
      const r = el.getBoundingClientRect()
      clicks.push([
        selector(el),
        pct(e.clientX - r.left, r.width),
        pct(e.clientY - r.top, r.height),
        Math.round((1000 * Math.min(e.pageX, root().scrollWidth)) / root().scrollWidth) || 0,
        Math.round(e.pageY),
      ])
      if (clicks.length >= 50) flush()
    },
    { capture: true, passive: true },
  )
  addEventListener(
    'pointermove',
    (e) => {
      if (e.pointerType !== 'mouse' || e.timeStamp - last < 100) return
      last = e.timeStamp
      at()
      const k = `${pct(e.pageX, root().scrollWidth) * 10},${Math.round(e.pageY / 20) * 20}`
      moves[k] = (moves[k] || 0) + 1
    },
    { passive: true },
  )
  addEventListener('visibilitychange', () => document.hidden && flush())
  addEventListener('pagehide', flush)
  setInterval(() => {
    at()
    flush()
  }, 3e4)
}

// The sequential teal ramp of the adnek design system, light (few) to dark (many).
const RAMP = ['#cbf6ef', '#65d4c4', '#009c8e', '#00675f', '#003633']

type Data = { type?: string; points?: (string | number)[][]; scroll?: number[][] }

// Overlay: the adnek UI frames the page with #adnek-heatmap=<its origin>. The page tells the UI it is ready, then
// draws what the UI sends: click points by selector (page position when the element is gone), move cells by page
// position, scroll reach as bands. Messages count only from the parent window at that origin, and nothing but the
// ready signal goes back: the UI sends the aggregated heatmap of this page only after checking that the frame is on one
// of the site's hosts (docs/tracking/heatmaps.md#security).
export function overlay(ui: string): void {
  let data: Data = {}
  let raf = 0
  const els = new Map<string, Element | null>()
  const c = document.createElement('canvas')
  c.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647'
  const g = c.getContext('2d')
  const pal = (() => {
    const p = document.createElement('canvas').getContext('2d')
    if (!p) return new Uint8ClampedArray(1024)
    const gr = p.createLinearGradient(0, 0, 256, 0)
    for (const [i, col] of RAMP.entries()) gr.addColorStop(i / 4, col)
    p.fillStyle = gr
    p.fillRect(0, 0, 256, 1)
    return p.getImageData(0, 0, 256, 1).data
  })()
  const rgb = (f: number) => {
    const k = Math.round(Math.min(1, f) * 255) * 4
    return `${pal[k]},${pal[k + 1]},${pal[k + 2]}`
  }
  const find = (s: string) => {
    if (!els.has(s))
      try {
        els.set(s, document.querySelector(s))
      } catch {
        els.set(s, null)
      }
    return els.get(s)
  }
  const draw = () => {
    raf = 0
    if (!g) return
    const w = innerWidth
    const h = innerHeight
    c.width = w
    c.height = h
    const dw = root().scrollWidth
    const dh = root().scrollHeight
    if (data.type === 'scroll') {
      g.font = '12px sans-serif'
      for (const [d, share] of data.scroll || []) {
        const y = (dh * (d - 10)) / 100 - scrollY
        g.fillStyle = `rgba(${rgb(share)},.45)`
        g.fillRect(0, y, w, dh / 10)
        g.fillStyle = '#fff'
        g.fillRect(8, y + 4, 44, 18)
        g.fillStyle = '#003633'
        g.fillText(`${Math.round(share * 100)} %`, 12, y + 17)
      }
      return
    }
    const pts = data.points || []
    let max = 1
    for (const p of pts) max = Math.max(max, +p[p.length - 1])
    for (const p of pts) {
      let x = (dw * +p[0]) / 1000 - scrollX // a move cell: [x ‰, y px, n]
      let y = +p[1] - scrollY
      if (typeof p[0] === 'string') {
        // a click: [selector, x %, y %, x ‰, y px, n]
        const r = find(p[0])?.getBoundingClientRect()
        x = r?.width ? r.left + (r.width * +p[1]) / 100 : (dw * +p[3]) / 1000 - scrollX
        y = r?.height ? r.top + (r.height * +p[2]) / 100 : +p[4] - scrollY
      }
      if (y < -30 || y > h + 30) continue
      const gr = g.createRadialGradient(x, y, 0, x, y, 24)
      gr.addColorStop(0, `rgba(0,0,0,${0.2 + (0.8 * +p[p.length - 1]) / max})`)
      gr.addColorStop(1, 'rgba(0,0,0,0)')
      g.fillStyle = gr
      g.fillRect(x - 24, y - 24, 48, 48)
    }
    // Density (alpha) to colour.
    const img = g.getImageData(0, 0, w, h)
    const d = img.data
    for (let i = 3; i < d.length; i += 4)
      if (d[i]) {
        const k = d[i] * 4
        d[i - 3] = pal[k]
        d[i - 2] = pal[k + 1]
        d[i - 1] = pal[k + 2]
        d[i] = Math.min(220, 60 + d[i])
      }
    g.putImageData(img, 0, 0)
  }
  const later = () => {
    if (!raf) raf = requestAnimationFrame(draw)
  }
  addEventListener('message', (e) => {
    if (e.source !== parent || e.origin !== ui || e.data?.adnek !== 'heatmap') return
    data = e.data
    els.clear()
    document.body.append(c)
    later()
  })
  addEventListener('scroll', later, { passive: true })
  addEventListener('resize', () => {
    els.clear()
    later()
  })
  parent.postMessage({ adnek: 'heatmap-ready' }, ui)
}

export function heatmaps(data: Record<string, string | undefined>): void {
  const m = /^#adnek-heatmap=(.+)/.exec(location.hash)
  if (m && parent !== window) overlay(decodeURIComponent(m[1]))
  else capture(data.heatmapsConsent === 'true')
}
