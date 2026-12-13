// @vitest-environment jsdom
// adnek('form' | 'media'): the extension's passive events. Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { init } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
const adnek = (...a: unknown[]) =>
  (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)
const sent = () =>
  Promise.all(
    beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.forms = 'true'
  s.dataset.heartbeat = '0'
  document.head.append(s)
})

it('loads the extension for data-forms and sends form and media events, not after 29 idle minutes', async () => {
  vi.useFakeTimers({ now: Date.now(), toFake: ['Date'] })
  init()
  expect(
    document.querySelector('script[src="https://analytics.example.com/adnek-ext.js"]'),
  ).not.toBeNull()
  adnek('form', 'signup', { value: 0, props: { action: 'view' } })
  adnek('media', 'https://vimeo.com/1', { value: 12, props: { action: 'time' } })
  const [, form, video] = await sent()
  expect(form).toMatchObject({ type: 'form', name: 'signup', value: 0, props: { action: 'view' } })
  expect(video).toMatchObject({ type: 'media', name: 'https://vimeo.com/1', value: 12 })
  vi.advanceTimersByTime(30 * 60e3)
  adnek('media', 'https://vimeo.com/1', { value: 13, props: { action: 'time' } })
  adnek('event', 'still-sent')
  expect((await sent()).map((e) => e.type)).toEqual(['event'])
  vi.useRealTimers()
})
