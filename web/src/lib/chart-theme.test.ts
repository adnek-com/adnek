import { describe, expect, it } from 'vitest'
import { showLineSymbols } from './chart-theme'

describe('showLineSymbols', () => {
  it('shows symbols for short ranges and lone values between gaps only', () => {
    expect(showLineSymbols([1, 2])).toBe(true)
    expect(showLineSymbols([1, 2, 3])).toBe(false)
    expect(showLineSymbols([null, null, 0.9, 0.8])).toBe(false)
    expect(showLineSymbols([null, 0.9, null, null])).toBe(true)
    expect(showLineSymbols([null, null, 0.9])).toBe(true)
  })
})
