import { describe, expect, it } from 'vitest'
import {
  countryName,
  dimensionValueLabel,
  formatCount,
  formatDay,
  formatDayRange,
  formatDuration,
  formatMetric,
  formatMoney,
  formatPercent,
  formatPointsDelta,
  formatRatio,
  formatRelativeDelta,
  MISSING,
  middleTruncate,
} from './format'

const en = 'en-US'

describe('format', () => {
  it('counts: full below the context threshold, compact above', () => {
    expect(formatCount(23277, 'table', en)).toBe('23,277')
    expect(formatCount(999_999, 'kpi', en)).toBe('999,999')
    expect(formatCount(1_236_483, 'kpi', en)).toBe('1.24M')
    expect(formatCount(136_483, 'kpi-narrow', en)).toBe('136K')
    expect(formatCount(9_999, 'axis', en)).toBe('9,999')
    expect(formatCount(10_000, 'axis', en)).toBe('10K')
    expect(formatCount(undefined, 'table', en)).toBe(MISSING)
    expect(formatCount(Number.NaN, 'table', en)).toBe(MISSING)
  })

  it('ratio, percent and duration', () => {
    expect(formatRatio(3.6, en)).toBe('3.60')
    expect(formatPercent(0.042, en)).toBe('4.2%')
    expect(formatPercent(0.38, en)).toBe('38%')
    expect(formatPercent(-0.0004, en)).toBe('0%')
    expect(formatPercent(0, en)).toBe('0%')
    // One decimal below 10 %, so neighbours compare; 9.96 % rounds up to a whole "10%".
    expect(formatPercent(0.0198, en)).toBe('2.0%')
    expect(formatPercent(0.0996, en)).toBe('10%')
    // A real but tiny share is never "0%".
    expect(formatPercent(2 / 4490, en)).toBe('<\u00a00.1%')
    expect(formatPercent(2 / 4490, 'de-DE')).toBe('<\u00a00,1\u00a0%')
    expect(formatPercent(0.0198, 'de-DE')).toBe('2,0\u00a0%')
    expect(formatDuration(45)).toBe('45s')
    expect(formatDuration(134)).toBe('2m 14s')
    expect(formatDuration(3900)).toBe('1h 05m')
    expect(formatMetric(0.44, 'percent', 'table', en)).toBe('44%')
    expect(formatMetric(134, 'seconds')).toBe('2m 14s')
  })

  it('deltas: caps, flat band, decimals and percentage points (T4, T1)', () => {
    expect(formatRelativeDelta(0.124, en)).toBe('+12%')
    expect(formatRelativeDelta(-0.034, en)).toBe('-3.4%')
    expect(formatRelativeDelta(0.004, en)).toBe('0%')
    expect(formatRelativeDelta(34.1, en)).toBe('>999%')
    expect(formatPointsDelta(0.021, en)).toBe('+2.1 pp')
    expect(formatPointsDelta(-0.034, en)).toBe('-3.4 pp')
    expect(formatPointsDelta(0.0001, en)).toBe('0 pp')
  })

  it('dates and ranges are absolute and timezone-free', () => {
    expect(formatDay('2026-12-10', 'axis', en)).toBe('Dec 10')
    expect(formatDay('2026-12-10', 'tooltip', en)).toBe('Thu, Dec 10, 2026')
    expect(formatDayRange('2026-11-11', '2026-12-10', { locale: en }).replace(/\u2009/g, ' ')).toBe(
      'Nov 11 – Dec 10, 2026',
    )
    expect(
      formatDayRange('2026-11-11', '2026-12-10', { withYear: false, locale: en }).replace(
        /\u2009/g,
        ' ',
      ),
    ).toBe('Nov 11 – Dec 10')
  })

  it('en-DE: region digits and order, English words (§4.8 test case)', () => {
    expect(formatCount(23277, 'table', 'en-DE')).toBe('23.277')
    expect(formatDay('2026-12-10', 'medium', 'en-DE')).toBe('10 Dec 2026')
    expect(countryName('DE', 'en')).toBe('Germany')
    expect(countryName('US', 'en')).toBe('United States')
  })

  it('dimension labels never show "(none)" (T10)', () => {
    expect(dimensionValueLabel('referrer_host', '', 'en')).toBe('Direct / none')
    expect(dimensionValueLabel('country', '', 'en')).toBe('Unknown')
    expect(dimensionValueLabel('page_status', '', 'en')).toBe('Found')
    expect(dimensionValueLabel('page_status', '404', 'en')).toBe('404 Not found')
    expect(dimensionValueLabel('page', null, 'en')).toBe('Not set')
    expect(dimensionValueLabel('country', 'AT', 'en')).toBe('Austria')
    expect(dimensionValueLabel('channel', 'ai_assistant', 'en')).toBe('AI assistant')
    expect(dimensionValueLabel('channel', 'own_websites', 'en')).toBe('Own websites')
    expect(dimensionValueLabel('channel', 'other_websites', 'en')).toBe('Other websites')
    expect(dimensionValueLabel('device_type', 'desktop', 'en')).toBe('Desktop')
  })

  it('middle-truncates long paths', () => {
    expect(middleTruncate('/short')).toBe('/short')
    const t = middleTruncate('/docs/getting-started/installation/self-hosted-kubernetes', 30)
    expect(t).toHaveLength(30)
    expect(t).toContain('…')
    expect(t.endsWith('kubernetes')).toBe(true)
  })
})

