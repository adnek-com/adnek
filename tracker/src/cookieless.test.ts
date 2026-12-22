// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('data-cookieless reads and stores nothing on the device, whatever the page calls', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const hints = vi.fn(async () => ({ platformVersion: '15.0.0' }))
  Object.defineProperty(navigator, 'userAgentData', {
    value: { getHighEntropyValues: hints },
    configurable: true,
  })
  const fetchMock = vi.fn(() => Promise.resolve(new Response(null, { status: 204 })))
  vi.stubGlobal('fetch', fetchMock)
  localStorage.setItem('adnek_vid', '0123456789abcdef') // from a consent before the site switched to cookieless
  const access = [
    vi.spyOn(Storage.prototype, 'getItem'),
    vi.spyOn(Storage.prototype, 'setItem'),
    vi.spyOn(Storage.prototype, 'removeItem'),
    vi.spyOn(Document.prototype, 'cookie', 'get'),
    vi.spyOn(Document.prototype, 'cookie', 'set'),
  ]
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.cookieless = 'true'
  s.dataset.hints = 'true' // never in cookieless mode
  s.dataset.cookieDomain = 'example.com'
  document.head.append(s)
  const adnek = (...a: unknown[]) =>
    (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)

  init()
  adnek('setConsent', true)
  adnek('setUserId', 'u-42')
  adnek('event', 'signup')
  adnek('consent', false)
  adnek('optout') // the tracking host stores the opt-out (a cookie of its own); the page stores nothing
  for (const spy of access) expect(spy).not.toHaveBeenCalled()
  expect(hints).not.toHaveBeenCalled()
  expect(fetchMock).toHaveBeenCalledWith(
    new URL('https://analytics.example.com/api/optout?site=7'),
    expect.objectContaining({ credentials: 'include' }),
  )

  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.map((p) => p.type)).toEqual(['pageview', 'event'])
  for (const p of sent)
    expect([p.consent, p.vid, p.uid, p.screen, p.lang, p.uadata]).toEqual([
      false,
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
    ])
  vi.unstubAllGlobals()
})
