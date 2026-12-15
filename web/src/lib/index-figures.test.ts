import { describe, expect, it } from 'vitest'
import { buildFigures, isNotable } from './index-figures'

const top = (o: Partial<Parameters<typeof isNotable>[0] & { kind: 'top' }>) =>
  ({
    kind: 'top',
    currentTop: 'search',
    previousTop: 'search',
    currentShare: 0.48,
    previousShare: 0.42,
    currentVisitors: 1000,
    previousVisitors: 900,
    ...o,
  }) as const

describe('isNotable (navigation.md §6.2)', () => {
  it('needs comparability, the volume floor and the size threshold', () => {
    expect(isNotable({ kind: 'count', current: 150, previous: 100 }, true)).toBe(true)
    expect(isNotable({ kind: 'count', current: 150, previous: 100 }, false)).toBe(false) // coverage fail
    expect(isNotable({ kind: 'count', current: 150, previous: 90 }, true)).toBe(false) // floor
    expect(isNotable({ kind: 'count', current: 1050, previous: 1000 }, true)).toBe(false) // 5 % < 10 %
  })

  it('top items: ≥ 5 pp, same top item, ≥ 200 visitors in both periods', () => {
    expect(isNotable(top({}), true)).toBe(true)
    expect(isNotable(top({ previousTop: 'direct' }), true)).toBe(false)
    expect(isNotable(top({ previousShare: 0.45 }), true)).toBe(false)
    expect(isNotable(top({ previousVisitors: 150 }), true)).toBe(false)
  })
})

describe('buildFigures', () => {
  it('shows compact counts, top items and no delta without a comparable previous period', () => {
    const f = buildFigures({
      totals: { visitors: 23129, pageviews: 135993, events: 15005 },
      previousTotals: { visitors: 0, pageviews: 0, events: 0 },
      tops: {
        channel: { current: { channel: 'search', visitors: 11073 }, previous: undefined },
        country: { current: { country: 'DE', visitors: 7995 }, previous: undefined },
        device_type: { current: { device_type: 'desktop', visitors: 15754 }, previous: undefined },
      },
      comparable: false,
      comparisonLabel: 'Oct 11 – Nov 9',
      locale: 'en-US',
    })
    expect(f.overview?.value).toBe('23.1K')
    expect(f.pages?.description).toBe('135,993 pageviews')
    expect(f.sources).toMatchObject({ value: '48%', qualifier: 'Search' })
    expect(f.locations?.qualifier).toBe('DE')
    expect(Object.values(f).every((x) => !x.delta)).toBe(true)
  })

  it('a notable drop of a down-is-bad metric is bad and says "down"', () => {
    const f = buildFigures({
      totals: { visitors: 1000, pageviews: 5000, events: 15005 },
      previousTotals: { visitors: 1000, pageviews: 5000, events: 18990 },
      tops: {},
      comparable: true,
      comparisonLabel: 'Oct 11 – Nov 9',
      locale: 'en-US',
    })
    expect(f.events?.delta).toEqual({ text: '21%', direction: 'down', tone: 'bad' })
    expect(f.events?.description).toBe('15,005 events, down 21 percent')
    expect(f.pages?.delta).toBeUndefined()
  })

  it('a top row shows its figure or nothing: a skeleton while pending, never "–"', () => {
    const f = buildFigures({
      totals: { visitors: 100, pageviews: 300, events: 0 },
      previousTotals: undefined,
      tops: {
        channel: { current: undefined, previous: undefined, pending: true },
        country: { current: { country: '', visitors: 50 }, previous: undefined },
        device_type: { current: undefined, previous: undefined },
      },
      comparable: false,
      comparisonLabel: '',
      locale: 'en-US',
    })
    expect(f.sources).toMatchObject({ value: '', loading: true })
    expect(f.devices).toMatchObject({ value: '', loading: undefined })
    // An unknown country is named, so the share says what it is of.
    expect(f.locations).toMatchObject({ value: '50%', qualifier: 'Unknown' })
  })
})
