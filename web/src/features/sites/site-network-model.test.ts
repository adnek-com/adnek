import { describe, expect, it } from 'vitest'
import { defaultOpenGroups, hasFeature, siteKind } from '@/lib/features'
import {
  layoutNetwork,
  MAX_MAP_EDGES,
  type NetEdge,
  type NetNode,
  sankeyRows,
} from './site-network-model'

const node = (id: number, visits: number): NetNode => ({
  site_id: id,
  name: `Site ${id}`,
  domain: `s${id}.example`,
  visits,
  conversions: 0,
})
const edge = (from: number, to: number, visits: number, outlinks = 0): NetEdge => ({
  from,
  to,
  visits,
  conversions: 0,
  outlinks,
})

describe('site network map', () => {
  it('keeps the strongest edges only and folds small sites into Other sites', () => {
    const nodes = Array.from({ length: 12 }, (_, i) => node(i + 1, 1000 - i * 50))
    const edges: NetEdge[] = []
    for (let a = 1; a <= 12; a++)
      for (let b = 1; b <= 12; b++) if (a !== b) edges.push(edge(a, b, a * b))
    const map = layoutNetwork(nodes, edges, 560, 320)
    expect(map.nodes).toHaveLength(11) // 10 largest + Other sites
    expect(map.nodes.at(-1)?.name).toBe('Other websites')
    expect(map.edges).toHaveLength(MAX_MAP_EDGES)
    expect(map.hidden).toBeGreaterThan(0)
    expect(map.edges[0]?.width).toBeGreaterThan(map.edges.at(-1)?.width ?? 0)
  })

  it('bends the two directions of a pair to opposite sides', () => {
    const map = layoutNetwork([node(1, 10), node(2, 10)], [edge(1, 2, 5), edge(2, 1, 5)], 560, 320)
    const [ab, ba] = map.edges
    expect(ab?.path).not.toBe(ba?.path)
    // Different control points (Q x,y) for the two directions.
    const q = (p?: string) => p?.split(' Q')[1]?.split(' ')[0]
    expect(q(ab?.path)).not.toBe(q(ba?.path))
  })

  it('drops edges below the threshold', () => {
    const map = layoutNetwork(
      [node(1, 10), node(2, 10), node(3, 10)],
      [edge(1, 2, 1000), edge(1, 3, 1)],
      560,
      320,
    )
    expect(map.edges.map((e) => e.to)).toEqual([2])
  })
})

describe('sources of a site', () => {
  it('replaces own_websites by the sites it came from, own first, small channels folded', () => {
    const rows = sankeyRows(
      [
        { channel: 'search', visits: 600 },
        { channel: 'own_websites', visits: 300 },
        { channel: 'direct', visits: 95 },
        { channel: 'email', visits: 5 },
      ],
      [
        { id: '2', label: 'Blog', visits: 200 },
        { id: '0', label: 'Other websites', visits: 100 },
      ],
    )
    expect(rows.map((r) => [r.label, r.visits, r.own])).toEqual([
      ['Blog', 200, true],
      ['Other websites', 100, true],
      ['Search', 600, false],
      ['Direct', 95, false],
      ['Other sources', 5, false],
    ])
  })
})

describe('features', () => {
  it('reads the features of websites, apps and groups', () => {
    expect(hasFeature({ features: ['funnels'] }, 'funnels')).toBe(true)
    expect(hasFeature({ features: ['funnels'] }, 'ecommerce')).toBe(false)
    expect(hasFeature({ features: [], kind: 'group' }, 'ecommerce')).toBe(false)
  })
  it('takes the kind from the site and opens nav groups by kind and features', () => {
    expect(siteKind({ kind: 'app' })).toBe('app')
    expect(siteKind({ kind: 'group' })).toBe('group')
    expect(siteKind(undefined)).toBe('website')
    expect(defaultOpenGroups(undefined)).toEqual(['traffic', 'behavior'])
    expect(defaultOpenGroups({ kind: 'app', features: ['ecommerce'] })).toEqual(['app', 'traffic'])
    expect(defaultOpenGroups({ features: ['ecommerce', 'funnels'] })).toEqual([
      'conversions',
      'ecommerce',
    ])
    expect(defaultOpenGroups({ features: ['funnels'] })).toEqual(['traffic', 'conversions'])
    expect(defaultOpenGroups({ features: ['behavior'] })).toEqual(['traffic', 'behavior'])
  })
})
