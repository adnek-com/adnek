import { useMemo } from 'react'
import { OVERVIEW_KPIS } from '@/lib/areas'
import { type Goal, useGoals } from './goals-api'

/** Whether the site has an active goal. */
export const hasActiveGoal = (goals: Goal[] | undefined) => goals?.some((g) => !g.archived) ?? false

/**
 * design-system §4.6: the Overview KPI set gains Conversions once a goal exists (7 KPIs at most;
 * Conversion rate lives in the Goals report). Pure, for the route loaders (first-queries.ts).
 */
export const withGoalKpis = (kpis: string[], hasGoal: boolean): string[] =>
  hasGoal && isOverviewSet(kpis) ? [...kpis, 'conversions'] : kpis

// By content: the Overview builds a fresh array (overviewKpis), area reports pass OVERVIEW_KPIS itself.
const isOverviewSet = (kpis: string[]) =>
  kpis.length === OVERVIEW_KPIS.length && kpis.every((k, i) => k === OVERVIEW_KPIS[i])

export function useWithGoalKpis(kpis: string[], siteId: number): string[] {
  const has = hasActiveGoal(useGoals(siteId).data)
  return useMemo(() => withGoalKpis(kpis, has), [kpis, has])
}
