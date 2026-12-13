// @vitest-environment jsdom
// @vitest-environment-options {"url": "https://www.example.com/start"}
// data-domains, data-spa-query, data-exclude and data-cookie-domain. Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { init, linkType } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
const adnek = (...a: unknown[]) =>
  (window as unknown as { adnek: (...a: unknown[]) => void }).adnek(...a)
const tick = () => new Promise((r) => setTimeout(r))
const sent = async () =>
  (
    await Promise.all(
      beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
    )
  ).filter((p) => p.type !== 'page_engagement')
const link = (href: string) => {
  const a = document.createElement('a')
  a.href = href
  return a
}

beforeAll(() => {
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  const s = document.createElement('script')
  s.src = 'https://analytics.example.com/adnek.js'
  s.dataset.site = '7'
  s.dataset.domains = 'example.com'
  s.dataset.spaQuery = 'ignore tab'
  s.dataset.exclude = '/admin/* /account'
  s.dataset.cookieDomain = 'example.com'
  document.head.append(s)
})

it('counts links to sibling subdomains of data-domains as internal, others as outlinks', () => {
  expect(linkType(link('https://app.example.com/login'), ['example.com'])).toBeUndefined()
  expect(linkType(link('https://example.com/'), ['example.com'])).toBeUndefined()
  expect(linkType(link('https://app.example.com/login'))).toBe('outlink')
  expect(linkType(link('https://notexample.com/'), ['example.com'])).toBe('outlink')
  expect(linkType(link('https://app.example.com/a.pdf'), ['example.com'])).toBe('download')
})

it('ignores query-only SPA changes except for the listed keys', async () => {
  init()
  expect((await sent()).map((p) => p.type)).toEqual(['pageview'])
  history.replaceState({}, '', '/start?q=r')
  await tick()
  history.replaceState({}, '', '/start?q=ru&page=2')
  await tick()
  expect(await sent()).toEqual([])
  history.pushState({}, '', '/start?q=ru&tab=plans') // a listed key
  await tick()
  history.pushState({}, '', '/next?q=x') // another path
  await tick()
  expect((await sent()).map((p) => new URL(p.url).pathname + new URL(p.url).search)).toEqual([
    '/start?q=ru&tab=plans',
    '/next?q=x',
  ])
})

it('sends nothing from excluded paths', async () => {
  history.pushState({}, '', '/admin/users/7')
  await tick()
  adnek('event', 'admin_click')
  history.pushState({}, '', '/account')
  await tick()
  history.pushState({}, '', '/accounts') // not matched: the pattern is the whole path
  await tick()
  expect((await sent()).map((p) => [p.type, new URL(p.url).pathname])).toEqual([
    ['pageview', '/accounts'],
  ])
})

it('stores the consent id as a cookie on data-cookie-domain, shared by the subdomains', async () => {
  adnek('consent', true)
  const vid = /adnek_vid=(\w+)/.exec(document.cookie)?.[1]
  expect(vid).toMatch(/^[0-9a-f]{16}$/)
  expect(localStorage.length).toBe(0)
  adnek('event', 'e')
  expect(await sent()).toMatchObject([{ name: 'e', consent: true, vid }])
  adnek('consent', false)
  expect(document.cookie).not.toContain('adnek_vid')
})
