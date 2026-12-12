import { createFileRoute } from '@tanstack/react-router'
import { EngagementPage } from '@/features/explore/engagement-page'

/** Behavior › Engagement: time of day, new vs returning, visit buckets. */
export const Route = createFileRoute('/_app/sites/$siteId/engagement')({
  component: EngagementPage,
})
