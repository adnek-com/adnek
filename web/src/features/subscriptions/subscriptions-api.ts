import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type SubscriptionsReport = Json<
  paths['/api/v1/sites/{id}/subscriptions']['get']['responses']['200']
>
export type SubscriptionFigures = SubscriptionsReport['totals']

/** The Subscriptions report of a site in a period (`getSubscriptions`); off without a period. */
export function useSubscriptions(siteId: number, period: Period | undefined, timezone: string) {
  return useQuery({
    queryKey: ['subscriptions', siteId, period, timezone],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/subscriptions', {
          params: { path: { id: siteId }, query: { ...(period as Period), timezone } },
        }),
      ),
    enabled: period !== undefined,
    placeholderData: keepPreviousData,
  })
}

/** The four headline figures; the API's percentages become fractions (format.ts takes fractions). */
export function headline(f: SubscriptionFigures | undefined) {
  return {
    newSubscriptions: f?.new_subscriptions,
    trialToPaid: f?.trial_to_paid_rate == null ? undefined : f.trial_to_paid_rate / 100,
    mrr: f?.mrr,
    churned: f?.cancellations,
  }
}

/** Nothing was sent: no plan has a figure in the period (the report then shows the setup hint). */
export const isEmptyReport = (r: SubscriptionsReport | undefined) =>
  r !== undefined && r.plans.length === 0

/** ⌘K / ledger filter terms of the Subscriptions row. */
export const SUBSCRIPTION_ALIASES = ['subscriptions', 'mrr', 'trials', 'churn', 'renewals', 'plans']
