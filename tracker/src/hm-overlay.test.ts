// @vitest-environment jsdom
// Inside the adnek UI's heatmap overlay the page counts nothing but loads adnek-hm.js. Separate file: init() runs once.
import { expect, it, vi } from 'vitest'
import { init } from './tracker'

it('counts nothing in the overlay and loads the heatmap module', async () => {
  const beacon = vi.fn(() => true)
  Object.defineProperty(navigator, 'sendBeacon', { value: beacon, configurable: true })
  Object.defineProperty(window, 'parent', { value: {}, configurable: true }) // framed
  location.hash = '#adnek-heatmap=https%3A%2F%2Fadnek.example'
  const s = document.createElement('script')
  s.src = 'https://adnek.example/adnek.js'
  s.dataset.site = '7'
  document.head.append(s)
  init()
  await new Promise((r) => setTimeout(r, 10))
  expect(beacon).not.toHaveBeenCalled()
  expect(document.querySelector('script[src="https://adnek.example/adnek-hm.js"]')).not.toBeNull()
})
