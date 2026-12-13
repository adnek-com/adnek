// @vitest-environment jsdom
// Scroll depth with page_engagement (props.scroll). Separate file: init() runs once per file.
import { beforeAll, expect, it, vi } from 'vitest'
import { init } from './tracker'

const beacon = vi.fn<(url: string | URL, data?: BodyInit | null) => boolean>(() => true)
const sent = () =>
  Promise.all(
    beacon.mock.calls.splice(0).map(async ([, b]) => JSON.parse(await (b as Blob).text())),
  )
let hidden = false
// A 4000 px document in an 800 px viewport.
const scrollTo = (y: number) => {
  Object.defineProperty(window, 'scrollY', { value: y, configurable: true })
  dispatchEvent(new Event('scroll'))
}
const hide = () => {
  hidden = true
  dispatchEvent(new Event('visibilitychange'))
  hidden = false
  dispatchEvent(new Event('visibilitychange'))
}

beforeAll(() => {
  vi.useFakeTimers()
  Object.defineProperty(document, 'hidden', { get: () => hidden, configurable: true })
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(window, 'innerHeight', { value: 800, configurable: true })
  Object.defineProperty(document.documentElement, 'scrollHeight', {
    value: 4000,
    configurable: true,
  })
  const s = document.createElement('script')
  s.src = 'https://m.example.com/a.js'
  s.dataset.site = '7'
  s.dataset.vitals = 'true'
  document.head.append(s)
})

it('loads the extension next to an aliased script', () => {
  init()
  expect(document.querySelector('script[src="https://m.example.com/a-ext.js"]')).not.toBeNull()
})

it('sends the deepest scroll position of the page, not the current one', async () => {
  scrollTo(0)
  vi.advanceTimersByTime(1000)
  hide() // only the viewport seen: 800 / 4000
  scrollTo(2200) // 75 %
  scrollTo(1000) // back up: still 75 %
  vi.advanceTimersByTime(1000)
  hide()
  const [first, second] = (await sent()).filter((p) => p.type === 'page_engagement')
  expect(first).toMatchObject({ type: 'page_engagement', props: { scroll: '20' } })
  expect(second).toMatchObject({
    type: 'page_engagement',
    name: first.name,
    props: { scroll: '75' },
  })
})

it('starts again at the viewport on the next pageview', async () => {
  scrollTo(3200) // the end: 100 %
  history.pushState({}, '', '/next')
  await vi.advanceTimersByTimeAsync(0)
  scrollTo(0)
  vi.advanceTimersByTime(1000)
  hide()
  const [prev, pv, next] = await sent()
  expect(prev.props).toEqual({ scroll: '100' })
  expect(pv.type).toBe('pageview')
  expect(next).toMatchObject({ url: `${location.origin}/next`, props: { scroll: '20' } })
})
