import { describe, expect, it } from 'vitest'
import {
  chartSummary,
  checkComparability,
  comparisonBlocked,
  computeDelta,
  deltaSpoken,
  deltaText,
  goodDirectionOf,
  previousPeriod,
  shareOfTotal,
} from './compare'

const en = 'en-US'

describe('compare (T1–T10)', () => {
  it('T1: relative for counts, percentage points for percent metrics', () => {
    const d = computeDelta({ current: 1124, previous: 1000, unit: 'count' })
    expect(d).toMatchObject({ kind: 'change', mode: 'relative', direction: 'up', tone: 'good' })
    expect(deltaText(d, en)).toBe('+12%')
    const pp = computeDelta({
      current: 0.44,
      previous: 0.41,
      unit: 'percent',
      goodDirection: 'down',
    })
    expect(pp).toMatchObject({ kind: 'change', mode: 'points', direction: 'up', tone: 'bad' })
    expect(deltaText(pp, en)).toBe('+3 pp')
  })

  it('T2a: previous period before the first event → no delta', () => {
    const d = computeDelta({
      current: 23277,
      previous: 663,
      unit: 'count',
      comparability: {
        previousFrom: '2026-10-11',
        previousTo: '2026-11-09',
        firstEventDay: '2026-11-11',
      },
    })
    expect(d).toMatchObject({ kind: 'none', reason: 'before-tracking' })
    expect(deltaText(d)).toBe('–')
  })

  it('T2a falls back to the site creation day', () => {
    const r = checkComparability({
      previousFrom: '2026-10-01',
      previousTo: '2026-10-30',
      siteCreatedDay: '2026-10-15',
    })
    expect(r).toMatchObject({ ok: false, reason: 'before-tracking' })
  })

  it('T2b: coverage below 90 % → no delta; T2c: 90–99 % → delta with *', () => {
    const base = { previousFrom: '2026-11-01', previousTo: '2026-11-30' }
    expect(checkComparability({ ...base, previousDaysWithData: 26 })).toMatchObject({
      ok: false,
      reason: 'low-coverage',
    })
    const partial = computeDelta({
      current: 1200,
      previous: 1000,
      unit: 'count',
      comparability: { ...base, previousDaysWithData: 28, missingDays: ['2026-11-03'] },
    })
    expect(partial).toMatchObject({ kind: 'change' })
    expect(deltaText(partial, en)).toBe('+20%*')
    expect(checkComparability({ ...base, previousDaysWithData: 30 })).toEqual({ ok: true })
  })

  it('T3/T4: New, flat band and the cap', () => {
    expect(computeDelta({ current: 5, previous: 0, unit: 'count' })).toEqual({ kind: 'new' })
    expect(deltaText(computeDelta({ current: 1002, previous: 1000, unit: 'count' }), en)).toBe('0%')
    expect(deltaText(computeDelta({ current: 34000, previous: 10, unit: 'count' }), en)).toBe(
      '>999%',
    )
  })

  it('T5: in-progress ranges get no delta until time-aligned comparison exists', () => {
    expect(
      computeDelta({ current: 1, previous: 2, unit: 'count', inProgress: true }),
    ).toMatchObject({
      kind: 'none',
      reason: 'in-progress',
    })
  })

  it('T7: tone follows good direction, neutral metrics stay neutral', () => {
    expect(goodDirectionOf('bounce_rate', 'down')).toBe('down')
    expect(goodDirectionOf('visitors')).toBe('up')
    expect(
      computeDelta({ current: 2, previous: 1, unit: 'count', goodDirection: 'neutral' }),
    ).toMatchObject({
      tone: 'neutral',
    })
    expect(
      computeDelta({ current: 1, previous: 2, unit: 'count', goodDirection: 'down' }),
    ).toMatchObject({
      tone: 'good',
    })
  })

  it('spoken delta for screen readers', () => {
    const d = computeDelta({ current: 1124, previous: 1000, unit: 'count' })
    expect(deltaSpoken(d, 'Oct 12 – Nov 10', en)).toBe('up 12 percent compared to Oct 12 – Nov 10')
  })

  it('T8: share of the period total, clamped', () => {
    expect(shareOfTotal(16562, 23277)).toBeCloseTo(0.7115, 3)
    expect(shareOfTotal(5, 0)).toBe(0)
    expect(shareOfTotal(30, 20)).toBe(1)
  })

  it('T6: chart summary uses the aggregate total, not the sum of daily uniques', () => {
    const points = [
      { day: '2026-12-01', value: 1500 },
      { day: '2026-12-02', value: 1900 },
      { day: '2026-12-03', value: 400 },
    ]
    const s = chartSummary({
      metricName: 'Visitors',
      unit: 'count',
      from: '2026-12-01',
      to: '2026-12-03',
      total: 2600,
      points,
      locale: en,
    })
    expect(s).toContain('total 2,600')
    expect(s).not.toContain('3,800') // sum of daily uniques
    expect(s).toContain('highest 1,900 on Dec 2')
    expect(s).toContain('lowest 400 on Dec 3')
  })

  it('previousPeriod: same length right before', () => {
    expect(previousPeriod('2026-11-10', '2026-12-09')).toEqual({
      from: '2026-10-11',
      to: '2026-11-09',
    })
  })
})

describe('comparisonBlocked (M1)', () => {
  const prev = { from: '2026-10-11', to: '2026-11-09' }
  it('is undefined when comparison is off or the previous period has data', () => {
    expect(comparisonBlocked(undefined, undefined)).toBeUndefined()
    expect(comparisonBlocked(prev, '2026-01-01')).toBeUndefined()
  })
  it('blocks a site without events and a previous period before the first event', () => {
    expect(comparisonBlocked(prev, undefined)).toMatch(/No events yet/)
    expect(comparisonBlocked(prev, '2026-11-11')).toMatch(/Tracking started/)
  })
})
