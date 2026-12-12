import { act, render } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

const ec = vi.hoisted(() => ({
  setOption: vi.fn(),
  resize: vi.fn(),
}))
vi.mock('echarts/core', async (orig) => ({
  ...(await orig<typeof import('echarts/core')>()),
  init: () => ({
    ...ec,
    on: vi.fn(),
    dispose: vi.fn(),
    setTheme: vi.fn(),
    dispatchAction: vi.fn(),
  }),
}))

let observed: () => void = () => {}
globalThis.ResizeObserver = class {
  constructor(cb: () => void) {
    observed = cb
  }
  observe() {}
  disconnect() {}
  unobserve() {}
} as unknown as typeof ResizeObserver
globalThis.matchMedia ??= (() => ({
  matches: false,
  addEventListener() {},
  removeEventListener() {},
})) as unknown as typeof matchMedia

const { Chart } = await import('./chart')

// ui-review blocker: ECharts' map view threw "Cannot read properties of null (reading '0')" when
// it was drawn into a 0-wide box during a reflow (resize, full-page capture).
describe('Chart', () => {
  it('draws only into a box with an area, and catches up once it has one', () => {
    let size = 0
    for (const k of ['clientWidth', 'clientHeight'] as const)
      Object.defineProperty(HTMLElement.prototype, k, { configurable: true, get: () => size })
    render(<Chart option={{ series: [] }} label="Visitors" />)
    act(() => observed())
    expect(ec.setOption).not.toHaveBeenCalled()
    expect(ec.resize).not.toHaveBeenCalled()
    size = 300
    act(() => observed())
    expect(ec.resize).toHaveBeenCalledTimes(1)
    expect(ec.setOption).toHaveBeenCalledTimes(1)
    for (const k of ['clientWidth', 'clientHeight'] as const)
      delete (HTMLElement.prototype as unknown as Record<string, unknown>)[k]
  })
})
