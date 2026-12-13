import { describe, expect, it } from 'vitest'
import { dimensionColumns } from '@/features/report/breakdown'
import { dimensionName } from './areas'
import { errorMetricLabel, featureOfPath, hasFeature, screenLabel } from './features'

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
    // The exception_fingerprint dimension: Error group on websites, Crash group on apps.
    expect(dimensionName('exception_fingerprint')).toBe('Error group')
    expect(screenLabel(dimensionName('exception_fingerprint'), app)).toBe('Crash group')
    expect(screenLabel(dimensionName('exception_fingerprint'), { kind: 'website' })).toBe(
      'Error group',
    )
  })
})

describe('errorMetricLabel', () => {
  it('says errors on websites and keeps the catalog words on apps', () => {
    const web = { kind: 'website' as const }
    expect(errorMetricLabel('exceptions', web)).toBe('Errors')
    expect(errorMetricLabel('crashes', web)).toBe('Unhandled')
    expect(errorMetricLabel('crash_free_visits', web)).toBe('Error-free visits')
    expect(errorMetricLabel('visitors', web)).toBeUndefined()
    expect(errorMetricLabel('crashes', { kind: 'app' })).toBeUndefined()
    expect(errorMetricLabel('crashes')).toBeUndefined()
  })

  it('names the release dimension, never its id', () => {
    expect(
      dimensionColumns('exception_release', ['exceptions', 'crashes', 'visitors'], true, {
        kind: 'website',
      }).map((c) => c.header),
    ).toEqual(['Release', 'Errors', 'Unhandled', 'Visitors'])
    // Release numbers in the monospace face, like the error list.
    const [release] = dimensionColumns('exception_release', ['exceptions'])
    const cell = release?.render?.({ exception_release: '2026.12.2' }) as {
      props: { className: string; children: string }
    }
    expect(cell.props).toMatchObject({ className: 'font-mono text-callout', children: '2026.12.2' })
  })
})
