// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { capture, overlay, selector } from './hm'

const calls: unknown[][] = []
let vid: string | undefined
;(window as unknown as { adnek: (...a: unknown[]) => void }).adnek = (...a) =>
  a[0] === 'getVisitorId'
    ? (a[1] as (v?: string) => void)(vid)
    : a[0] === 'getPage'
      ? (a[1] as (u: string, t: string) => void)('https://shop.example/p', 'Product')
      : calls.push(a)

afterEach(() => {
  calls.length = 0
})

it('builds selectors from ids and tag positions, never classes', () => {
  document.body.innerHTML = `<main id="app"><section class="x"><p>a</p><p><a href="/">b</a></p></section></main>
    <div id="r123"><span>c</span></div>`
  expect(selector(document.querySelector('a'))).toBe('#app>section>p:nth-of-type(2)>a')
  // ids that look generated are skipped
  expect(selector(document.querySelector('span'))).toBe('body>div>span')
  const a = document.querySelector('a') as Element
  expect(document.querySelector(selector(a))).toBe(a)
})

it('sends clicks on the control, move cells and the scroll reach step of the page', () => {
  vi.useFakeTimers()
  document.body.innerHTML = `<button id="buy"><svg><path></path></svg></button>`
  Object.defineProperty(window, 'innerHeight', { value: 800, configurable: true })
  Object.defineProperty(document.documentElement, 'scrollHeight', {
    value: 4000,
    configurable: true,
  })
  Object.defineProperty(document.documentElement, 'scrollWidth', {
    value: 1000,
    configurable: true,
  })
  const b = document.getElementById('buy') as HTMLElement
  b.getBoundingClientRect = () => ({ left: 100, top: 50, width: 200, height: 40 }) as DOMRect
  capture(false)
  const click = new MouseEvent('click', { bubbles: true, clientX: 150, clientY: 60 })
  Object.defineProperties(click, { pageX: { value: 150 }, pageY: { value: 860 } })
  document.querySelector('path')?.dispatchEvent(click)
  for (const t of [0, 50, 200]) {
    const m = new MouseEvent('pointermove', { bubbles: true })
    Object.defineProperties(m, {
      pointerType: { value: 'mouse' },
      timeStamp: { value: 1000 + t },
      pageX: { value: 333 },
      pageY: { value: 409 },
    })
    dispatchEvent(m)
  }
  dispatchEvent(new Event('pagehide'))
  expect(calls).toEqual([
    [
      'heatmap',
      {
        url: 'https://shop.example/p',
        title: 'Product',
        hm: { w: innerWidth, c: [['#buy', 25, 25, 150, 860]], m: [[330, 400, 2]], s: [0, 20] },
      },
    ],
  ])
  calls.length = 0
  dispatchEvent(new Event('pagehide')) // nothing new: nothing sent
  expect(calls).toEqual([])
  vi.useRealTimers()
})

it('sends nothing without consent when the privacy profile needs it', () => {
  capture(true)
  vid = undefined
  dispatchEvent(new Event('pagehide'))
  expect(calls.filter((c) => c[0] === 'heatmap')).toEqual([])
})

it('accepts overlay data only from the parent at the UI origin', () => {
  HTMLCanvasElement.prototype.getContext = () => null // jsdom draws nothing
  const post = vi.spyOn(window, 'postMessage')
  overlay('https://adnek.example')
  expect(post).toHaveBeenCalledWith({ adnek: 'heatmap-ready' }, 'https://adnek.example')
  const send = (origin: string, source: Window | null = window) =>
    dispatchEvent(
      new MessageEvent('message', {
        data: { adnek: 'heatmap', type: 'move', points: [] },
        origin,
        source,
      }),
    )
  send('https://evil.example')
  expect(document.querySelector('canvas')).toBeNull()
  send('https://adnek.example', null)
  expect(document.querySelector('canvas')).toBeNull()
  send('https://adnek.example') // parent === window outside a frame (jsdom)
  expect(document.querySelector('canvas')).not.toBeNull()
})
