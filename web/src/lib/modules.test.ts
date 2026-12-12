import { describe, expect, it } from 'vitest'
import { hasModule, moduleOfPath } from './modules'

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
