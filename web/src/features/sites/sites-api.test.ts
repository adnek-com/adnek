import { describe, expect, it } from 'vitest'
import { currencyForRegion, normalizeDomain, siteErrors, timeZoneOptions } from './sites-api'

describe('normalizeDomain', () => {
  it('reduces URLs to the host the API stores', () => {
    expect(normalizeDomain('  Shop.Example.COM ')).toBe('shop.example.com')
    expect(normalizeDomain('https://shop.example.com:8443/a?b')).toBe('shop.example.com')
    expect(normalizeDomain('bücher.de')).toBe('xn--bcher-kva.de')
    expect(normalizeDomain('example.com.')).toBe('example.com')
    expect(normalizeDomain('[2001:db8::1]')).toBe('2001:db8::1')
  })
  it('rejects what is not a host', () => {
    for (const bad of ['', '  ', 'exa mple.com', 'https://', 'user:pw@example.com']) {
      expect(normalizeDomain(bad)).toBeNull()
    }
  })
})

describe('siteErrors', () => {
  const ok = { name: 'Shop', domain: 'shop.example', timezone: 'Europe/Berlin', currency: 'EUR' }
  it('accepts a valid form', () => expect(siteErrors(ok)).toEqual({}))
  it('reports each invalid field', () => {
    const e = siteErrors({ name: ' ', domain: 'a b', timezone: '', currency: 'EURO' })
    expect(Object.keys(e).sort()).toEqual(['currency', 'domain', 'name', 'timezone'])
  })
})

describe('defaults', () => {
  it('picks the currency of the region', () => {
    expect(currencyForRegion('DE')).toBe('EUR')
    expect(currencyForRegion('US')).toBe('USD')
    expect(currencyForRegion('CH')).toBe('CHF')
    expect(currencyForRegion('')).toBe('EUR')
  })
  it('lists UTC and a stored zone the browser lacks', () => {
    const zones = timeZoneOptions('Etc/Unknown').map((o) => o.value)
    expect(zones).toContain('UTC')
    expect(zones).toContain('Etc/Unknown')
    expect(zones).toContain('Europe/Berlin')
  })
})
