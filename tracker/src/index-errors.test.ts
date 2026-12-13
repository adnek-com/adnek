// @vitest-environment jsdom
// The npm package with errors: true: capture bundled, without adnek-errors.js, captureException() queued before init().
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { captureException, init } from './index'

it('captures uncaught errors and captureException() calls with release and env', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  captureException(new Error('before init'), { props: { area: 'boot' } })
  init({
    site: 7,
    api: 'https://m.example.com/e',
    errors: true,
    release: 'v1.2.3',
    env: 'production',
  })
  expect(document.querySelector('script')).toBeNull() // capture is bundled, no adnek-errors.js
  dispatchEvent(new ErrorEvent('error', { error: new TypeError('uncaught') }))
  captureException(new RangeError('later'), { handled: false })
  const sent = (
    await Promise.all(beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())))
  ).filter((p) => p.type === 'exception')
  expect(sent.map((p) => [p.name, p.props.message, p.props.fatal])).toEqual([
    ['Error', 'before init', '0'],
    ['TypeError', 'uncaught', '1'],
    ['RangeError', 'later', '1'],
  ])
  expect(sent[0]).toMatchObject({ release: 'v1.2.3', env: 'production', props: { area: 'boot' } })
})
