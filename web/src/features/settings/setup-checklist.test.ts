import { describe, expect, it } from 'vitest'
import { factText } from '@/components/settings/page'
import { type ChecklistInput, checklistItems } from './setup-checklist'

const privacy = {
  allowed_hosts: ['timer.io'],
  consent_mode: 'optional' as const,
  user_id_enabled: true,
}
const drops = { available: true, dropped: 0, reasons: [], user_id_key: true }

const base: ChecklistInput = {
  site: {
    domain: 'example.com',
    tracking_host: 'analytics.example.com',
    tracking_host_strict: false,
    tracking_host_verified: true,
    last_event_at: '2026-12-13T10:00:00Z',
    kind: 'website',
  },
  snippet:
    '<script defer src="https://analytics.example.com/a.js" data-site="1" data-cookie-domain="example.com" data-domains="example.com timer.io"></script>',
  privacy,
  drops,
  hosts: [
    { host: 'example.com', pageviews: 1200 },
    { host: 'app.example.com', pageviews: 300 },
  ],
}

const byId = (i: ChecklistInput) =>
  Object.fromEntries(checklistItems(i).map((x) => [x.id, x])) as Record<
    string,
    ReturnType<typeof checklistItems>[number]
  >
const fact = (i: ChecklistInput, id: string) => {
  const f = byId(i)[id]?.fact
  return f ? factText(f) : undefined
}

describe('setup checklist (U-04)', () => {
  it('lists every item of a website with its pane, in order', () => {
    const items = checklistItems(base)
    expect(items.map((x) => [x.id, x.pane])).toEqual([
      ['domains', 'privacy'],
      ['internal', 'privacy'],
      ['tracking_host', 'tracking'],
      ['consent', 'privacy'],
      ['user_ids', 'privacy'],
      ['hosts', 'tracking'],
      ['drops', 'tracking'],
    ])
    expect(fact(base, 'domains')).toBe('example.com and its subdomains, plus timer.io')
    expect(fact(base, 'internal')).toBe('example.com, timer.io')
    expect(fact(base, 'tracking_host')).toBe('✓ analytics.example.com')
    expect(fact(base, 'consent')).toBe('Optional · shared across example.com')
    expect(fact(base, 'user_ids')).toBe('✓ Ready')
    expect(fact(base, 'drops')).toBe('✓ None in the last hour')
  })

  it('flags allowed hosts without events and a site that never sent one', () => {
    expect(fact(base, 'hosts')).toBe('2 hosts in 30 days · ⚠ No events from timer.io')
    expect(byId(base).hosts?.detail).toBe('example.com 1,200 · app.example.com 300')
    const none = { ...base, site: { ...base.site, last_event_at: null } }
    expect(fact(none, 'hosts')).toBe('⚠ Waiting for the first event')
  })

  it('names the missing user-ID precondition', () => {
    const off = { ...base, privacy: { ...privacy, user_id_enabled: false } }
    expect(fact(off, 'user_ids')).toBe('Off')
    const noKey = { ...base, drops: { ...drops, user_id_key: false } }
    expect(fact(noKey, 'user_ids')).toBe('✕ No ADNEK_SECRET_KEY on the server')
    const cookieless = { ...base, privacy: { ...privacy, consent_mode: 'cookieless' as const } }
    expect(fact(cookieless, 'user_ids')).toBe('⚠ Cookieless only ignores consent')
    const noConsent = {
      ...base,
      drops: { ...drops, reasons: [{ reason: 'uid_no_consent', events: 3 }] },
    }
    expect(fact(noConsent, 'user_ids')).toMatch(
      /^⚠ 3 user IDs in the last hour came without consent/,
    )
  })

  it('shows drops and consent drops; waits for data it does not have yet', () => {
    const dropped = {
      ...base,
      drops: {
        ...drops,
        dropped: 5,
        reasons: [
          { reason: 'consent', events: 4 },
          { reason: 'dnt', events: 1 },
        ],
      },
    }
    expect(fact(dropped, 'drops')).toBe('⚠ 5 events dropped in the last hour')
    expect(byId(dropped).drops?.detail).toBe(
      '4 × No consent · 1 × Do Not Track or Global Privacy Control',
    )
    expect(fact(dropped, 'consent')).toBe(
      'Optional · shared across example.com · ⚠ 4 events without consent dropped in the last hour',
    )
    const loading = { site: base.site }
    expect(
      checklistItems(loading).every((x) => ['tracking_host', 'hosts'].includes(x.id) || !x.fact),
    ).toBe(true)
  })

  it('skips the web-only items for an app', () => {
    const app = { ...base, site: { ...base.site, kind: 'app' as const, domain: 'com.example.app' } }
    expect(checklistItems(app).map((x) => x.id)).toEqual([
      'domains',
      'consent',
      'user_ids',
      'hosts',
      'drops',
    ])
    expect(fact(app, 'domains')).toBe('com.example.app, timer.io')
  })
})
