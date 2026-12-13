import { createFileRoute } from '@tanstack/react-router'
import { ExperimentsPage, type ExperimentsSearch } from '@/features/experiments/experiments-page'

/** Conversions › Experiments; `goal` is the compared goal (default the first active one). */
export const Route = createFileRoute('/_app/sites/$siteId/experiments')({
  validateSearch: (s: Record<string, unknown>): ExperimentsSearch => {
    const goal = Number(s.goal)
    return Number.isInteger(goal) && goal > 0 ? { goal } : {}
  },
  component: ExperimentsPage,
})
