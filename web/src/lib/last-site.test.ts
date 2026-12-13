import { describe, expect, it } from 'vitest'
import { resolveSite } from './last-site'

const sites = [{ id: 1 }, { id: 2 }]

describe('resolveSite', () => {
  it('picks the URL or last-visited site everywhere', () => {
    expect(resolveSite(sites, 2, false)?.id).toBe(2)
    expect(resolveSite(sites, 2, true)?.id).toBe(2)
  })

  it('in settings, falls back to the first site (the one the site panes use)', () => {
    expect(resolveSite(sites, null, true)?.id).toBe(1)
    // A stale id (deleted site, other org) is the same as none.
    expect(resolveSite(sites, 99, true)?.id).toBe(1)
  })

  it('outside settings, falls back only to an org’s only site', () => {
    expect(resolveSite(sites, null, false)).toBeUndefined()
    expect(resolveSite([{ id: 5 }], null, false)?.id).toBe(5)
  })

  it('is undefined for an org without sites ("Choose a website or app")', () => {
    expect(resolveSite([], null, true)).toBeUndefined()
  })
})
