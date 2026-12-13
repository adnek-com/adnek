import { describe, expect, it } from 'vitest'
import { honestLabel, sharingText } from './groups-api'

describe('site group labels', () => {
  it('calls cookieless joins an estimate and names the exact mechanisms', () => {
    expect(honestLabel({ cookieless: true, consented: false, user_ids: false })).toBe(
      'Estimated across sites, same day only',
    )
    expect(honestLabel({ cookieless: false, consented: true, user_ids: true })).toBe(
      'Joined across sites for consented links and signed-in users',
    )
    expect(honestLabel({ cookieless: true, consented: false, user_ids: true })).toContain(
      'exact for signed-in users',
    )
    expect(sharingText({ cookieless: true, consented: false, user_ids: true })).toBe(
      'Cookieless · User IDs',
    )
  })
})
