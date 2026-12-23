import { describe, expect, it } from 'vitest'
import { OVERVIEW_KPIS } from '@/lib/areas'
import { withGoalKpis } from './goal-kpis'

describe('withGoalKpis', () => {
  it('adds Conversions to the Overview set once a goal exists, also for a copy of it', () => {
    expect(withGoalKpis([...OVERVIEW_KPIS], true)).toEqual([...OVERVIEW_KPIS, 'conversions'])
    expect(withGoalKpis(OVERVIEW_KPIS, true)).toEqual([...OVERVIEW_KPIS, 'conversions'])
  })

  it('keeps other sets and sites without goals as they are', () => {
    expect(withGoalKpis([...OVERVIEW_KPIS], false)).toEqual(OVERVIEW_KPIS)
    const shop = [...OVERVIEW_KPIS, 'revenue', 'orders']
    expect(withGoalKpis(shop, true)).toBe(shop)
  })
})
