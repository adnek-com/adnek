import { describe, expect, it } from 'vitest'
import { hasModule, moduleOfPath, screenLabel } from './modules'

describe('moduleOfPath', () => {
  it('maps module reports and leaves core areas alone', () => {
    expect(moduleOfPath('/sites/1/ecommerce/products')).toBe('ecommerce')
    expect(moduleOfPath('/sites/1/transitions')).toBe('behavior')
    expect(moduleOfPath('/sites/12/search')).toBe('internal_search')
    expect(moduleOfPath('/sites/1/pages')).toBeUndefined()
    expect(moduleOfPath('/sites/1')).toBeUndefined()
    expect(moduleOfPath('/settings/features')).toBeUndefined()
  })
  it('a roll-up has every module', () => {
    expect(hasModule({ features: [], kind: 'group' }, 'funnels')).toBe(true)
    expect(hasModule({ features: ['internal_search'], kind: 'website' }, 'funnels')).toBe(false)
  })
})

describe('screenLabel', () => {
  it('says screen on app sites only', () => {
    const app = { kind: 'app' as const }
    expect(screenLabel('Pages', app)).toBe('Screens')
    expect(screenLabel('Pageviews', app)).toBe('Screen views')
    expect(screenLabel('Entry page', app)).toBe('Entry screen')
    expect(screenLabel('Countries', app)).toBe('Countries')
    expect(screenLabel('Pages', { kind: 'website' })).toBe('Pages')
    expect(screenLabel('Pages')).toBe('Pages')
    expect(moduleOfPath('/sites/3/app/crashes')).toBe('app')
  })
})
