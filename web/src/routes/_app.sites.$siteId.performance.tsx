import { createFileRoute } from '@tanstack/react-router'
import { PerformancePage } from '@/features/tracking/performance'

/** Behavior › Performance: Web Vitals of real visits. */
export const Route = createFileRoute('/_app/sites/$siteId/performance')({
  component: PerformancePage,
})
