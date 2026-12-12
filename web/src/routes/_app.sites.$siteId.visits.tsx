import { createFileRoute } from '@tanstack/react-router'
import { VisitsPage } from '@/features/visits/visits-page'

/** Behavior › Visits log; `visitor` opens a visitor profile. */
export const Route = createFileRoute('/_app/sites/$siteId/visits')({
  validateSearch: (s: Record<string, unknown>): { visitor?: string } =>
    typeof s.visitor === 'string' && /^[\w-]{1,64}$/.test(s.visitor) ? { visitor: s.visitor } : {},
  component: VisitsPage,
})
