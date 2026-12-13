// Media analytics (the media feature, data-media="true"), part of adnek-ext.js: HTML5 <video> and <audio>, YouTube and
// Vimeo embeds (their postMessage player APIs; no script is loaded). Per media and page load: an impression (half of
// it in view, or its first play), the first play, progress at 25, 50, 75 and 100 % of its length, and the time
// watched so far whenever the page is hidden or the media removed. Every event repeats the time watched (value,
// seconds; reports keep the largest per media and page load, mid) and the length, kind, title, pauses and seeks.
// Media inside [data-adnek-ignore] are skipped.
// ponytail: a YouTube embed without enablejsapi=1 is reloaded once with it (needed for its events); a seek is counted
// for YouTube only while playing (its API reports no seek), and playback faster than 1.5x with sparse updates counts
// as seeking, not watched time.

type Cmd = (...a: unknown[]) => void
type M = {
  n: string // the media: its URL (HTML5 without query), youtube.com/watch?v=… or vimeo.com/…
  k: string // video, audio, youtube or vimeo
  t: string
  mid: string
  len: number
  w: number // seconds watched
  pos: number
  at: number // time of pos
  on?: boolean // playing
  imp?: boolean
  play?: boolean
  q: number // the last quartile sent
  p: number // pauses
  sk: number // seeks
  d?: boolean // watched since the last event
}

const IGN = '[data-adnek-ignore]'
const SEL =
  'video,audio,iframe[src*="youtube.com/embed/"],iframe[src*="youtube-nocookie.com/embed/"],iframe[src*="player.vimeo.com/video/"]'
