// @vitest-environment jsdom
// Tracking extensions. Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { init } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
const adnek = (...a: unknown[]) =>
  (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)
const sent = () =>
  Promise.all(
    beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
let hidden = false

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(document, 'hidden', { get: () => hidden, configurable: true })
  localStorage.setItem('adnek_vid', '1111111111111111') // an earlier consent on this domain
  const now = Math.floor(Date.now() / 1e3).toString(36)
  history.replaceState({}, '', `/landing?a=1&adnek_xd=abcdefabcdefabcd.${now}#top`)
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.crossDomain = 'shop.example blog.example'
  s.dataset.vitals = 'true'
  document.head.append(s)
  // The CMP reports the stored consent on every page load (queued before the script loaded).
  const w = window as unknown as { adnek: ((...a: unknown[]) => void) & { q?: unknown[][] } }
  w.adnek = (...a: unknown[]) => {
    w.adnek.q = w.adnek.q || []
    w.adnek.q.push(a)
  }
  w.adnek('consent', true)
})

it('adopts a fresh cross-domain id and removes the parameter before the first pageview', async () => {
  vi.useFakeTimers({ now: Date.now(), toFake: ['Date'] })
  init()
  expect(location.search).toBe('?a=1')
  expect(location.hash).toBe('#top')
  expect(localStorage.getItem('adnek_vid')).toBe('abcdefabcdefabcd')
  const [pv] = await sent()
  expect(pv).toMatchObject({ type: 'pageview', vid: 'abcdefabcdefabcd', consent: true })
  expect(pv.url).not.toContain('adnek_xd')
  // The extension is loaded from the tracker's origin.
  expect(
    document.querySelector('script[src="https://analytics.example.com/adnek-ext.js"]'),
  ).not.toBeNull()
})

it('sends site searches, content events and the user id', async () => {
  adnek('setUserId', 'u-42')
  adnek('search', 'red mug', 'Kitchen', 0)
  adnek('search', '')
  adnek('content', 'impression', 'Hero', 'sale.jpg', '/sale')
  adnek('content', 'bogus', 'Hero')
  adnek('setUserId', null)
  adnek('event', 'anon')
  const [search, content, anon, ...rest] = await sent()
  expect(rest).toEqual([])
  expect(search).toMatchObject({
    type: 'search',
    uid: 'u-42',
    props: { search: 'red mug', search_cat: 'Kitchen', search_count: '0' },
  })
  expect(content).toMatchObject({
    type: 'content_impression',
    props: { content_name: 'Hero', content_piece: 'sale.jpg', content_target: '/sale' },
  })
  expect(anon.uid).toBeUndefined()
})

it('reports engaged time and the Web Vitals once when the page is hidden', async () => {
  const page = location.href.split('#')[0]
  adnek('vitals', { lcp: 2100.4, cls: 0.05 })
  vi.advanceTimersByTime(5000)
  hidden = true
  document.dispatchEvent(new Event('visibilitychange'))
  dispatchEvent(new Event('visibilitychange'))
  const [eng, ...rest] = await sent()
  expect(rest).toEqual([])
  expect(eng).toMatchObject({
    type: 'page_engagement',
    url: page,
    props: { lcp: '2100.4', cls: '0.05' },
  })
  expect(eng.engaged).toBeGreaterThanOrEqual(5000)

  // Visible again, then an SPA navigation: the previous page reports its total so far (same page id, the server
  // keeps the max), without vitals.
  hidden = false
  dispatchEvent(new Event('visibilitychange'))
  vi.advanceTimersByTime(3000)
  history.pushState({}, '', '/next')
  await new Promise((r) => setTimeout(r))
  const [eng2, pv] = await sent()
  expect(eng2).toMatchObject({ type: 'page_engagement', url: page, name: eng.name })
  expect(eng2.engaged).toBe(eng.engaged + 3000)
  expect(Object.keys(eng2.props)).toEqual(['scroll']) // no vitals (scroll depth: scroll.test.ts)
  expect(pv).toMatchObject({ type: 'pageview', url: `${location.origin}/next` })
  vi.useRealTimers()
})

it('does not count links to the other domains of the site as outlinks', async () => {
  const a = document.createElement('a')
  a.href = 'https://www.shop.example/cart'
  a.addEventListener('click', (e) => e.preventDefault())
  document.body.append(a)
  a.click()
  a.href = 'https://elsewhere.example/'
  a.click()
  expect((await sent()).map((p) => [p.type, p.name])).toEqual([
    ['outlink', 'https://elsewhere.example/'],
  ])
})
