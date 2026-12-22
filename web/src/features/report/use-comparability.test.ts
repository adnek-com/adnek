import { describe, expect, it } from 'vitest'
import { checkComparability } from '@/lib/compare'
import { comparabilityFrom } from './use-comparability'

const comparison = { from: '2026-12-01', to: '2026-12-10' }
const days = (n: number) =>
  Array.from({ length: n }, (_, i) => ({
    date: `2026-12-${String(i + 1).padStart(2, '0')}`,
    visits: 5,
  }))

describe('comparabilityFrom', () => {
  it('blocks a previous period with an outage', () => {
    const c = comparabilityFrom(comparison, '2026-01-01', days(6), ['visits'], 'UTC')
    expect(c.previousDaysWithData).toBe(6)
    expect(checkComparability(c)).toMatchObject({ ok: false, reason: 'low-coverage' })
  })

  it('notes a single gap and passes a full period', () => {
    const one = comparabilityFrom(comparison, '2026-01-01', days(9), ['visits'], 'UTC')
    expect(checkComparability(one)).toMatchObject({ ok: true, partialNote: expect.any(String) })
    const full = comparabilityFrom(comparison, '2026-01-01', days(10), ['visits'], 'UTC')
    expect(checkComparability(full)).toEqual({ ok: true })
  })
})
