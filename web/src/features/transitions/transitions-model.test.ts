import { describe, expect, it } from 'vitest'
import { describeStep } from './flow'
import {
  buildSide,
  nextTrail,
  ribbonPath,
  stackRibbons,
  type TransitionGroup,
  tableRows,
} from './transitions-model'

const previous: TransitionGroup[] = [
  {
    kind: 'page',
    count: 55,
    share: 0.55,
    items: [
      { value: '/', count: 30, share: 0.3 },
      { value: '/pricing', count: 20, share: 0.2 },
    ],
    others: 5,
    others_count: 2,
  },
  {
    kind: 'entrance',
    channel: 'direct',
    count: 15,
    share: 0.15,
    items: [],
    others: 15,
    others_count: 1,
  },
  {
    kind: 'entrance',
    channel: 'search',
    count: 25,
    share: 0.25,
    items: [{ value: 'google.com', count: 20, share: 0.2 }],
    others: 5,
    others_count: 1,
  },
  {
    kind: 'site_search',
    count: 5,
    share: 0.05,
    items: [{ value: 'plans', count: 5, share: 0.05 }],
    others: 0,
    others_count: 0,
  },
]

describe('buildSide', () => {
  const sections = buildSide('previous', previous, '/pricing')

  it('groups pages, site search and entrances (by count) with labels', () => {
    expect(sections.map((s) => s.label)).toEqual(['Pages', 'Internal search', 'Entrances'])
    expect(sections[2]?.rows.map((r) => r.label)).toEqual(['Search', 'Direct'])
  })

  it('marks the reload and folds the rest into an others row', () => {
    const pages = sections[0]?.rows ?? []
    expect(pages.map((r) => [r.label, r.page, r.count])).toEqual([
      ['/', '/', 30],
      ['Same page (reload)', undefined, 20],
      ['2 other pages', undefined, 5],
    ])
    expect(pages[2]?.share).toBeCloseTo(0.05)
  })

  it('shares of one side add up to 1', () => {
    const sum = sections.flatMap((s) => s.rows).reduce((n, r) => n + r.share, 0)
    expect(sum).toBeCloseTo(1)
  })

  it('names the leaving section on the next side', () => {
    const next = buildSide(
      'next',
      [
        { kind: 'exit', count: 3, share: 0.3, items: [], others: 3, others_count: 1 },
        { kind: 'outlink', count: 7, share: 0.7, items: [], others: 7, others_count: 2 },
      ],
      '/x',
    )
    expect(next).toHaveLength(1)
    expect(next[0]?.label).toBe('Leaving')
    expect(next[0]?.rows.map((r) => r.label)).toEqual(['Outlinks', 'Exits'])
  })

  it('table rows list category items and their rest', () => {
    const rows = tableRows(sections)
    const search = rows.filter((r) => r.type === 'Search')
    expect(search.map((r) => [r.step, r.count])).toEqual([
      ['google.com', 20],
      ['Others', 5],
    ])
    expect(rows.reduce((n, r) => n + r.count, 0)).toBe(100)
    expect(rows.find((r) => r.step === '/')?.page).toBe('/')
  })
})

describe('nextTrail', () => {
  it('appends new pages, cuts on going back, caps the length', () => {
    let t = nextTrail([], '/')
    t = nextTrail(t, '/features')
    t = nextTrail(t, '/pricing')
    expect(t).toEqual(['/', '/features', '/pricing'])
    expect(nextTrail(t, '/features')).toEqual(['/', '/features'])
    expect(nextTrail(t, '/pricing')).toEqual(t) // a refetch of the same page changes nothing
    expect(nextTrail(['a', 'b', 'c'], 'd', 3)).toEqual(['b', 'c', 'd'])
  })
})

describe('ribbons', () => {
  it('stacks by share in row order', () => {
    const s = stackRibbons(
      [
        { id: 'a', share: 0.5 },
        { id: 'b', share: 0.25 },
      ],
      10,
      200,
    )
    expect(s.get('a')).toEqual({ y: 10, t: 100 })
    expect(s.get('b')).toEqual({ y: 110, t: 50 })
  })

  it('draws a closed band with a 2 px minimum', () => {
    expect(ribbonPath(0, 0, 0.5, 100, 50, 0.5)).toBe(
      'M0,0 C50,0 50,50 100,50 L100,52 C50,52 50,2 0,2 Z',
    )
  })
})

describe('describeStep', () => {
  it('reads the highlighted path with exact numbers', () => {
    const row = buildSide('previous', previous, '/pricing')[0]?.rows[0]
    if (!row) throw new Error('no row')
    expect(describeStep({ side: 'previous', row }, '/pricing', 100)).toBe(
      'From / to /pricing: 30 pageviews, 30% of 100.',
    )
  })
})
