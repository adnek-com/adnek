// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { cleanProps, linkType } from './tracker'

describe('linkType', () => {
  const link = (href: string, download = false) => {
    const a = document.createElement('a')
    a.href = href
    if (download) a.setAttribute('download', '')
    return a
  }
  it.each([
    ['https://other.example/page', false, 'outlink'],
    [`${location.origin}/about`, false, undefined],
    ['/relative', false, undefined],
    ['/files/report.PDF', false, 'download'],
    ['https://cdn.example/app.zip?v=1', false, 'download'],
    ['/export', true, 'download'],
    ['mailto:a@example.com', false, undefined],
    ['javascript:void(0)', false, undefined],
    ['https://other.example/report.pdf.html', false, 'outlink'],
  ])('%s (download attr %s) -> %s', (href, dl, want) => {
    expect(linkType(link(href, dl))).toBe(want)
  })
})

describe('cleanProps', () => {
  it('drops invalid keys and nullish values, stringifies and truncates values', () => {
    expect(
      cleanProps({ plan: 'pro', n: 3, ok: true, 'bad key': 'x', nil: null, long: 'x'.repeat(300) }),
    ).toEqual({ plan: 'pro', n: '3', ok: 'true', long: 'x'.repeat(256) })
  })
  it('caps at 30 keys', () => {
    const p = Object.fromEntries(Array.from({ length: 40 }, (_, i) => [`k${i}`, i]))
    expect(Object.keys(cleanProps(p) ?? {})).toHaveLength(30)
  })
  it.each([undefined, null, 'str', 1, {}, { '': 'x' }])('%j -> undefined', (p) => {
    expect(cleanProps(p)).toBeUndefined()
  })
})
