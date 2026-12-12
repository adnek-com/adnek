// @vitest-environment jsdom
// One init per file (it patches history and adds listeners), so these tests run in order
// against shared state.
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { init } from './tracker'

const API = 'https://analytics.example.com/api/event'
const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
type adnek = (...args: unknown[]) => void
const adnek: adnek = (...args) => (window as unknown as { adnek: adnek }).adnek(...args)

// Returns the payloads sent since the last call.
async function sent() {
  const calls = beacon.mock.calls.slice()
  beacon.mockClear()
  for (const [url] of calls) expect(url).toBe(API)
  const all = await Promise.all(calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())))
  return all.filter((p) => p.type !== 'page_engagement') // engaged time: tracking.test.ts
}

function click(href: string, button = 0) {
  const a = document.createElement('a')
  a.href = href
  a.textContent = 'link'
  a.addEventListener(button ? 'auxclick' : 'click', (e) => e.preventDefault())
  document.body.append(a)
  a.dispatchEvent(
    new MouseEvent(button ? 'auxclick' : 'click', { bubbles: true, cancelable: true, button }),
  )
  a.remove()
}

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  document.title = 'Home'
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)
  // Snippet stub with a call queued before the script loaded.
  const w = window as unknown as { adnek: adnek & { q?: unknown[] } }
  w.adnek = (...args: unknown[]) => {
    w.adnek.q = w.adnek.q || []
    w.adnek.q.push(args)
  }
  w.adnek('event', 'early')
})

describe('tracker', () => {
  it('replays the queue, then sends the initial pageview per wire format', async () => {
    init() // here, not in beforeAll: vitest clears mock calls before each test
    const [early, pv, ...rest] = await sent()
    expect(rest).toEqual([])
    expect(early).toMatchObject({ site: 7, type: 'event', name: 'early' })
    expect(pv).toEqual({
      site: 7,
      type: 'pageview',
      url: location.href,
      title: 'Home',
      screen: `${screen.width}x${screen.height}`,
      lang: navigator.language,
      consent: false,
    })
  })

  it('tracks SPA navigations once per URL, ignoring fragments', async () => {
    history.pushState({}, '', '/a?x=1')
    history.replaceState({}, '', '/a?x=1')
    history.pushState({}, '', '/a?x=1#section')
    window.dispatchEvent(new PopStateEvent('popstate'))
    history.pushState({}, '', '/b')
    expect((await sent()).map((p) => [p.type, new URL(p.url).pathname])).toEqual([
      ['pageview', '/a'],
      ['pageview', '/b'],
    ])
  })

  it('tracks outlinks and downloads, not internal links or right-clicks', async () => {
    click('https://other.example/x')
    click('/files/a.pdf')
    click('/internal')
    click('https://other.example/middle', 1)
    click('https://other.example/right', 2)
    expect((await sent()).map((p) => [p.type, p.name])).toEqual([
      ['outlink', 'https://other.example/x'],
      ['download', `${location.origin}/files/a.pdf`],
      ['outlink', 'https://other.example/middle'],
    ])
  })

  it('sends custom events with value and cleaned props, ignores invalid calls', async () => {
    adnek('event', 'signup', { value: 1.5, props: { plan: 'pro', 'bad key': 1 } })
    adnek('event', '')
    adnek('event', 'x', { value: Number.NaN })
    adnek('bogus')
    const hostile = {
      get props(): never {
        throw new Error('boom')
      },
    }
    expect(() => adnek('event', 'y', hostile)).not.toThrow()
    const [signup, x, ...rest] = await sent()
    expect(rest).toEqual([])
    expect(signup).toMatchObject({ name: 'signup', value: 1.5, props: { plan: 'pro' } })
    expect(x.value).toBeUndefined()
  })

  it('keeps a persistent visitor id only with consent', async () => {
    adnek('consent', true)
    const vid = localStorage.getItem('adnek_vid')
    expect(vid).toMatch(/^[0-9a-f]{16}$/)
    adnek('consent', true)
    expect(localStorage.getItem('adnek_vid')).toBe(vid)
    adnek('event', 'with')
    adnek('consent', false)
    expect(localStorage.getItem('adnek_vid')).toBeNull()
    adnek('event', 'without')
    const [withC, withoutC] = await sent()
    expect(withC).toMatchObject({ consent: true, vid })
    expect(withoutC.consent).toBe(false)
    expect(withoutC.vid).toBeUndefined()
  })

  it('sends nothing when opted out', async () => {
    localStorage.setItem('adnek_ignore', '1')
    adnek('pageview')
    adnek('event', 'x')
    expect(await sent()).toEqual([])
    localStorage.removeItem('adnek_ignore')
  })

  it('opts out and back in via adnek("optout") / adnek("optin")', async () => {
    adnek('consent', true)
    adnek('optout')
    expect(localStorage.getItem('adnek_ignore')).toBe('1')
    expect(localStorage.getItem('adnek_vid')).toBeNull()
    adnek('event', 'x')
    expect(await sent()).toEqual([])
    adnek('optin')
    expect(localStorage.getItem('adnek_ignore')).toBeNull()
    adnek('event', 'y')
    expect((await sent()).map((p) => p.name)).toEqual(['y'])
  })

  it('falls back to fetch keepalive when sendBeacon refuses', () => {
    const fetchMock = vi.fn(() => Promise.resolve(new Response(null, { status: 202 })))
    vi.stubGlobal('fetch', fetchMock)
    beacon.mockReturnValueOnce(false)
    adnek('event', 'fallback')
    expect(fetchMock).toHaveBeenCalledWith(
      API,
      expect.objectContaining({ method: 'POST', keepalive: true, credentials: 'omit' }),
    )
    vi.unstubAllGlobals()
    beacon.mockClear()
  })

  it('ignores a second load of the script', async () => {
    init()
    expect(await sent()).toEqual([])
  })
})
