import { describe, expect, it } from 'vitest'
import { dropRows } from './drops'

describe('dropRows', () => {
  it('groups the bot kinds into one Bots row at the place of the largest kind', () => {
    const rows = dropRows([
      { reason: 'dnt', events: 9 },
      { reason: 'bot_search', events: 5 },
      { reason: 'host', events: 4 },
      { reason: 'bot_automation', events: 3 },
      { reason: 'uid_no_consent', events: 2 },
      { reason: 'bot_no_ua', events: 1 },
    ])
    expect(rows.map((r) => [r.reason, r.label, r.events])).toEqual([
      ['dnt', 'Do Not Track or Global Privacy Control', 9],
      ['bots', 'Bots', 9],
      ['host', 'Page on a host that isn’t allowed', 4],
    ])
    const kinds = rows[1]?.kinds ?? []
    expect(kinds.map((k) => [k.reason, k.label, k.events])).toEqual([
      ['bot_search', 'Search engines', 5],
      ['bot_automation', 'Scripts and headless browsers', 3],
      ['bot_no_ua', 'No user agent', 1],
    ])
    expect(kinds[0]?.fix).toBe('')
    expect(kinds[1]?.fix).toContain('curl')
  })

  it('has no Bots row without bots', () => {
    expect(dropRows([{ reason: 'rate', events: 1 }]).map((r) => r.reason)).toEqual(['rate'])
  })
})

describe('error tracking drop reasons', () => {
  it('names the key and exception reasons with a remedy', () => {
    const rows = dropRows([
      { reason: 'no_key', events: 3 },
      { reason: 'key_origin', events: 2 },
      { reason: 'exception_rate', events: 1 },
    ])
    expect(rows.map((r) => r.label)).toEqual([
      'No publishable key',
      'Key used on an origin that isn’t allowed',
      'Too many errors',
    ])
    expect(rows.every((r) => r.fix.length > 0)).toBe(true)
    expect(rows[0]?.fix).toContain('Accept events without a key')
  })
})

describe('no_key drops after the switch is on again', () => {
  it('drops the remedy: the events were dropped while it was off', () => {
    const [row] = dropRows([{ reason: 'no_key', events: 3 }], true)
    expect(row?.label).toBe('No publishable key')
    expect(row?.fix).toBe('')
  })
})
