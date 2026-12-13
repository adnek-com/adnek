import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { areaById, dimensionName, METRICS } from '@/lib/areas'
import { formatMilliseconds } from '@/lib/format'
import { installGuides } from '../settings/tracking'
import { rate, VITALS } from './performance'
import { nextScript, parseParams, snippetAttr } from './tracking-api'

describe('tracking snippet', () => {
  // The snippets of a required and a cookieless site as the server builds them (sites.Snippet, snippet_test.go).
  const required =
    '<script defer src="https://t.example/adnek.js" data-site="4" data-require-consent="true" data-vitals="true" data-domains="example.com" data-cross-domain="a.example b.example"></script>'
  const cookieless =
    '<script defer src="https://t.example/adnek.js" data-site="4" data-cookieless="true" data-domains="example.com"></script>'

  it('wraps the one server snippet in every guide, unchanged', () => {
    for (const snippet of [required, cookieless]) {
      const g = Object.fromEntries(
        installGuides(4, snippet, 'https://t.example').map((x) => [x.id, x.code]),
      )
      expect(g.html).toBe(snippet)
      expect(g.gtm).toBe(snippet)
      expect(g.wordpress).toContain(`echo '${snippet}'`)
      expect(g.react).toContain(
        snippet
          .replace('<script defer ', '<Script ')
          .replace('></script>', ' strategy="afterInteractive" />'),
      )
    }
    expect(snippetAttr(required, 'data-cross-domain')).toBe('a.example b.example')
    expect(snippetAttr(cookieless, 'data-cross-domain')).toBe('')
    expect(nextScript(cookieless)).toContain('data-cookieless="true"')
  })

  // U-01: the snippet was built in four places, three of which dropped the consent attributes.
  it('is built nowhere in the web app: every call site reads it from the server', () => {
    const src = join(__dirname, '..', '..')
    const files = (dir: string): string[] =>
      readdirSync(dir).flatMap((f) => {
        const p = join(dir, f)
        if (statSync(p).isDirectory()) return files(p)
        return /\.tsx?$/.test(f) && !f.includes('.test.') ? [p] : []
      })
    for (const f of [
      'features/settings/tracking.tsx',
      'features/overview/overview.tsx',
      'components/layout/app-palette.tsx',
      'features/iam/setup-wizard.tsx',
    ])
      expect(readFileSync(join(src, f), 'utf8'), f).toMatch(/\b(useSnippet|fetchSnippet)\(/)
    for (const f of files(src))
      expect(readFileSync(f, 'utf8'), f).not.toMatch(
        /adnek\.js" data-site=|data-require-consent="true"'/,
      )
  })
})

describe('tracking extensions', () => {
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
