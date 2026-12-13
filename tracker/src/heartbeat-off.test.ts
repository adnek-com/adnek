// @vitest-environment jsdom
// data-heartbeat="0" (Behavior feature off): no scroll depth. Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('sends no scroll depth without the heartbeat', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.heartbeat = '0'
  document.head.append(s)
  init()
  await new Promise((r) => setTimeout(r, 5))
  dispatchEvent(new Event('pagehide'))
  const [pv, eng] = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(pv.type).toBe('pageview')
  expect(eng).toMatchObject({ type: 'page_engagement' })
  expect(eng.props).toBeUndefined()
})
