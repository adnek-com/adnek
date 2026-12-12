import { describe, expect, it } from 'vitest'
import { areaById, dimensionName, METRICS } from '@/lib/areas'
import { formatMilliseconds } from '@/lib/format'
import { installGuides } from '../settings/tracking'
import { rate, VITALS } from './performance'
import { parseParams, siteSnippetAttrs, snippetAttrs } from './tracking-api'

describe('tracking extensions', () => {
  it('builds the snippet attributes of the extensions', () => {
    expect(snippetAttrs({ vitals: false, content: false, crossDomain: [] })).toBe('')
    expect(siteSnippetAttrs({ modules: ['performance', 'search'] })).toBe(
      ' data-vitals="true" data-heartbeat="0"',
    )
    expect(siteSnippetAttrs({ modules: ['behavior', 'content'] })).toBe(' data-content="true"')
    const attrs = snippetAttrs({
      vitals: true,
      content: true,
      crossDomain: ['a.example', 'b.example'],
    })
    expect(attrs).toBe(
      ' data-vitals="true" data-content="true" data-cross-domain="a.example b.example"',
    )
    const html = installGuides(4, 'https://t.example', false, attrs).find((g) => g.id === 'html')
    expect(html?.code).toBe(
      `<script defer src="https://t.example/adnek.js" data-site="4"${attrs}></script>`,
    )
  })

  it('parses site search parameters', () => {
    expect(parseParams(' Q, query  s,,q ')).toEqual(['q', 'query', 's'])
    expect(parseParams('')).toEqual([])
  })

  it('rates Web Vitals by the web.dev thresholds (inclusive good, exclusive poor)', () => {
    const [lcp, inp, cls] = VITALS
    expect(lcp && [rate(lcp, 2500), rate(lcp, 2501), rate(lcp, 4000), rate(lcp, 4001)]).toEqual([
      'good',
      'needs_improvement',
      'needs_improvement',
      'poor',
    ])
    expect(inp && rate(inp, 180)).toBe('good')
    expect(cls && rate(cls, 0.3)).toBe('poor')
  })

  it('formats milliseconds and names the new metrics and dimensions', () => {
    expect(formatMilliseconds(180, 'en-US')).toBe('180 ms')
    expect(formatMilliseconds(2430, 'en-US')).toBe('2.43 s')
    expect(formatMilliseconds(2500, 'en-US')).toBe('2.5 s')
    expect(METRICS.lcp_p75?.unit).toBe('milliseconds')
    expect(dimensionName('visit_props.plan')).toBe('plan')
    expect(dimensionName('search_keyword')).toBe('Search keyword')
    expect(areaById('users')?.perm).toBe('visits:read')
    expect(areaById('search')?.headline.kind).toBe('none') // the ledger figure query stays at 4
  })
})
