import { afterEach, describe, expect, it, vi } from 'vitest'
import { isChunkError, reloadForNewVersion } from './stale-chunk'

describe('stale chunks after a deploy', () => {
  afterEach(() => {
    sessionStorage.clear()
  })

  it('recognises failed dynamic imports', () => {
    expect(isChunkError(new TypeError('Failed to fetch dynamically imported module: /a.js'))).toBe(
      true,
    )
    expect(isChunkError(new TypeError('Importing a module script failed.'))).toBe(true)
    expect(isChunkError(new Error('boom'))).toBe(false)
  })

  it('reloads once, not in a loop', () => {
    const reload = vi.fn()
    expect(reloadForNewVersion(100_000, reload)).toBe(true)
    expect(reloadForNewVersion(105_000, reload)).toBe(false)
    expect(reloadForNewVersion(120_000, reload)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(2)
  })
})
