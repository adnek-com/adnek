import { createFileRoute } from '@tanstack/react-router'
import { BotsPage } from '@/features/bots/bots-page'

/** Bots & AI › Bots. */
export const Route = createFileRoute('/_app/sites/$siteId/bots')({
  component: BotsPage,
})
