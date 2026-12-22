import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { isValidElement } from 'react'
import { afterEach, describe, expect, it } from 'vitest'
import { dimensionValueLabel, formatDuration } from '../format'
import { de } from './de'
import { en } from './en'
import { initI18n, joinAnd, joinOr, lower, type Message, t, tr } from './index'

afterEach(() => initI18n('en'))

const forms = (m: Message) => (typeof m === 'string' ? [m] : [m.one, m.other])
const placeholders = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map((x) => x[1]).sort()

describe('i18n catalogs', () => {
  // de.ts is typed against en.ts (missing or extra keys fail the typecheck); this also catches
  // a translation that drops or renames a placeholder.
  it('German has every English key with the same placeholders', () => {
    const bad: string[] = []
    for (const [key, value] of Object.entries(en) as [keyof typeof en, Message][]) {
      const want = placeholders(forms(value).join(' '))
      const deValue = de[key]
      if (deValue === undefined) {
        bad.push(`missing: ${key}`)
        continue
      }
      for (const f of forms(deValue)) {
        if (!f.trim()) bad.push(`empty: ${key}`)
        const got = placeholders(f)
        // A plural form may leave out {count}-free words, but never invent or lose a placeholder
        // other than {article} (German has no a/an).
        const need = want.filter((p) => p !== 'article')
        if (need.some((p) => !got.includes(p)) || got.some((p) => !want.includes(p)))
          bad.push(`${key} → ${f}`)
      }
    }
    expect(bad).toEqual([])
  })

  it('English values match their keys except plurals', () => {
    const bad = Object.entries(en).filter(
      ([k, v]) => typeof v === 'string' && v !== k && !k.includes('|'),
    )
    expect(bad).toEqual([])
  })

  // t() only takes literal keys (K extends MessageKey), so a key no source file quotes is dead:
  // usually the leftover of a sentence rewritten as one key.
  it('has no key that no source file uses', () => {
    const files = (dir: string): string[] =>
      readdirSync(dir).flatMap((f) => {
        const p = join(dir, f)
        if (statSync(p).isDirectory()) return f === 'i18n' ? [] : files(p)
        return /\.tsx?$/.test(f) && !f.endsWith('.gen.ts') ? [p] : []
      })
    const code = files(join(__dirname, '../..'))
      .map((p) => readFileSync(p, 'utf8'))
      .join('\n')
    // The key as a source literal: backslashes and line breaks escaped, in either quote style.
    const quoted = (k: string) => {
      const s = k.replace(/\\/g, '\\\\').replace(/\n/g, '\\n')
      return code.includes(`'${s.replace(/'/g, "\\'")}'`) || code.includes(`"${s}"`)
    }
    expect(Object.keys(en).filter((k) => !quoted(k))).toEqual([])
  }, 30_000)
})

describe('t', () => {
  it('interpolates, formats numbers and picks plural forms', () => {
    expect(t('Switch to {name}', { name: 'Shop' })).toBe('Switch to Shop')
    expect(t('{count} visits', { count: 1 })).toBe('1 visit')
    expect(t('{count} visits', { count: 1234 })).toMatch(/^1.234 visits$/)
    expect(t('Switch to {name}', { name: undefined })).toBe('Switch to ')
  })

  it('switches to German after initI18n("de")', async () => {
    await initI18n('de')
    expect(t('Save')).toBe('Speichern')
    expect(t('{count} visits', { count: 1 })).toBe('1 Besuch')
    expect(t('{count} visits', { count: 2 })).toBe('2 Besuche')
    expect(document.documentElement.lang).toBe('de')
    expect(lower('Besuche')).toBe('Besuche')
    expect(joinAnd(['A', 'B', 'C'])).toBe('A, B und C')
  })

  it('formats durations and regions in German', async () => {
    await initI18n('de')
    expect(formatDuration(45)).toBe('45 s')
    expect(formatDuration(75)).toBe('1 Min. 15 s')
    expect(formatDuration(3900)).toBe('1 Std. 05 Min.')
    expect(dimensionValueLabel('region', 'DE-BY', 'de')).toBe('Bayern')
    expect(dimensionValueLabel('region', 'DE-BY', 'en')).toBe('Bavaria')
  })

  it('lower-cases labels and joins lists in English', () => {
    expect(lower('Visits')).toBe('visits')
    expect(joinAnd(['a', 'b', 'c'])).toBe('a, b and c')
    expect(joinOr(['a', 'b'])).toBe('a or b')
  })

  it('tr places React nodes', () => {
    const parts = tr('Go to the {link} or press {keys} to search.', {
      link: 'Overview',
      keys: '⌘K',
    }) as unknown[]
    expect(parts.filter(isValidElement)).toHaveLength(2)
  })
})

describe('t placeholders (compile time)', () => {
  it('requires every placeholder of a literal key', () => {
    // @ts-expect-error -- "{name}" would render literally
    expect(t('Remove {name}')).toBe('Remove {name}')
    // @ts-expect-error -- misspelt variable
    t('Remove {name}', { nmae: 'x' })
    expect(t('Remove {name}', { name: 'Shop' })).toBe('Remove Shop')
    // @ts-expect-error -- tr checks its placeholders too
    tr('Switched to {name}', {})
    const dynamic = 'Remove {name}' as Parameters<typeof t>[0]
    expect(t(dynamic)).toBe('Remove {name}') // run-time keys stay loose
  })
})
