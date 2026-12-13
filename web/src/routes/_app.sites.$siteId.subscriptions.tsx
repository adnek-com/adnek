import { createFileRoute } from '@tanstack/react-router'
import { SubscriptionsPage } from '@/features/subscriptions/subscriptions-page'

/** Conversions › Subscriptions. */
export const Route = createFileRoute('/_app/sites/$siteId/subscriptions')({
  component: SubscriptionsPage,
})
