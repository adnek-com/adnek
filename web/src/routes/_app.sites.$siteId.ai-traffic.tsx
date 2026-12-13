import { createFileRoute } from '@tanstack/react-router'
import { AITrafficPage } from '@/features/bots/ai-traffic-page'

/** Bots & AI › AI traffic. */
export const Route = createFileRoute('/_app/sites/$siteId/ai-traffic')({
  component: AITrafficPage,
})
