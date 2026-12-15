// @vitest-environment jsdom
// @vitest-environment-options {"url": "https://www.example.com/a"}
// adnek('set', props, {scope}): sticky props merged into later requests. Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { init } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
type Cmd = ((...a: unknown[]) => void) & { q?: unknown[][] }
const adnek = (...a: unknown[]) => (window as unknown as { adnek: Cmd }).adnek(...a)
const tick = () => new Promise((r) => setTimeout(r))
const sent = async () =>
  (
    await Promise.all(
      beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
    )
  )
    .filter((p) => p.type !== 'page_engagement')
    .map((p) => [p.name || new URL(p.url).pathname, p.props])

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)
  // Calls before the tracker loaded wait in the snippet's queue: they apply to the first pageview.
  const q: Cmd = (...a) => q.q?.push(a)
  q.q = [
    ['set', { plan: 'pro' }],
    ['set', { group: 'blog' }, { scope: 'page' }],
  ]
  ;(window as unknown as { adnek: Cmd }).adnek = q
})

it('merges visit and page props into the first pageview and the events of its page', async () => {
  init()
  adnek('event', 'signup', { props: { plan: 'trial', step: 2 } }) // the event's own props win
  expect(await sent()).toEqual([
    ['/a', { plan: 'pro', group: 'blog' }],
    ['signup', { plan: 'trial', step: '2', group: 'blog' }],
  ])
})

it('drops page props on the next page and keeps visit props until cleared', async () => {
  history.pushState({}, '', '/b')
  await tick()
  adnek('set', { group: 'docs' }, { scope: 'page' }) // after the pageview: the rest of this page
  adnek('event', 'x')
  adnek('set', { plan: null }) // null clears
  adnek('event', 'y')
  history.pushState({}, '', '/c')
  adnek('set', { group: 'shop' }, { scope: 'page' }) // the router renders before the SPA pageview goes out
  await tick()
  history.pushState({}, '', '/d')
  await tick()
  expect(await sent()).toEqual([
    ['/b', { plan: 'pro' }],
    ['x', { plan: 'pro', group: 'docs' }],
    ['y', { group: 'docs' }],
    ['/c', { group: 'shop' }],
    ['/d', undefined],
  ])
})
