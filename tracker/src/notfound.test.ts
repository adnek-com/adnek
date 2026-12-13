// @vitest-environment jsdom
// Separate file: init() runs once per file.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('marks the first pageview of a data-404 page and adnek("notfound") pageviews with status 404', async () => {
  const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset['404'] = 'true'
  document.head.append(s)
  // Engaged-time reports (tracking.test.ts) are left out.
  const sent = async () =>
    (
      await Promise.all(
        beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
      )
    ).filter((p) => p.type !== 'page_engagement')

  init()
  expect(await sent()).toMatchObject([{ type: 'pageview', props: { status: '404' } }])

  history.pushState({}, '', '/next') // later navigations are normal pageviews
  await new Promise((r) => setTimeout(r))
  const [next] = await sent()
  expect(next.type).toBe('pageview')
  expect(next.props).toBeUndefined()

  const adnek = (window as unknown as { adnek: (...a: unknown[]) => void }).adnek
  adnek('notfound')
  expect(await sent()).toMatchObject([{ type: 'pageview', props: { status: '404' } }])
})
