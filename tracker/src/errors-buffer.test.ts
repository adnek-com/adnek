// @vitest-environment jsdom
// The early error buffer of adnek.js: error events without an error do not take its slots before adnek-errors.js loads.
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { initErrors } from './errors'
import { init } from './tracker'

it('keeps slots for real errors after Script errors and an error loop', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.errors = 'true'
  document.head.append(s)
  init()
  for (let i = 0; i < 20; i++) dispatchEvent(new ErrorEvent('error', { message: 'Script error.' }))
  const loop = new TypeError('loop')
  for (let i = 0; i < 20; i++) dispatchEvent(new ErrorEvent('error', { error: loop }))
  dispatchEvent(new ErrorEvent('error', { error: new RangeError('later') }))
  initErrors()
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.filter((p) => p.type === 'exception').map((p) => p.props.message)).toEqual([
    'loop',
    'later',
  ])
})