// YouTube player states other than 1 (playing).
const YT: Record<number, string> = { 0: 'end', 2: 'pause', 3: 'wait' }
const page = () => location.href.split(/[?#]/)[0]

export function media(cmd: Cmd): void {
  const all = new Map<Element, M>()
  const players = new WeakMap<object, (d: Record<string, unknown>) => void>()
  let seq = 0
  const io = new IntersectionObserver(
    (es) => {
      for (const e of es) {
        const m = all.get(e.target)
        if (m && e.isIntersecting) imp(m)
      }
    },
    { threshold: 0.5 },
  )
  const send = (m: M, action: string, progress?: number) => {
    m.d = false
    cmd('media', m.n, {
      value: Math.round(m.w),
      props: {
        action,
        progress,
        kind: m.k,
        title: m.t || undefined,
        length: m.len ? Math.round(m.len) : undefined,
        mid: m.mid,
        pauses: m.p,
        seeks: m.sk,
      },
    })
  }
  const imp = (m: M) => {
    if (!m.imp) {
      m.imp = true
      send(m, 'impression')
    }
  }
  // One state change or position update of a player: pos and dur in seconds, ev play, pause, end, seek, wait
  // (buffering: stopped, no pause) or ''.
  const upd = (m: M, pos: number, dur: number, ev = '') => {
    const now = Date.now()
    if (dur > 0 && dur < Infinity) m.len = dur // live streams have no length
    if (m.on) {
      const d = pos - m.pos
      if (d >= 0 && Math.abs(d - (now - m.at) / 1e3) < 2) {
        m.w += d
        m.d ||= d > 0
      } else if (m.k === 'youtube' && ev === '') m.sk++
    }
    m.pos = pos
    m.at = now
    if (ev === 'play') {
      m.on = true
      imp(m)
      if (!m.play) {
        m.play = true
        send(m, 'play')
      }
    } else if (ev === 'pause' || ev === 'end' || ev === 'wait') {
      m.on = false
      if (ev === 'pause' && !(m.len && pos >= m.len - 1)) m.p++ // a pause at the end is the end
    } else if (ev === 'seek') m.sk++
    if (m.play && m.len && (m.on || ev === 'end')) {
      const p = ev === 'end' ? 100 : Math.min(100, Math.floor((pos / m.len) * 4) * 25)
      while (m.q < p) {
        m.q += 25
        send(m, 'progress', m.q)
      }
    }
  }
  const add = (el: Element, n: string, k: string, t: string) => {
    const m: M = {
      n,
      k,
      t: t.slice(0, 256),
      mid: (Date.now() + ++seq).toString(36),
      len: 0,
      w: 0,
      pos: 0,
      at: 0,
      q: 0,
      p: 0,
      sk: 0,
    }
    all.set(el, m)
    io.observe(el)
    return m
  }
  const html5 = (el: HTMLMediaElement) => {
    const src = () =>
      el.getAttribute('data-adnek-media') ||
      (el.currentSrc || el.src).replace(/^blob:.*/, '').split(/[?#]/)[0] ||
      page()
    const m = add(
      el,
      src(),
      el.tagName === 'AUDIO' ? 'audio' : 'video',
      el.title || el.getAttribute('aria-label') || '',
    )
    for (const [t, ev] of [
      ['play', 'play'],
      ['pause', 'pause'],
      ['seeked', 'seek'],
      ['ended', 'end'],
      ['timeupdate', ''],
    ])
      el.addEventListener(t, () => {
        m.n = src() // the source is known once loading started
        upd(m, el.currentTime, el.duration, ev)
      })
  }
  const frame = (f: HTMLIFrameElement) => {
    const u = new URL(f.src)
    const id = u.pathname.split('/')[2] || ''
    const post = (msg: unknown) => f.contentWindow?.postMessage(msg, u.origin)
    if (/vimeo/.test(u.host)) {
      const m = add(f, `https://vimeo.com/${id}`, 'vimeo', f.title)
      const ev: Record<string, string> = {
        play: 'play',
        pause: 'pause',
        ended: 'end',
        seeked: 'seek',
        timeupdate: '',
      }
      players.set(f.contentWindow as object, (d) => {
        const x = (d.data || {}) as Record<string, number>
        if (d.event === 'ready' || d.method === 'ping')
          for (const e in ev) post({ method: 'addEventListener', value: e })
        else if (typeof d.event === 'string' && d.event in ev)
          upd(m, x.seconds ?? m.pos, x.duration, ev[d.event])
      })
      post({ method: 'ping' }) // an already loaded player answers the ping, a loading one sends ready
      return
    }
    if (u.searchParams.get('enablejsapi') !== '1') {
      u.searchParams.set('enablejsapi', '1')
      f.src = u.href
    }
    const m = add(f, `https://www.youtube.com/watch?v=${id}`, 'youtube', f.title)
    players.set(f.contentWindow as object, (d) => {
      const i = (d.event === 'onStateChange' ? { playerState: d.info } : d.info || {}) as Record<
        string,
        never
      >
      const title = (i.videoData as { title?: string } | undefined)?.title
      if (title) m.t = String(title).slice(0, 256)
      const s = i.playerState as number | undefined
      const ev = s === 1 ? (m.on ? '' : 'play') : YT[s as number] || ''
      upd(m, i.currentTime ?? m.pos, i.duration ?? m.len, ev)
    })
    const listen = () => post('{"event":"listening","id":1,"channel":"widget"}')
    f.addEventListener('load', listen)
    listen()
  }
  addEventListener('message', (e) => {
    const h = e.source && players.get(e.source)
    if (!h) return
    try {
      h(typeof e.data === 'string' ? JSON.parse(e.data) : e.data)
    } catch {
      // not a player message
    }
  })
  addEventListener('visibilitychange', () => {
    if (document.hidden) for (const m of all.values()) if (m.d) send(m, 'time')
  })

  let pending = false
  const scan = () => {
    pending = false
    for (const el of document.querySelectorAll(SEL))
      if (!all.has(el) && !el.closest(IGN))
        el.tagName === 'IFRAME' ? frame(el as HTMLIFrameElement) : html5(el as HTMLMediaElement)
    // Media removed (SPA navigation): their time watched goes out now.
    for (const [el, m] of all) {
      if (!el.isConnected) {
        if (m.d) send(m, 'time')
        all.delete(el)
      }
    }
  }
  scan()
  new MutationObserver(() => {
    if (!pending) pending = !!setTimeout(scan, 500)
  }).observe(document.documentElement, { childList: true, subtree: true })
}
