import { createFileRoute } from '@tanstack/react-router'
import { TransitionsPage } from '@/features/transitions/transitions-page'

/** Behavior › Transitions; `page` is the focus page. */
export const Route = createFileRoute('/_app/sites/$siteId/transitions')({
  validateSearch: (s: Record<string, unknown>): { page?: string } =>
    typeof s.page === 'string' && s.page !== '' ? { page: s.page } : {},
  component: TransitionsPage,
})
