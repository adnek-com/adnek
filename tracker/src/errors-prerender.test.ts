// @vitest-environment jsdom
// Exceptions wait for the first pageview: on a prerendered page until activation, also those captured before init().
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { captureException, init } from './index'

it('sends exceptions of a prerendered page after its pageview, on activation', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(document, 'prerendering', { value: true, configurable: true })
  captureException(new Error('before init'))
  init({ site: 7, api: 'https://m.example.com/e', errors: true })
  dispatchEvent(new ErrorEvent('error', { error: new TypeError('while prerendering') }))
  expect(beacon).not.toHaveBeenCalled()
  Object.defineProperty(document, 'prerendering', { value: false, configurable: true })
  document.dispatchEvent(new Event('prerenderingchange'))
  captureException(new RangeError('after'))
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.map((p) => p.props?.message ?? p.type)).toEqual([
    'pageview',
    'before init',
    'while prerendering',
    'after',
  ])
})
