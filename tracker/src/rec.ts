// adnek session recorder (adnek-rec.js, docs/tracking/recordings.md): rrweb, loaded by adnek.js only for visitors who
// consented on websites that record (data-recordings). It talks to the tracker through the public command API only.
// Privacy: every input value is masked, page text too unless data-recordings-text="true"; elements with
// data-adnek-mask / class adnek-mask stay masked, data-adnek-block / adnek-block are never recorded. No keystrokes,
// no canvas, no network, no console. Browsers that send Do Not Track or Global Privacy Control are never recorded.

import { record } from 'rrweb'
import { trackerTag } from './tracker'

type Cmd = (...a: unknown[]) => void
type State = { id: string; seq: number; at: number; on: boolean; bytes: number }

const cmd: Cmd = (...a) => (window as unknown as { adnek?: Cmd }).adnek?.(...a)
const KEY = 'adnek_rec' // sessionStorage: the tab's recording, kept across its page loads
const PART = 60000 // bytes per request: the collector takes 64 KB bodies
// The last upload when the page goes away: sent at once (keepalive), so at most this much, leaving room in the
// browser's 64 KB keepalive budget for the tracker's own beacons.
const UNLOAD = 48000
const EVERY = 5e3 // upload interval, ms: keeps the delta a page leaves with small
const IDLE = 29 * 60e3 // a pause this long ends the visit (default ADNEK_SESSION_TIMEOUT 30 min): stop
const MAX_SEQ = 3000 // the collector's limit
const MAX_BYTES = 10 << 20 // compressed, the server's default cap (ADNEK_RECORDINGS_MAX_MB)

// The recording endpoint next to the event endpoint: /api/event → /api/rec, the tracking host's /e → /r; a
// publishable key in data-api (?key=adkw_…) stays.
export const endpoint = (api: string) =>
  api.replace(/\/api\/event(\?|$)/, '/api/rec$1').replace(/\/e(\?|$)/, '/r$1')

// Splits bytes into parts of at most n bytes.
export const parts = (b: Uint8Array<ArrayBuffer>, n = PART) => {
  const out: Uint8Array<ArrayBuffer>[] = []
  for (let i = 0; i < b.length; i += n) out.push(b.subarray(i, i + n))
  return out
}

const gzip = async (s: string) =>
  new Uint8Array<ArrayBuffer>(
    await new Response(
      new Blob([s]).stream().pipeThrough(new CompressionStream('gzip')),
    ).arrayBuffer(),
  )

const CRC = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1
  return n
})

// storedGzip wraps s in a gzip stream of uncompressed (stored) deflate blocks, synchronously: a page that is going
// away cannot wait for CompressionStream. The collector and the player read it like any other gzip upload.
export function storedGzip(s: string): Uint8Array<ArrayBuffer> {
  const d = new TextEncoder().encode(s)
  const n = Math.max(1, Math.ceil(d.length / 65535))
  const out = new Uint8Array(18 + 5 * n + d.length)
  const v = new DataView(out.buffer)
  out.set([0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 255])
  let p = 10
  for (let i = 0; i < n; i++) {
    const b = d.subarray(i * 65535, (i + 1) * 65535)
    out[p] = i === n - 1 ? 1 : 0 // BFINAL, BTYPE 00 (stored)
    v.setUint16(p + 1, b.length, true)
    v.setUint16(p + 3, ~b.length & 0xffff, true)
    out.set(b, p + 5)
    p += 5 + b.length
  }
  let c = ~0
  for (const x of d) c = CRC[(c ^ x) & 255] ^ (c >>> 8)
  v.setUint32(p, ~c >>> 0, true)
  v.setUint32(p + 4, d.length, true)
  return out
}

const hex = (n: number) =>
  Array.from(crypto.getRandomValues(new Uint8Array(n)), (x) =>
    x.toString(16).padStart(2, '0'),
  ).join('')

// The consent id of the tracker; undefined without consent (then nothing is recorded).
const consentId = () => {
  let v: string | undefined
  cmd('getVisitorId', (x?: string) => {
    v = x
  })
  return v
}

// The tracker's current page (a virtual pageview's masked URL), else the location: what uploads and the recording's
// page loads (rrweb meta events) carry, like every other request of the page.
const pageUrl = () => {
  let u = ''
  cmd('getPage', (x: string) => {
    u = x
  })
  return u || location.href
}

