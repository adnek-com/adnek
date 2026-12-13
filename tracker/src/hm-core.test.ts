// @vitest-environment jsdom
// adnek.js and heatmaps: sampled loading of adnek-hm.js and the heatmap command. Separate file: init() runs once.
import { beforeAll, expect, it, vi } from 'vitest'
import { init } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://m.example.com/a.js'
  s.dataset.site = '7'
  s.dataset.heatmaps = '100'
  document.head.append(s)
})

it('loads adnek-hm.js on a sampled page load and sends heatmap batches as events', async () => {
  init()
  expect(document.querySelector('script[src="https://m.example.com/a-hm.js"]')).not.toBeNull()
  const adnek = (window as unknown as { adnek: (...a: unknown[]) => void }).adnek
  adnek('heatmap', { url: `${location.origin}/p`, hm: { w: 1280, c: [['#a', 1, 2, 3, 4]] } })
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent[sent.length - 1]).toMatchObject({
    type: 'heatmap',
    site: 7,
    url: `${location.origin}/p`,
    hm: { w: 1280, c: [['#a', 1, 2, 3, 4]] },
  })
})
