import { describe, expect, it } from 'vitest'
import { currentTab } from './app-shell'
import { ledgerMode } from './ledger'

describe('ledgerMode', () => {
  it('shows a site’s reports only under /sites/<id> (Add site is not the Overview)', () => {
    expect(ledgerMode('/sites/new', true)).toBe('sites')
    expect(ledgerMode('/sites', true)).toBe('sites')
    expect(ledgerMode('/sites/1', true)).toBe('reports')
    expect(ledgerMode('/sites/12/pages', true)).toBe('reports')
    expect(ledgerMode('/sites/1', false)).toBe('sites')
    expect(ledgerMode('/settings/general', true)).toBe('settings')
  })
})

describe('currentTab', () => {
  it('marks Reports on every page reached from the Reports page (M3)', () => {
    expect(currentTab('/sites/1')).toBe('overview')
    expect(currentTab('/sites/1/realtime')).toBe('realtime')
    expect(currentTab('/sites/1/reports')).toBe('reports')
    expect(currentTab('/sites/1/locations')).toBe('reports')
    expect(currentTab('/sites/1/goals/3')).toBe('reports')
    expect(currentTab('/settings/general')).toBe('reports')
    expect(currentTab('/sites')).toBe('reports')
  })
})
