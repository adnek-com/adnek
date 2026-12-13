// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('does not hold engagement reports while waiting for consent, so later events still fit the queue', async () => {
  vi.useFakeTimers()
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(document, 'hidden', { get: () => false, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.requireConsent = 'true'
  document.head.append(s)
  const adnek = (...a: unknown[]) =>
    (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)

  init()
  // A visitor ignores the banner for 20 SPA views with input and heartbeats: 21 pageviews wait, no engagement.
  for (let i = 0; i < 20; i++) {
    dispatchEvent(new Event('keydown'))
    await vi.advanceTimersByTimeAsync(20_000)
    history.pushState({}, '', `/view/${i}`)
    await vi.advanceTimersByTimeAsync(0)
  }
  adnek('event', 'signup')
  expect(beacon).not.toHaveBeenCalled()
  adnek('consent', true)
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.filter((p) => p.type === 'page_engagement')).toEqual([])
  expect(sent.filter((p) => p.type === 'pageview')).toHaveLength(21)
  expect(sent[sent.length - 1]).toMatchObject({ type: 'event', name: 'signup', consent: true })
  vi.useRealTimers()
})
