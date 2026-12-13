import { describe, expect, it } from 'vitest'
import {
  adoption,
  appHosts,
  appIdError,
  appSiteErrors,
  crashCounts,
  flutterSetup,
} from './app-model'

describe('appIdError', () => {
  it('accepts bundle ids and package names', () => {
    for (const id of ['com.example.shop', 'com.Example.App', 'de.acme.my_app', 'io.x-y.z', ''])
      expect(appIdError(id)).toBeUndefined()
  })
  it('rejects what is no app id', () => {
    for (const id of ['shop', 'com.', '.com.x', '1com.x', 'com x.y', 'https://example.com'])
      expect(appIdError(id)).toMatch(/is not an app ID/)
  })
})

describe('appHosts', () => {
  it('uses the first id as domain and a different second one as extra host', () => {
    expect(appHosts('', '')).toBeUndefined()
    expect(appHosts(' com.a.ios ', '')).toEqual({ domain: 'com.a.ios' })
    expect(appHosts('', 'com.a.android')).toEqual({ domain: 'com.a.android' })
    expect(appHosts('com.a.App', 'com.a.app')).toEqual({ domain: 'com.a.App' })
    expect(appHosts('com.a.ios', 'com.a.android')).toEqual({
      domain: 'com.a.ios',
      extra: 'com.a.android',
    })
  })
})

describe('appSiteErrors', () => {
  const form = { name: 'Shop', domain: '', timezone: 'UTC', currency: 'EUR' }
  it('needs one app id, checks each, keeps the site field rules', () => {
    expect(appSiteErrors(form, '', '')).toEqual({
      ios: 'Enter the iOS bundle ID, the Android package name or both.',
    })
    expect(appSiteErrors(form, '', 'com.example.shop')).toEqual({})
    expect(Object.keys(appSiteErrors(form, 'shop', 'com.x'))).toEqual(['ios'])
    expect(Object.keys(appSiteErrors({ ...form, name: '' }, 'com.a.b', 'nope'))).toEqual([
      'name',
      'android',
    ])
  })
})

describe('flutterSetup', () => {
  it('names the instance origin and site id', () => {
    const s = flutterSetup(7, 'https://adnek.example.com')
    expect(s.pubspec).toContain('url: https://github.com/adnek-com/adnek-flutter.git')
    expect(s.main).toContain("endpoint: 'https://adnek.example.com', siteId: 7")
  })
})

describe('adoption', () => {
  const days = ['2026-12-01', '2026-12-02', '2026-12-03']
  const rows = [
    { date: '2026-12-01', app_version: '1.0', visitors: 9 },
    { date: '2026-12-01', app_version: '1.1', visitors: 1 },
    { date: '2026-12-02', app_version: '1.0', visitors: 4 },
    { date: '2026-12-02', app_version: '1.1', visitors: 6 },
    { date: '2026-12-02', app_version: '0.9', visitors: 0 },
  ]
  it('gives each top version its share of the day, null without visitors', () => {
    expect(adoption(rows, days, 'UTC')).toEqual([
      { version: '1.0', shares: [0.9, 0.4, null] },
      { version: '1.1', shares: [0.1, 0.6, null] },
      { version: '0.9', shares: [0, 0, null] },
    ])
  })
  it('keeps the top versions; days count every version', () => {
    const [only] = adoption(rows, days, 'UTC', 1)
    expect(only?.shares).toEqual([0.9, 0.4, null])
    expect(adoption(rows, days, 'UTC', 1)).toHaveLength(1)
  })
})

describe('crashCounts', () => {
  it('splits a group into crashes and handled exceptions', () => {
    expect(crashCounts({ crashes: 3, exceptions: 8 })).toEqual({ crashes: 3, handled: 5 })
    expect(crashCounts({ crashes: 0, exceptions: 2 })).toEqual({ crashes: 0, handled: 2 })
    expect(crashCounts(undefined)).toEqual({ crashes: 0, handled: 0 })
  })
})
