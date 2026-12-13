// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('data-require-consent holds events until adnek("consent", true) and drops them on refusal', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.requireConsent = 'true'
  document.head.append(s)
  const adnek = (...a: unknown[]) =>
    (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)
  // Engaged-time reports (tracking.test.ts) are left out.
  const sent = async () =>
    (
      await Promise.all(
        beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
      )
    ).filter((p) => p.type !== 'page_engagement')

  init()
  adnek('event', 'held')
  expect(beacon).not.toHaveBeenCalled()

  adnek('consent', false) // refusal: the held pageview and event are dropped, nothing is sent
  adnek('event', 'still held')
  expect(beacon).not.toHaveBeenCalled()

  const url = location.href
  history.pushState({}, '', '/later')
  await new Promise((r) => setTimeout(r))
  adnek('consent', true) // consent: what waited goes out with the consent id and its original page
  const vid = localStorage.getItem('adnek_vid')
  expect(vid).toMatch(/^[0-9a-f]{16}$/)
  const [ev, pv, ...rest] = await sent()
  expect(rest).toEqual([])
  expect(ev).toMatchObject({ type: 'event', name: 'still held', url, consent: true, vid })
  expect(pv).toMatchObject({
    type: 'pageview',
    url: `${location.origin}/later`,
    consent: true,
    vid,
  })

  adnek('event', 'after') // with consent stored, events go out at once
  expect(await sent()).toMatchObject([{ name: 'after', consent: true, vid }])

  adnek('consent', false) // withdrawn: nothing is sent any more
  adnek('event', 'withdrawn')
  expect(beacon).not.toHaveBeenCalled()
})
