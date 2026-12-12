import { describe, expect, it } from 'vitest'
import {
  chipLabel,
  FilterSyntaxError,
  parseFilters,
  serializeFilters,
  toApiFilters,
} from './filters'

describe('filters (Matomo segment syntax ↔ chips ↔ API)', () => {
  it('round-trips chips through the f param', () => {
    const cases = [
      'country==DE,country==AT;device_type==mobile',
      'page=@%2Fblog;channel!=direct',
      'device_type!=tablet;device_type!=bot',
      'page=^%2Fdocs;referrer_host!@google',
      'title=~%5EPricing',
      'utm_campaign==spring%2C%20sale%3Bx',
      '',
    ]
    for (const f of cases) {
      expect(serializeFilters(parseFilters(f))).toBe(f)
    }
  })

  it('parses OR within a dimension into one chip, AND across chips', () => {
    expect(parseFilters('country==DE,country==AT;device_type==mobile')).toEqual([
      { dimension: 'country', op: 'is', values: ['DE', 'AT'] },
      { dimension: 'device_type', op: 'is', values: ['mobile'] },
    ])
  })

  it('merges consecutive negative terms of one dimension ("is none of")', () => {
    expect(parseFilters('device_type!=tablet;device_type!=bot')).toEqual([
      { dimension: 'device_type', op: 'is_not', values: ['tablet', 'bot'] },
    ])
  })

  it('decodes reserved characters in values', () => {
    expect(parseFilters('utm_campaign==spring%2C%20sale%3Bx')[0]?.values).toEqual([
      'spring, sale;x',
    ])
  })

  it('rejects terms chips cannot represent', () => {
    expect(() => parseFilters('country==DE,device_type==mobile')).toThrow(FilterSyntaxError)
    expect(() => parseFilters('country')).toThrow(FilterSyntaxError)
    expect(() => parseFilters('country!=DE,country!=AT')).toThrow(FilterSyntaxError)
    expect(() => parseFilters('page==%E0%A4%A')).toThrow(FilterSyntaxError)
  })

  it('maps chips to API filters', () => {
    expect(
      toApiFilters(
        parseFilters('country==DE,country==AT;device_type!=bot;page=@blog;page=^%2Fdocs'),
      ),
    ).toEqual([
      { dimension: 'country', op: 'in', values: ['DE', 'AT'] },
      { dimension: 'device_type', op: 'neq', values: ['bot'] },
      { dimension: 'page', op: 'contains', values: ['blog'] },
      { dimension: 'page', op: 'starts_with', values: ['/docs'] },
    ])
    expect(() => toApiFilters(parseFilters('title=~x'))).toThrow(FilterSyntaxError)
  })

  it('labels chips in plain words', () => {
    const names: Record<string, string> = { DE: 'Germany', AT: 'Austria', CH: 'Switzerland' }
    expect(
      chipLabel(
        { dimension: 'country', op: 'is', values: ['DE', 'AT'] },
        'Country',
        (v) => names[v] ?? v,
      ),
    ).toEqual({
      dimension: 'Country',
      operator: 'is',
      values: 'Germany or Austria',
    })
    expect(
      chipLabel(
        { dimension: 'country', op: 'is', values: ['DE', 'AT', 'CH'] },
        'Country',
        (v) => names[v] ?? v,
      ).values,
    ).toBe('Germany, Austria or Switzerland')
    expect(
      chipLabel({ dimension: 'device_type', op: 'is_not', values: ['tablet', 'bot'] }, 'Device'),
    ).toEqual({
      dimension: 'Device',
      operator: 'is none of',
      values: 'tablet, bot',
    })
  })
})
