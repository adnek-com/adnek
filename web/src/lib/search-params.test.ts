import { describe, expect, it } from 'vitest'
import { withChip } from '@/features/report/site-context'
import {
  chipsOf,
  comparisonPeriod,
  parseSort,
  resolvePeriod,
  validateSiteSearch,
} from './search-params'

describe('site search params', () => {
  it('drops defaults and invalid values, keeps a valid custom range', () => {
    expect(validateSiteSearch({ compare: 'nope', f: '' })).toEqual({})
    // "Last 30 days" stays explicit: the default depends on the site (first run includes today).
    expect(validateSiteSearch({ range: '30d' })).toEqual({ range: '30d' })
    expect(validateSiteSearch({ from: '2026-11-01', to: '2026-11-30', range: '7d' })).toEqual({
      from: '2026-11-01',
      to: '2026-11-30',
    })
    expect(validateSiteSearch({ from: '2026-12-01', to: '2026-11-01', range: '7d' })).toEqual({
      range: '7d',
    })
  })

  it('resolves "Last 30 days" as complete days ending yesterday (D25)', () => {
    expect(resolvePeriod({}, '2026-12-10', '2026-01-01')).toEqual({
      period: { from: '2026-11-10', to: '2026-12-09' },
      presetKey: '30d',
    })
    expect(resolvePeriod({ range: '30d' }, '2026-12-10', '2026-12-10').presetKey).toBe('30d')
  })

  it('defaults to the 30 days incl. today while tracking started inside them (T5)', () => {
    const firstRun = {
      period: { from: '2026-11-11', to: '2026-12-10' },
      presetKey: '30d-today',
    }
    expect(resolvePeriod({}, '2026-12-10', '2026-12-10')).toEqual(firstRun)
    expect(resolvePeriod({}, '2026-12-10', '2026-11-10')).toEqual(firstRun)
    expect(resolvePeriod({}, '2026-12-10')).toEqual(firstRun) // no event known yet
    expect(resolvePeriod({}, '2026-12-10', '2026-11-09').presetKey).toBe('30d')
  })

  it('computes comparison periods', () => {
    const p = { from: '2026-11-10', to: '2026-12-09' }
    expect(comparisonPeriod(p, undefined)).toEqual({ from: '2026-10-11', to: '2026-11-09' })
    expect(comparisonPeriod(p, 'year')).toEqual({ from: '2025-11-10', to: '2025-12-09' })
    expect(comparisonPeriod({ from: '2028-02-29', to: '2028-02-29' }, 'year')).toEqual({
      from: '2027-02-28',
      to: '2027-02-28',
    })
    expect(comparisonPeriod(p, 'off')).toBeUndefined()
  })

  it('parses filters and sort without throwing on bad input', () => {
    expect(chipsOf({ f: 'country==DE,country==AT' }).chips).toEqual([
      { dimension: 'country', op: 'is', values: ['DE', 'AT'] },
    ])
    expect(chipsOf({ f: 'garbage' }).error).toBeTruthy()
    expect(parseSort('pageviews.asc')).toEqual({ id: 'pageviews', desc: false })
  })

  it('row click replaces an "is" chip on the same dimension and keeps others', () => {
    const chips = [
      { dimension: 'country', op: 'is' as const, values: ['DE'] },
      { dimension: 'device_type', op: 'is' as const, values: ['mobile'] },
    ]
    expect(withChip(chips, { dimension: 'country', op: 'is', values: ['AT'] })).toEqual([
      chips[1],
      { dimension: 'country', op: 'is', values: ['AT'] },
    ])
  })
})
