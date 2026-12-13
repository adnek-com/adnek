// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('data-cookieless never stores a visitor id, even after setConsent(true), and removes an old one', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  localStorage.setItem('adnek_vid', '0123456789abcdef') // from a consent before the site switched to cookieless
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.cookieless = 'true'
  document.head.append(s)
  const adnek = (...a: unknown[]) =>
    (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)

  init()
  expect(localStorage.getItem('adnek_vid')).toBeNull()
  adnek('setConsent', true)
  adnek('setUserId', 'u-42')
  adnek('event', 'signup')
  expect(localStorage.length).toBe(0)
  const sent = await Promise.all(
    beacon.mock.calls.map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
  expect(sent.find((p) => p.name === 'signup')).toMatchObject({ consent: false })
  for (const p of sent) expect([p.vid, p.uid]).toEqual([undefined, undefined]) // no user id without consent

  adnek('optout') // the opt-out choice is the one thing remembered
  expect(localStorage.getItem('adnek_ignore')).toBe('1')
})
