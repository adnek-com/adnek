import { describe, expect, it } from 'vitest'
import { notesOn } from './annotations'
import { definitionQuery } from './explore-api'
import { chartOf, definitionOf, validateExploreSearch } from './explorer-page'
import { widgetFor } from './report-actions'

describe('explorer URL state', () => {
  it('defaults, explicit no dimension and validation', () => {
    expect(definitionOf({})).toEqual({ metrics: ['visitors'], dimensions: ['channel'] })
    expect(definitionOf({ m: 'visits,bounce_rate', d: '-', i: 'week' })).toEqual({
      metrics: ['visits', 'bounce_rate'],
      dimensions: [],
      interval: 'week',
    })
    expect(validateExploreSearch({ i: 'year', chart: 'pie', n: '-3', report: '7' })).toEqual({
      report: 7,
    })
  })

  it('auto chart: line with time, heatmap for two bucketed dimensions, bars for one', () => {
    const bucketed = (id: string) => id.startsWith('visit_')
    expect(chartOf({ metrics: ['visits'], interval: 'day' }, bucketed)).toBe('line')
    expect(
      chartOf({ metrics: ['visits'], dimensions: ['visit_weekday', 'visit_hour'] }, bucketed),
    ).toBe('heatmap')
    expect(chartOf({ metrics: ['visits'], dimensions: ['channel'] }, bucketed)).toBe('bar')
    // Bars or lines over two dimensions would add rows up: a visitor in two countries counts twice.
    expect(chartOf({ metrics: ['visitors'], dimensions: ['channel', 'country'] }, bucketed)).toBe(
      'table',
    )
    expect(
      chartOf(
        { metrics: ['visitors'], dimensions: ['channel', 'country'], interval: 'day' },
        bucketed,
      ),
    ).toBe('table')
    expect(chartOf({ metrics: ['visits'] }, bucketed)).toBe('table')
    expect(
      chartOf({ metrics: ['visits'], dimensions: ['channel'], chart: 'table' }, bucketed),
    ).toBe('table')
  })

  it('maps to a dashboard widget only where one fits', () => {
    expect(widgetFor({ metrics: ['a', 'b', 'c', 'd'], dimensions: ['page'] })).toMatchObject({
      type: 'breakdown',
      dimension: 'page',
      metrics: ['a', 'b', 'c'],
      limit: 10,
    })
    expect(widgetFor({ metrics: ['visits'], interval: 'week' })).toMatchObject({
      type: 'timeseries',
      interval: 'week',
    })
    expect(widgetFor({ metrics: ['visits'], dimensions: ['a', 'b'] })).toBeUndefined()
  })

  it('builds the semantic query: date ascending with an interval, else first metric descending', () => {
    const base = { site_ids: [1], timezone: 'UTC' }
    const period = { from: '2026-12-01', to: '2026-12-07' }
    expect(definitionQuery({ metrics: ['visits'], interval: 'day' }, base, period).sort).toEqual([
      { field: 'date', desc: false },
    ])
    expect(
      definitionQuery({ metrics: ['visits'], dimensions: ['channel'] }, base, period),
    ).toMatchObject({ sort: [{ field: 'visits', desc: true }], limit: 50, totals: true })
  })
})

describe('notesOn', () => {
  const note = (day: string, end_day?: string) =>
    ({ id: 1, site_id: 1, day, end_day, note: 'x' }) as Parameters<typeof notesOn>[0] extends
      | (infer A)[]
      | undefined
      ? A
      : never
  it('matches single days and ranges', () => {
    const list = [note('2026-12-01'), note('2026-12-03', '2026-12-05')]
    expect(notesOn(list, '2026-12-01')).toHaveLength(1)
    expect(notesOn(list, '2026-12-04')).toHaveLength(1)
    expect(notesOn(list, '2026-12-06')).toHaveLength(0)
  })
})
