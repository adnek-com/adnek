import { describe, expect, it } from 'vitest'
import { dashboardBlocks, fileStem } from './export'

describe('export', () => {
  it('builds dashboard PDF blocks in grid order, printable widgets only', () => {
    const blocks = dashboardBlocks([
      { type: 'breakdown', x: 6, y: 2, metrics: ['visitors'], dimension: 'page', limit: 0 },
      { type: 'map', x: 0, y: 2, metrics: ['visitors'] },
      { type: 'timeseries', x: 0, y: 1, metrics: ['visits', 'x'], title: 'Trend' },
      { type: 'kpi', x: 0, y: 0, metrics: ['visitors', 'visits'] },
      { type: 'breakdown', x: 0, y: 3, metrics: ['visitors'] },
      { type: 'text', x: 0, y: 4 },
    ])
    expect(blocks).toEqual([
      { kind: 'kpis', metrics: ['visitors', 'visits'], title: undefined },
      { kind: 'chart', metrics: ['visits'], title: 'Trend' },
      { kind: 'top', metrics: ['visitors'], dimension: 'page', limit: 10, title: undefined },
    ])
  })

  it('makes safe file names', () => {
    expect(fileStem('adnek', 'shop.example', 'Top pages!', '2026-11-01')).toBe(
      'adnek-shop.example-top-pages-2026-11-01',
    )
  })
})
