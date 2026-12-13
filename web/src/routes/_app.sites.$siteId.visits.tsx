import { createFileRoute } from '@tanstack/react-router'
import { VisitsPage } from '@/features/visits/visits-page'

/** Behavior › Visits log; `visitor` opens a visitor profile, `user` a user profile (64-hex user id). */
export const Route = createFileRoute('/_app/sites/$siteId/visits')({
  validateSearch: (s: Record<string, unknown>): { visitor?: string; user?: string } => ({
    ...(typeof s.visitor === 'string' && /^[\w-]{1,64}$/.test(s.visitor)
      ? { visitor: s.visitor }
      : {}),
    ...(typeof s.user === 'string' && /^[0-9a-f]{64}$/.test(s.user) ? { user: s.user } : {}),
  }),
  component: VisitsPage,
})
