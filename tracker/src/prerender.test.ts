// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('defers the first pageview of a prerendered page to activation and caps the referrer', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(document, 'prerendering', { value: true, configurable: true })
  Object.defineProperty(document, 'referrer', {
    value: `https://shop.example/search?q=${'x'.repeat(3000)}`,
    configurable: true,
  })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)

  init()
  expect(beacon).not.toHaveBeenCalled()

  Object.defineProperty(document, 'prerendering', { value: false, configurable: true })
  document.dispatchEvent(new Event('prerenderingchange'))
  expect(beacon).toHaveBeenCalledTimes(1)
  const body = JSON.parse(await (beacon.mock.calls[0][1] as Blob).text())
  expect(body.type).toBe('pageview')
  expect(body.ref).toHaveLength(2048)
})
