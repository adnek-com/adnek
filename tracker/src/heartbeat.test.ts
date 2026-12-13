// @vitest-environment jsdom
// Heartbeat and client hints. Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { init } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
const sent = () =>
  Promise.all(
    beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
const hints = { platform: 'Windows', platformVersion: '15.0.0', model: '' }

beforeAll(() => {
  vi.useFakeTimers()
  Object.defineProperty(document, 'hidden', { get: () => false, configurable: true })
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(navigator, 'userAgentData', {
    value: { getHighEntropyValues: async () => hints },
    configurable: true,
  })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.hints = 'true'
  document.head.append(s)
  const w = window as unknown as { adnek: ((...a: unknown[]) => void) & { q?: unknown[][] } }
  w.adnek = (...a: unknown[]) => {
    w.adnek.q = w.adnek.q || []
    w.adnek.q.push(a)
  }
  w.adnek('consent', true) // hints only with data-hints and consent before the first pageview
})

it('waits for the client hints and sends them with the pageview', async () => {
  init()
  expect(beacon).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(0)
  const [pv] = await sent()
  expect(pv).toMatchObject({ type: 'pageview', uadata: hints })
})

it('beats only after input, with the running total, backing off', async () => {
  await vi.advanceTimersByTimeAsync(15_000) // no input yet: nothing
  expect(beacon).not.toHaveBeenCalled()
  dispatchEvent(new Event('keydown'))
  await vi.advanceTimersByTimeAsync(30_000) // second beat, 30 s later
  const [b1] = await sent()
  expect(b1).toMatchObject({ type: 'page_engagement', engaged: 45_000 })
  expect(b1.name).toMatch(/^[0-9a-z]+$/)
  expect(Object.keys(b1.props)).toEqual(['scroll']) // no vitals with a heartbeat
  await vi.advanceTimersByTimeAsync(1_000)
  dispatchEvent(new Event('scroll'))
  await vi.advanceTimersByTimeAsync(58_000)
  expect(beacon).not.toHaveBeenCalled() // next beat 60 s after the last one
  await vi.advanceTimersByTimeAsync(1_000)
  const [b2] = await sent()
  expect(b2).toMatchObject({ name: b1.name, engaged: 105_000 })
  await vi.advanceTimersByTimeAsync(600_000) // no input since: silent
  expect(beacon).not.toHaveBeenCalled()
})

it('restarts at the base interval with a new page id on a pageview', async () => {
  history.pushState({}, '', '/next')
  await vi.advanceTimersByTimeAsync(0)
  const [eng, pv] = await sent()
  expect([eng.type, pv.type]).toEqual(['page_engagement', 'pageview'])
  await vi.advanceTimersByTimeAsync(1)
  dispatchEvent(new Event('pointerdown'))
  await vi.advanceTimersByTimeAsync(14_999)
  const [beat] = await sent()
  expect(beat).toMatchObject({
    type: 'page_engagement',
    url: `${location.origin}/next`,
    engaged: 15_000,
  })
  expect(beat.name).not.toBe(eng.name)
})
