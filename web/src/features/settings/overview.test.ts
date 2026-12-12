import { describe, expect, it } from 'vitest'
import { factText } from '@/components/settings/page'
import {
  appsFact,
  countFact,
  goalsFact,
  membersFact,
  policiesFact,
  preferencesFact,
  privacyFact,
  securityFact,
  serviceAccountsFact,
  tokensFact,
  trackingFact,
} from './overview'

const NOW = Date.parse('2026-12-10T12:00:00Z')
const ago = (secs: number) => new Date(NOW - secs * 1000).toISOString()

describe('overview facts (settings.md §3 T1)', () => {
  it('tracking: receiving, stale, waiting', () => {
    expect(factText(trackingFact(ago(120), NOW))).toBe('● Receiving events · 2 min. ago')
    expect(factText(trackingFact(ago(4 * 86_400), NOW))).toBe('⚠ No events in 4 days')
    expect(factText(trackingFact(null, NOW))).toBe('Waiting for the first event')
  })

  it('members: people, invited, missing 2-step only when > 0', () => {
    const m = (mfa: boolean, disabled = false) => ({ mfa, disabled })
    expect(factText(membersFact([m(true), m(false), m(false, true)], 1))).toBe(
      '3 people · 1 invited · ⚠ 1 without 2-step verification',
    )
    expect(factText(membersFact([m(true)]))).toBe('1 person')
  })

  it('tokens warn when one expires within 14 days', () => {
    const inDays = (d: number) => new Date(NOW + d * 86_400_000).toISOString()
    expect(factText(tokensFact([{ expires_at: inDays(6) }, { expires_at: null }], NOW))).toBe(
      '2 tokens · ⚠ 1 expires in 6 days',
    )
    expect(factText(tokensFact([{ expires_at: inDays(60) }], NOW))).toBe('1 token')
    expect(factText(tokensFact([], NOW))).toBe('None yet')
  })

  it('status is never colour alone: every toned part carries a mark', () => {
    expect(factText(securityFact({ totp: true, passkeys: false }, 2, 3))).toBe(
      '✓ 2-step on · 2 passkeys · 3 sessions',
    )
    expect(factText(securityFact({ totp: false, passkeys: false }))).toBe('⚠ 2-step off')
    expect(factText(policiesFact({ mfa_required: true }))).toBe('✓ 2-step verification required')
    expect(factText(policiesFact({ mfa_required: false }))).toBe('2-step verification optional')
  })

  it('neutral facts', () => {
    expect(
      factText(goalsFact([{ archived: false }, { archived: false }, { archived: true }])),
    ).toBe('2 active · 1 archived')
    expect(factText(privacyFact({ retention_months: 25, respect_dnt: true }))).toBe(
      'Data kept 25 months · DNT/GPC honored',
    )
    expect(factText(appsFact([{ client_name: 'Claude Desktop' }, { client_name: 'Cursor' }]))).toBe(
      'Claude Desktop, Cursor',
    )
    expect(factText(appsFact([]))).toBe('None yet')
    // ui-review: one word for none (D3); collections never leave the fact cell empty.
    expect(factText(serviceAccountsFact([]))).toBe('None yet')
    expect(factText(countFact(0, '{count} alerts'))).toBe('None yet')
    expect(factText(countFact(2, '{count} alerts'))).toBe('2 alerts')
    expect(factText(preferencesFact('system', 'comfortable', 'DE'))).toBe(
      'System theme · Comfortable · English (DE)',
    )
  })
})
