import { describe, expect, it } from 'vitest'
import { hasModule, moduleOfPath, screenLabel } from './modules'

describe('moduleOfPath', () => {
  it('maps module reports and leaves core areas alone', () => {
    expect(moduleOfPath('/sites/1/ecommerce/products')).toBe('ecommerce')
    expect(moduleOfPath('/sites/1/transitions')).toBe('behavior')
    expect(moduleOfPath('/sites/12/search')).toBe('search')
    expect(moduleOfPath('/sites/1/pages')).toBeUndefined()
    expect(moduleOfPath('/sites/1')).toBeUndefined()
    expect(moduleOfPath('/settings/features')).toBeUndefined()
  })
  it('a roll-up has every module', () => {
    expect(hasModule({ modules: [], rollup: true }, 'funnels')).toBe(true)
    expect(hasModule({ modules: ['search'], rollup: false }, 'funnels')).toBe(false)
  })
})

describe('screenLabel', () => {
  it('says screen on app sites only', () => {
    const app = { profile: 'app' }
    expect(screenLabel('Pages', app)).toBe('Screens')
    expect(screenLabel('Pageviews', app)).toBe('Screen views')
    expect(screenLabel('Entry page', app)).toBe('Entry screen')
    expect(screenLabel('Countries', app)).toBe('Countries')
    expect(screenLabel('Pages', { profile: 'shop' })).toBe('Pages')
    expect(screenLabel('Pages')).toBe('Pages')
    expect(moduleOfPath('/sites/3/app/crashes')).toBe('app')
  })
})
