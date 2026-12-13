// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import { content, contentInfo, crossDomain } from './ext'

it('reads a content block from its attributes, else its image and link', () => {
  document.body.innerHTML = `
    <a href="https://shop.example/sale"><div id="a" data-adnek-content="Hero"><img src="/hero.jpg"></div></a>
    <div id="b" data-adnek-content="Teaser" data-adnek-content-piece="Text" data-adnek-content-target="/x"></div>`
  expect(contentInfo(document.getElementById('a') as Element)).toEqual([
    'Hero',
    `${location.origin}/hero.jpg`,
    'https://shop.example/sale',
  ])
  expect(contentInfo(document.getElementById('b') as Element)).toEqual(['Teaser', 'Text', '/x'])
})

it('adds the consented id to links to the other domains of the site only', () => {
  crossDomain(['shop.example'])
  document.body.innerHTML = `<a id="x" href="https://shop.example/a?adnek_xd=old">x</a><a id="y" href="https://other.example/">y</a>`
  for (const a of document.querySelectorAll('a'))
    a.addEventListener('click', (e) => e.preventDefault())
  const x = document.getElementById('x') as HTMLAnchorElement
  const y = document.getElementById('y') as HTMLAnchorElement
  let vid: string | undefined
  ;(window as unknown as { adnek: (...a: unknown[]) => void }).adnek = (c, cb) =>
    c === 'getVisitorId' && (cb as (v?: string) => void)(vid)
  x.click()
  expect(x.href).toBe('https://shop.example/a') // no consent: no id, and a stale one is removed
  vid = '0123456789abcdef' // the tracker's consent id
  x.click()
  expect(new URL(x.href).searchParams.get('adnek_xd')).toMatch(/^0123456789abcdef\.\w+$/)
  y.click()
  expect(y.href).toBe('https://other.example/')
})

it('sends one impression per block and page, and an interaction per click', () => {
  const calls: unknown[][] = []
  ;(window as unknown as { adnek: (...a: unknown[]) => void }).adnek = (...a) => calls.push(a)
  let fire: (es: Partial<IntersectionObserverEntry>[]) => void = () => {}
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(cb: typeof fire) {
        fire = cb
      }
      observe() {}
    },
  )
  document.body.innerHTML = `<div id="h" data-adnek-content="Hero" data-adnek-content-target="/sale"><b>x</b></div>`
  content()
  const h = document.getElementById('h') as Element
  fire([{ isIntersecting: true, target: h }])
  fire([{ isIntersecting: true, target: h }])
  ;(h.firstChild as HTMLElement).click()
  expect(calls).toEqual([
    ['content', 'impression', 'Hero', '', '/sale'],
    ['content', 'interaction', 'Hero', '', '/sale'],
  ])
  vi.unstubAllGlobals()
})
