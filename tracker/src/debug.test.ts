// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import { debug } from './ext'
import { init } from './tracker'

// data-debug="true": adnek.js keeps its requests for adnek-ext.js, which sends them to ?adnek_debug=1 and logs their
// fate (X-Adnek-Drop).
it('logs why the collector dropped an event in debug mode', async () => {
  const beacon = vi.fn(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const fetchMock = vi.fn(() =>
    Promise.resolve(new Response(null, { status: 202, headers: { 'X-Adnek-Drop': 'dnt' } })),
  )
  vi.stubGlobal('fetch', fetchMock)
  const info = vi.spyOn(console, 'info').mockImplementation(() => {})
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.debug = 'true'
  document.head.append(s)
  init()
  const w = window as unknown as { adnek: ((...a: unknown[]) => void) & { d?: unknown[][] } }
  await vi.waitFor(() => expect(w.adnek.d?.length).toBe(1)) // the pageview waits for the extension
  expect(document.querySelector('script[src$="adnek-ext.js"]')).not.toBeNull()
  debug(w.adnek.d ?? [])
  await vi.waitFor(() => expect(info).toHaveBeenCalledWith('adnek:', 'pageview', 'dnt'))
  w.adnek('event', 'later')
  await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
  expect(beacon).not.toHaveBeenCalled()
  expect(fetchMock).toHaveBeenCalledWith(
    'https://analytics.example.com/api/event?adnek_debug=1',
    expect.objectContaining({ method: 'POST' }),
  )
})
