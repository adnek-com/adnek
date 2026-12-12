import { describe, expect, it } from 'vitest'
import { parseFilters } from '@/lib/filters'
import { clickPatch, scopePatch } from './locations-map'

describe('map click = filter chip (as a table row click)', () => {
  it('country without admin-1 geometry: chip only', () => {
    expect(clickPatch([], 'country', 'FR')).toEqual({ f: 'country==FR' })
  })
  it('country with geometry: chip + drill-down + Regions tab in one patch', () => {
    const chips = parseFilters('device_type==mobile')
    expect(clickPatch(chips, 'country', 'DE')).toEqual({
      f: 'device_type==mobile;country==DE',
      geo: 'DE',
      tab: 'region',
      sort: undefined,
    })
  })
  it('region: region chip, replacing a previous region chip', () => {
    const chips = parseFilters('country==DE;region==DE-BE')
    expect(clickPatch(chips, 'region', 'DE-BY')).toEqual({ f: 'country==DE;region==DE-BY' })
  })
})

describe('scope switch', () => {
  it('world ↔ europe only changes geo', () => {
    expect(scopePatch([], 'world', 'europe', undefined)).toEqual({ geo: 'europe' })
    expect(scopePatch([], 'europe', 'world', 'city')).toEqual({ geo: undefined })
  })
  it('going up from a country drops its chips and the Regions tab, keeps the rest', () => {
    const chips = parseFilters('device_type==mobile;country==DE;region==DE-BY')
    expect(scopePatch(chips, 'DE', 'world', 'region')).toEqual({
      geo: undefined,
      f: 'device_type==mobile',
      tab: undefined,
      sort: undefined,
    })
    expect(scopePatch(parseFilters('country==DE,country==AT'), 'DE', 'europe', 'city')).toEqual({
      geo: 'europe',
      f: 'country==DE,country==AT',
      tab: 'city',
      sort: undefined,
    })
  })
})