const load = (): State | undefined => {
  try {
    return JSON.parse(sessionStorage.getItem(KEY) || '')
  } catch {}
}
const save = (s: State) => {
  try {
    sessionStorage.setItem(KEY, JSON.stringify(s))
  } catch {}
}

// startRecorder records the tab if the visitor consented and is in the sample (rate: percent, data-recordings).
// The sample decision holds for the tab's session (sessionStorage), so a visit is recorded whole or not at all.
export function startRecorder(
  data: DOMStringMap,
  api: string,
  site: number,
  now = Date.now,
): boolean {
  const nav = navigator as Navigator & { globalPrivacyControl?: boolean }
  if (nav.doNotTrack === '1' || nav.globalPrivacyControl || !('CompressionStream' in window))
    return false
  if (!consentId()) return false
  let s = load()
  if (!s || now() - s.at > IDLE)
    s = {
      id: hex(16),
      seq: 0,
      at: now(),
      on: Math.random() * 100 < Number(data.recordings),
      bytes: 0,
    }
  save(s)
  if (!s.on) return false
  const st = s
  const url = endpoint(api)
  let buf: unknown[] = []
  let stop: (() => void) | undefined
  let busy = Promise.resolve()
  const end = () => {
    stop?.()
    clearInterval(timer)
    st.on = false
    save(st)
  }
  const upload = (unload?: boolean) => {
    if (!buf.length || !st.on) return
    const vid = consentId()
    if (!vid || now() - st.at > IDLE || st.seq >= MAX_SEQ || st.bytes > MAX_BYTES) return end()
    const events = buf
    buf = []
    const start = (events[0] as { timestamp: number }).timestamp
    const last = (events[events.length - 1] as { timestamp: number }).timestamp
    const seq = st.seq++
    st.at = now()
    save(st)
    const json = JSON.stringify(events)
    const send = async (ps: Uint8Array<ArrayBuffer>[]) => {
      st.bytes += ps.reduce((n, p) => n + p.length, 0)
      save(st)
      for (const [part, p] of ps.entries()) {
        const meta = {
          site,
          id: st.id,
          vid,
          seq,
          part,
          parts: ps.length,
          start,
          end: last,
          url: pageUrl(),
        }
        const r = await fetch(url, {
          method: 'POST',
          body: new Blob([`${JSON.stringify(meta)}\n`, p], { type: 'text/plain' }),
          credentials: 'include', // the tracking host's opt-out cookie
          keepalive: unload,
        }).catch(() => undefined)
        if (r && r.status !== 202) return end() // not recorded for this visitor (any more), or a bad upload
      }
    }
    // The page is going away: no time for CompressionStream, the fetch must start now. Stored (uncompressed) gzip, if
    // it fits the keepalive budget; a bigger rest goes the async way and may be lost.
    // ponytail: an upload still being compressed when the page goes (a few ms after each interval) is lost; queue the
    // uncompressed events and send them here too if that shows in recordings.
    const z = unload && json.length <= UNLOAD && storedGzip(json)
    if (z && z.length <= UNLOAD) void send([z])
    else busy = busy.then(async () => send(parts(await gzip(json))))
  }
  stop = record({
    emit: (e) => {
      // No query string or fragment: the collector strips the upload's URL by the site's rules, but cannot reach into
      // the gzip data, so a token in the query or fragment (password reset, magic link, OAuth implicit flow) would stay
      // in the recording. The player shows paths.
      if (e.type === 4) e.data.href = pageUrl().split(/[?#]/)[0]
      buf.push(e)
    },
    maskAllInputs: true,
    maskTextSelector: data.recordingsText === 'true' ? '[data-adnek-mask]' : '*',
    maskTextClass: 'adnek-mask',
    blockSelector: '[data-adnek-block]',
    blockClass: 'adnek-block',
    slimDOMOptions: 'all',
    recordCanvas: false,
    collectFonts: false,
    sampling: { mousemove: 100, scroll: 150, input: 'last' },
  })
  const timer = setInterval(upload, EVERY)
  upload() // the full snapshot at once: a page left within the first interval is still recorded
  addEventListener('pagehide', () => upload(true))
  addEventListener('visibilitychange', () => document.hidden && upload(true))
  return true
}

export function initRec(): void {
  const script = trackerTag('rec')
  const data = script?.dataset
  if (!data?.recordings) return
  const api = data.api || (script?.src && `${new URL(script.src).origin}/api/event`)
  if (api) startRecorder(data, api, Number(data.site))
}
