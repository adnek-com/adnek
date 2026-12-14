// @vitest-environment jsdom
// One current page (I-21, I-24): after a virtual pageview every request carries its masked URL and title, not
// location.href and document.title. Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { errors } from './errors'
import { capture } from './hm'
import { init } from './tracker'

type W = { adnek: ((...a: unknown[]) => void) & { e?: unknown[]; x?: (p: object) => void } }
const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
const adnek = (...a: unknown[]) => (window as unknown as W).adnek(...a)
const sent = () =>
  Promise.all(
    beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  history.replaceState({}, '', '/u/anna/workouts/7f3a?token=secret')
  document.title = 'Anna – sprona'
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.spa = 'false'
  s.dataset.errors = 'true'
  s.dataset.release = '2026.12.14'
  document.head.append(s)
  // The app masks its first page before the script runs (queued).
  const w = window as unknown as { adnek: ((...a: unknown[]) => void) & { q?: unknown[][] } }
  w.adnek = (...a: unknown[]) => {
    w.adnek.q = w.adnek.q || []
    w.adnek.q.push(a)
  }
  adnek('pageview', { url: '/workouts/:id', title: 'Workout' })
})

it('sends events, engagement, errors, forms, media and heatmaps with the masked page', async () => {
  init()
  const w = (window as unknown as W).adnek
  errors(w.e as unknown[], w.x as (p: object) => void, '2026.12.14')
  capture(false)
  adnek('event', 'start_timer')
  adnek('form', 'signup', { props: { action: 'view' } })
  adnek('media', 'https://vimeo.com/1', { value: 3, props: { action: 'play' } })
  dispatchEvent(new ErrorEvent('error', { error: new TypeError('boom') }))
  document.body.innerHTML = '<button id="go">Go</button>'
  document.getElementById('go')?.click()
  dispatchEvent(new Event('pagehide')) // engagement and the heatmap batch
  const all = await sent()
  expect(all.map((p) => p.type).sort()).toEqual(
    ['event', 'exception', 'form', 'heatmap', 'media', 'page_engagement', 'pageview'].sort(),
  )
  for (const p of all) {
    expect([p.type, p.url]).toEqual([p.type, 'http://localhost:3000/workouts/:id'])
    expect([p.type, p.title]).toEqual([p.type, 'Workout'])
  }
})

it('moves every later request to the next virtual page, the heatmap batch of the old page first', async () => {
  document.title = 'Bob – sprona'
  document.getElementById('go')?.click()
  adnek('pageview', { url: '/plans/:id', title: 'Plan' })
  adnek('event', 'open_plan')
  document.getElementById('go')?.click() // the heatmap notices the new page: the old page's batch goes out
  const all = await sent()
  const page = (t: string) => all.filter((p) => p.type === t).map((p) => [p.url, p.title])
  expect(page('heatmap')[0]).toEqual(['http://localhost:3000/workouts/:id', 'Workout'])
  expect(page('event')).toEqual([['http://localhost:3000/plans/:id', 'Plan']])
  expect(page('pageview')).toEqual([['http://localhost:3000/plans/:id', 'Plan']])
  expect(all.some((p) => /anna|Bob|secret/.test(JSON.stringify(p)))).toBe(false)
})
