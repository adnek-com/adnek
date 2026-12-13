// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('keeps every SPA navigation when the next one comes before the deferred pageview ran (back right after a click)', async () => {
  vi.useFakeTimers()
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)
  history.replaceState({}, '', '/app/')
  const back = History.prototype.replaceState.bind(history) // the browser's own URL change, not the tracker's wrapper
  init()
  await vi.advanceTimersByTimeAsync(0)
  history.pushState({}, '', '/app/reports')
  await vi.advanceTimersByTimeAsync(0)
  history.pushState({}, '', '/app/settings')
  // Back right away: the browser restores the URL and fires popstate before the deferred pageview ran.
  back({}, '', '/app/reports')
  dispatchEvent(new PopStateEvent('popstate'))
  await vi.advanceTimersByTimeAsync(0)
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  const paths = sent
    .filter((p) => p.type === 'pageview')
    .map((p) => new URL(p.url || 'x:').pathname || p.url)
  expect(sent.filter((p) => p.type === 'pageview')).toHaveLength(4)
  expect(paths.slice(2)).toEqual(['/app/settings', '/app/reports'])
  vi.useRealTimers()
})
