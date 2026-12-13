import { describe, expect, it } from 'vitest'
import { safeRedirect } from './auth'

describe('safeRedirect', () => {
  it('keeps same-origin paths', () => {
    for (const v of ['/', '/sites/1?from=2026-01-01', '/oauth/consent?client_id=x&q=a%20b#top'])
      expect(safeRedirect(v)).toBe(v)
  })
  it('refuses everything that can leave the origin', () => {
    for (const v of [
      '/%09/evil.example/',
      '/\t/evil.example',
      '/\n/evil.example',
      '/ /evil.example',
      '/\u007f/x',
      '/\\evil.example',
      '/x\\y',
      '//evil.example',
      '/%2F%2Fevil.example',
      '/%5Cevil.example',
      'https://evil.example',
      'javascript:alert(1)',
      'evil.example',
      '',
      `/${'a'.repeat(2048)}`,
      undefined,
      42,
    ])
      expect(safeRedirect(v), String(v)).toBeUndefined()
  })
})