describe('one locale rule for every figure (ui-review bug 2)', () => {
  it('en-DE: compact and axis currency use the region separators, like counts', () => {
    expect(formatCount(5170, 'compact', 'en-DE')).toBe('5,17K')
    expect(formatMoney(22348.85, 'EUR', 'compact', 'en-DE')).toBe('€22,3K')
    expect(formatMoney(1800, 'EUR', 'axis', 'en-DE')).toBe('€1.800')
    expect(formatMoney(22348.85, 'EUR', 'table', 'en-DE')).toBe('€22.348,85')
    expect(formatMoney(2_500_000, 'EUR', 'kpi', 'en-DE')).toBe('€2,5M')
    expect(formatMoney(22348.85, 'EUR', 'kpi', 'en-DE')).toBe('€22.349')
    expect(formatMoney(999.5, 'EUR', 'kpi', 'en-DE')).toBe('€999,50')
  })
  it('keeps native patterns untouched', () => {
    expect(formatMoney(1800, 'EUR', 'axis', 'de-DE')).toBe('1.800 €')
    expect(formatMoney(22348.85, 'USD', 'compact', 'en-US')).toBe('$22.3K')
    expect(formatMoney(-1234.5, 'USD', 'table', 'en-US')).toBe('-$1,234.50')
  })
  it('the ledger keeps 3 significant digits once abbreviated (m11)', () => {
    expect(formatCount(10_010, 'compact', 'en-DE')).toBe('10,0K')
    expect(formatCount(1_500, 'compact', 'en')).toBe('1.50K')
    expect(formatCount(42, 'compact', 'en')).toBe('42')
    expect(formatMoney(20_000, 'EUR', 'compact', 'en-DE')).toBe('€20,0K')
  })
  it('de-DE: never a rounded figure without a suffix (UX-05)', () => {
    // German compact has no thousands form: "25.300" would read as an exact count.
    expect(formatCount(25_269, 'compact', 'de-DE')).toBe('25.269')
    expect(formatCount(5_174, 'compact', 'de-DE')).toBe('5.174')
    expect(formatCount(1_234_567, 'compact', 'de-DE')).toMatch(/^1,23\sMio\.$/)
    expect(formatMoney(22_348.85, 'EUR', 'compact', 'de-DE')).toMatch(/^22\.349\s€$/)
    expect(formatMoney(22_348.85, 'EUR', 'compact', 'en-DE')).toBe('€22,3K')
  })
  it('a counted zero is 0, not the missing dash', () => {
    expect(formatCount(0, 'compact', 'en')).toBe('0')
    expect(formatCount(undefined, 'compact', 'en')).toBe('–')
  })
})
