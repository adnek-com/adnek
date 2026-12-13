// @vitest-environment jsdom
// Exceptions are analytics events: with data-require-consent a refusal drops the held ones (errors-consent.test.ts
// covers consent). Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { initErrors } from './errors'
import { init } from './tracker'

it('exception held without consent is dropped on refusal', async () => {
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
  adnek('exception', new Error('before refusal'))
  adnek('consent', false)
  adnek('consent', true) // a later consent finds nothing held
  expect(beacon).not.toHaveBeenCalled()
})
