// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it("adnek('requireConsent') queued before load holds events until adnek('setConsent', true)", async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)
  const w = window as unknown as { adnek: ((...a: unknown[]) => void) & { q?: unknown[][] } }
  w.adnek = (...a: unknown[]) => {
    w.adnek.q = w.adnek.q || []
    w.adnek.q.push(a)
  }
  w.adnek('requireConsent') // the snippet queues this before adnek.js runs

  init()
  expect(beacon).not.toHaveBeenCalled() // the first pageview waits

  w.adnek('setConsent', true)
  const [pv] = await Promise.all(
    beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(pv).toMatchObject({ type: 'pageview', consent: true })

  w.adnek('setConsent', false) // withdrawn: held again
  w.adnek('event', 'x')
  expect(beacon).not.toHaveBeenCalled()
})
