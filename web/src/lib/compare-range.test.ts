import { describe, expect, it } from 'vitest'
import { computeDelta } from './compare'
import { compareModeOf, comparePatch, comparisonPeriod, validateSiteSearch } from './search-params'

const p = { from: '2026-11-01', to: '2026-11-30' }

describe('custom comparison range (cfrom/cto)', () => {
  it('round-trips through the URL', () => {
    const custom = { from: '2026-10-01', to: '2026-10-31' }
    const patch = comparePatch('custom', custom)
    expect(patch).toEqual({ compare: undefined, cfrom: '2026-10-01', cto: '2026-10-31' })
    const s = validateSiteSearch({ ...p, ...patch })
    expect(s).toEqual({ from: p.from, to: p.to, cfrom: '2026-10-01', cto: '2026-10-31' })
    expect(compareModeOf(s)).toBe('custom')
    expect(comparisonPeriod(p, s.compare, s)).toEqual(custom)
  })

  it('drops malformed or overridden ranges', () => {
    expect(validateSiteSearch({ cfrom: '2026-10-31', cto: '2026-10-01' })).toEqual({})
    expect(validateSiteSearch({ cfrom: '2026-10-01' })).toEqual({})
    expect(validateSiteSearch({ cfrom: 'x', cto: '2026-10-01' })).toEqual({})
    expect(validateSiteSearch({ compare: 'off', cfrom: '2026-10-01', cto: '2026-10-31' })).toEqual({
      compare: 'off',
    })
  })

  it('switching mode clears the custom range', () => {
    expect(comparePatch('previous')).toEqual({
      compare: undefined,
      cfrom: undefined,
      cto: undefined,
    })
    expect(comparePatch('year')).toEqual({ compare: 'year', cfrom: undefined, cto: undefined })
    expect(comparePatch('off').compare).toBe('off')
    expect(compareModeOf({})).toBe('previous')
    expect(compareModeOf({ compare: 'year' })).toBe('year')
  })

  it('computes deltas against a range of a different length', () => {
    // 30-day period vs a 7-day custom range: plain relative change of the aggregates.
    const d = computeDelta({
      current: 150,
      previous: 100,
      unit: 'count',
      comparability: {
        previousFrom: '2026-10-01',
        previousTo: '2026-10-07',
        previousDaysWithData: 7,
      },
    })
    expect(d).toMatchObject({ kind: 'change', value: 0.5, direction: 'up', tone: 'good' })
    const pts = computeDelta({
      current: 0.42,
      previous: 0.4,
      unit: 'percent',
      goodDirection: 'down',
    })
    expect(pts).toMatchObject({ kind: 'change', mode: 'points', direction: 'up', tone: 'bad' })
    expect((pts as { value: number }).value).toBeCloseTo(0.02)
  })

  it('keeps T2a: no delta for a custom range before the first event', () => {
    const d = computeDelta({
      current: 150,
      previous: 100,
      unit: 'count',
      comparability: {
        previousFrom: '2026-09-01',
        previousTo: '2026-09-30',
        firstEventDay: '2026-09-15',
      },
    })
    expect(d).toMatchObject({ kind: 'none', reason: 'before-tracking' })
  })

  it('keeps T2b: low coverage in the custom range suppresses the delta', () => {
    const d = computeDelta({
      current: 150,
      previous: 100,
      unit: 'count',
      comparability: {
        previousFrom: '2026-10-01',
        previousTo: '2026-10-10',
        previousDaysWithData: 8,
      },
    })
    expect(d).toMatchObject({ kind: 'none', reason: 'low-coverage' })
  })
})
