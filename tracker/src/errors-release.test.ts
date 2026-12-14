// @vitest-environment jsdom
// data-release and data-env on the tracker's own tag (I-28), also when another script[data-site] comes first (another
// vendor's snippet uses the same attribute). Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { initErrors } from './errors'
import { init } from './tracker'

const current = (s: HTMLScriptElement | null) =>
  Object.defineProperty(document, 'currentScript', { value: s, configurable: true })

it('reads data-release and data-env from the tag adnek-errors.js was loaded for', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const other = document.createElement('script')
  other.src = 'https://cdn.example.net/script.js'
  other.dataset.site = 'ABCDEFG'
  document.head.append(other)
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js?v=2'
  s.dataset.site = '7'
  s.dataset.errors = 'true'
  s.dataset.release = '2026.12.14+3f9a1c2'
  s.dataset.env = 'Production'
  document.head.append(s)
  current(s)
  init()
  const loaded = document.querySelector<HTMLScriptElement>(
    'script[src="https://analytics.example.com/adnek-errors.js?v=2"]',
  )
  expect(loaded).not.toBeNull()
  current(loaded) // adnek-errors.js runs
  initErrors()
  current(null)
  dispatchEvent(new ErrorEvent('error', { error: new TypeError('boom') }))
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.find((p) => p.type === 'exception')).toMatchObject({
    release: '2026.12.14+3f9a1c2',
    env: 'production',
  })
})
