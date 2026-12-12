import { describe, expect, it } from 'vitest'
import { addDays, dayKey, eachDay, isRangeKey, periods, ymd } from './dates'

describe('dates', () => {
  it('addDays crosses month, year and leap day', () => {
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
    expect(addDays('2024-03-01', -1)).toBe('2024-02-29')
    expect(addDays('2026-03-29', 1)).toBe('2026-03-30') // DST switch in Europe
  })

  it('periods: N complete days ending yesterday, previous is the same length right before', () => {
    expect(periods(7, '2026-12-10')).toEqual({
      current: { from: '2026-12-03', to: '2026-12-09' },
      previous: { from: '2026-11-26', to: '2026-12-02' },
    })
    const { current, previous } = periods(30, '2026-03-15')
    expect(eachDay(current)).toHaveLength(30)
    expect(eachDay(previous)).toHaveLength(30)
    expect(addDays(previous.to, 1)).toBe(current.from)
  })

  it('ymd uses the site timezone and falls back to UTC', () => {
    const instant = new Date('2026-12-10T23:30:00Z')
    expect(ymd(instant, 'UTC')).toBe('2026-12-10')
    expect(ymd(instant, 'Europe/Berlin')).toBe('2026-12-11')
    expect(ymd(instant, 'America/Los_Angeles')).toBe('2026-12-10')
    expect(ymd(instant, 'Not/AZone')).toBe('2026-12-10')
  })

  it.each([
    ['2026-12-01', 'UTC', '2026-12-01'],
    ['2026-12-01T00:00:00+01:00', 'Europe/Berlin', '2026-12-01'],
    ['2026-11-30T23:00:00Z', 'Europe/Berlin', '2026-12-01'],
    ['2026-12-01T00:00:00Z', 'UTC', '2026-12-01'],
    ['garbage', 'UTC', ''],
    [null, 'UTC', ''],
  ])('dayKey(%s, %s) = %s', (v, tz, want) => {
    expect(dayKey(v, tz)).toBe(want)
  })

  it('isRangeKey only accepts known ranges', () => {
    expect(isRangeKey('7d')).toBe(true)
    expect(isRangeKey('1y')).toBe(false)
    expect(isRangeKey('toString')).toBe(false)
    expect(isRangeKey(undefined)).toBe(false)
  })
})
