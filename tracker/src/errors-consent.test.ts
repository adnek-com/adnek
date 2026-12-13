// @vitest-environment jsdom
// Exceptions are analytics events: with data-require-consent they wait for consent and a refusal drops them.
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { initErrors } from './errors'
import { init } from './tracker'

it('holds exceptions until consent', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.errors = 'true'
  s.dataset.requireConsent = 'true'
  document.head.append(s)
  const adnek = (...a: unknown[]) =>
    (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)
  init()
  initErrors()
  adnek('exception', new Error('before consent'))
  expect(beacon).not.toHaveBeenCalled()
  adnek('consent', true)
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.map((p) => p.type)).toEqual(['pageview', 'exception'])
  expect(sent[1]).toMatchObject({ consent: true, props: { message: 'before consent' } })
})
