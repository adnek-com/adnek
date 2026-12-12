import { createFileRoute } from '@tanstack/react-router'
import { InsightsPage } from '@/features/explore/insights-page'

/** Explore › Insights: movers and shakers between two periods. */
export const Route = createFileRoute('/_app/sites/$siteId/insights')({ component: InsightsPage })
