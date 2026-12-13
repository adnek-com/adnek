import { describe, expect, it } from 'vitest'
import { honestLabel, turnsOn } from './cross-site-api'

const off = { cookieless: false, consented: false, user_ids: false }

describe('cross-site labels', () => {
  it('calls cookieless joins an estimate and names the exact mechanisms', () => {
    expect(honestLabel({ ...off, cookieless: true })).toBe('Estimated, same day only')
    expect(honestLabel({ ...off, consented: true, user_ids: true })).toBe(
      'Recognized for consented links and signed-in users',
    )
    expect(honestLabel({ ...off, cookieless: true, user_ids: true })).toContain(
      'exact for signed-in users',
    )
    expect(honestLabel(off)).toBe('')
  })

  it('needs the controller confirmation only when a mechanism turns on', () => {
    expect(turnsOn(off, { ...off, consented: true })).toBe(true)
    expect(turnsOn({ ...off, consented: true }, off)).toBe(false)
    expect(turnsOn({ ...off, user_ids: true }, { ...off, user_ids: true })).toBe(false)
  })
})
