import { describe, expect, it } from 'vitest'
import { dimensionValueLabel } from './format'
import {
  classBreaks,
  classOf,
  escapeHtml,
  joinRows,
  mapFile,
  parseGeo,
  rampFor,
  scopeDimension,
} from './geo'

describe('scopes', () => {
  it('parses the geo param, falling back to the world', () => {
    expect(parseGeo(undefined)).toBe('world')
    expect(parseGeo('europe')).toBe('europe')
    expect(parseGeo('DE')).toBe('DE')
    expect(parseGeo('FR')).toBe('world') // no admin-1 geometry
    expect(parseGeo('<script>')).toBe('world')
  })
  it('maps scopes to dimension and geometry file', () => {
    expect([scopeDimension('world'), mapFile('world')]).toEqual(['country', 'world'])
    expect([scopeDimension('europe'), mapFile('europe')]).toEqual(['country', 'europe'])
    expect([scopeDimension('US'), mapFile('US')]).toEqual(['region', 'us'])
  })
})

describe('joinRows', () => {
  const features = ['DE', 'AT', 'CH', 'FR']
  const rows = [
    { country: 'DE', visitors: 900 },
    { country: 'AT', visitors: 300 },
    { country: '', visitors: 50 },
    { country: 'SG', visitors: 7 }, // not drawn at 1:110m
  ]
  it('joins codes to features, sorted by value, and counts unknown/unmapped', () => {
    const j = joinRows(features, rows, 'country', 'visitors')
    expect(j.data.map((d) => [d.name, d.value])).toEqual([
      ['DE', 900],
      ['AT', 300],
      ['CH', 0],
      ['FR', 0],
    ])
    expect(j.withValue).toBe(2)
    expect(j.unknown).toBe(50)
    expect(j.unmapped).toBe(7)
    expect(j.data.find((d) => d.name === 'CH')?.cls).toBe(-1)
    expect(j.data[0]?.cls).toBe(j.breaks.length - 1)
  })
  it('ignores rows outside a viewport scope', () => {
    expect(joinRows(features, rows, 'country', 'visitors', true).unmapped).toBe(0)
  })
  it('joins ISO 3166-2 region codes; historic names stay unmapped', () => {
    const j = joinRows(
      ['DE-BY', 'DE-BE'],
      [
        { region: 'DE-BY', visitors: 10 },
        { region: 'Bavaria', visitors: 4 },
      ],
      'region',
      'visitors',
    )
    expect(j.data[0]).toMatchObject({ name: 'DE-BY', value: 10 })
    expect(j.unmapped).toBe(4)
  })
})

describe('classes', () => {
  it('quantile breaks: ascending, unique, rounded, last = max', () => {
    const b = classBreaks([1, 3, 12, 48, 130, 470, 1234, 9000, 25469])
    expect(b.at(-1)).toBe(25469)
    expect([...b].sort((x, y) => x - y)).toEqual(b)
    expect(new Set(b).size).toBe(b.length)
    expect(b.length).toBe(5)
  })
  it('fewer distinct values → fewer classes', () => {
    expect(classBreaks([5, 5, 5])).toEqual([5])
    expect(classBreaks([])).toEqual([])
  })
  it('classOf', () => {
    const b = [10, 100, 1000]
    expect([0, 1, 10, 11, 1000, 5000].map((v) => classOf(v, b))).toEqual([-1, 0, 0, 1, 2, 2])
  })
  it('ramp spreads over the full scale; dark mode runs bright for more', () => {
    expect(rampFor(5, false)).toEqual(['#cbf6ef', '#65d4c4', '#009c8e', '#00675f', '#003633'])
    expect(rampFor(2, false)).toEqual(['#cbf6ef', '#003633'])
    expect(rampFor(2, true)).toEqual(['#004e48', '#cbf6ef'])
  })
})

it('region labels: codes → English names, historic names unchanged', () => {
  expect(dimensionValueLabel('region', 'DE-BY')).toBe('Bavaria')
  expect(dimensionValueLabel('region', 'US-DC')).toBe('District of Columbia')
  expect(dimensionValueLabel('region', 'Bavaria')).toBe('Bavaria')
  expect(dimensionValueLabel('region', 'FR-IDF')).toBe('FR-IDF')
  expect(dimensionValueLabel('region', '')).toBe('Unknown')
})

it('escapes tooltip text', () => {
  expect(escapeHtml(`<img src=x onerror="a('b')">&`)).toBe(
    '&lt;img src=x onerror=&quot;a(&#39;b&#39;)&quot;&gt;&amp;',
  )
})
