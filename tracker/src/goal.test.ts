// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('adnek("goal", id, revenue) sends the event goal:<id> that manual goals count', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)
  const sent = async () =>
    (
      await Promise.all(
        beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
      )
    ).filter((p) => p.type === 'event')

  init()
  const adnek = (window as unknown as { adnek: (...a: unknown[]) => void }).adnek
  adnek('goal', 3, 9.5)
  adnek('goal', '12')
  adnek('goal', 'x') // not a goal id: ignored
  adnek('goal', 0)
  const events = await sent()
  expect(events).toMatchObject([
    { type: 'event', name: 'goal:3', value: 9.5 },
    { type: 'event', name: 'goal:12' },
  ])
  expect(events[1].value).toBeUndefined()
})
