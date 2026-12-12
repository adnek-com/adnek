import { useMemo } from 'react'
import { OVERVIEW_KPIS } from '@/lib/areas'
import { useGoals } from './goals-api'

/**
 * design-system §4.6: the Overview KPI set gains Conversions once a goal exists (7 KPIs at most;
 * Conversion rate lives in the Goals report).
 */
export function useWithGoalKpis(kpis: string[], siteId: number): string[] {
  const goals = useGoals(siteId)
  const has = goals.data?.some((g) => !g.archived) ?? false
  return useMemo(
    () => (has && kpis === OVERVIEW_KPIS ? [...kpis, 'conversions'] : kpis),
    [kpis, has],
  )
}
