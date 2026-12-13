import { describe, expect, it } from 'vitest'
import { featureOfPath, hasFeature, screenLabel } from './features'

describe('featureOfPath', () => {
  it('maps feature reports and leaves core areas alone', () => {
    expect(featureOfPath('/sites/1/ecommerce/products')).toBe('ecommerce')
    expect(featureOfPath('/sites/1/transitions')).toBe('behavior')
    expect(featureOfPath('/sites/1/paths')).toBe('behavior')
    expect(featureOfPath('/sites/12/search')).toBe('internal_search')
    expect(featureOfPath('/sites/1/pages')).toBeUndefined()
    expect(featureOfPath('/sites/1')).toBeUndefined()
    expect(featureOfPath('/settings/features')).toBeUndefined()
  })
  it('a group has its own features', () => {
    expect(hasFeature({ features: [], kind: 'group' }, 'funnels')).toBe(false)
    expect(hasFeature({ features: ['funnels'], kind: 'group' }, 'funnels')).toBe(true)
    expect(hasFeature({ features: ['internal_search'], kind: 'website' }, 'funnels')).toBe(false)
  })
})

describe('screenLabel', () => {
  it('says screen on app sites only', () => {
    const app = { kind: 'app' as const }
    expect(screenLabel('Pages', app)).toBe('Screens')
    expect(screenLabel('Pageviews', app)).toBe('Screen views')
    expect(screenLabel('Entry page', app)).toBe('Entry screen')
    expect(screenLabel('Total with a pageview', app)).toBe('Total with a screen view')
    expect(screenLabel('Countries', app)).toBe('Countries')
    expect(screenLabel('Pages', { kind: 'website' })).toBe('Pages')
    expect(screenLabel('Pages')).toBe('Pages')
    expect(featureOfPath('/sites/3/app/crashes')).toBe('app')
  })
})
