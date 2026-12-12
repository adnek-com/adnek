import { describe, expect, it } from 'vitest'
import { monthGrid, parseTypedRange, presets, stepRange, weekdayOrder } from './calendar'

describe('calendar', () => {
  it('month grid starts on the locale week start', () => {
    const mon = monthGrid(2026, 11, 1) // December 2026 starts on a Tuesday
    expect(mon[0]).toEqual([
      null,
      '2026-12-01',
      '2026-12-02',
      '2026-12-03',
      '2026-12-04',
      '2026-12-05',
      '2026-12-06',
    ])
    const sun = monthGrid(2026, 11, 7)
    expect(sun[0]?.slice(0, 3)).toEqual([null, null, '2026-12-01'])
    expect(mon.flat().filter(Boolean)).toHaveLength(31)
    expect(weekdayOrder(7)).toEqual([7, 1, 2, 3, 4, 5, 6])
  })

  it('presets: Last N days end yesterday; Today/This month include today', () => {
    const p = Object.fromEntries(presets('2026-12-10', '2026-11-11').map((x) => [x.key, x]))
    expect(p['7d']).toMatchObject({ from: '2026-12-03', to: '2026-12-09' })
    expect(p['30d']).toMatchObject({ from: '2026-11-10', to: '2026-12-09' })
    expect(p.today).toMatchObject({ from: '2026-12-10', to: '2026-12-10' })
    expect(p.month).toMatchObject({ from: '2026-12-01', to: '2026-12-10' })
    expect(p['last-month']).toMatchObject({ from: '2026-11-01', to: '2026-11-30' })
    expect(p['12m']).toMatchObject({ from: '2025-12-01', to: '2026-11-30' })
    expect(p.all).toMatchObject({ from: '2026-11-11', to: '2026-12-10' })
    expect(presets('2026-01-15').find((x) => x.key === 'last-month')).toMatchObject({
      from: '2025-12-01',
      to: '2025-12-31',
    })
  })

  it('parses typed ranges and rejects invalid dates', () => {
    expect(parseTypedRange('2026-11-01 – 2026-11-30')).toEqual({
      from: '2026-11-01',
      to: '2026-11-30',
    })
    expect(parseTypedRange('2026-11-30 to 2026-11-01')).toEqual({
      from: '2026-11-01',
      to: '2026-11-30',
    })
    expect(parseTypedRange('2026-11-05')).toEqual({ from: '2026-11-05', to: '2026-11-05' })
    expect(parseTypedRange('2026-02-30 – 2026-03-01')).toBeNull()
    expect(parseTypedRange('last week')).toBeNull()
  })

  it('steps a range by its own length', () => {
    expect(stepRange({ from: '2026-12-03', to: '2026-12-09' }, -1)).toEqual({
      from: '2026-11-26',
      to: '2026-12-02',
    })
  })
})
