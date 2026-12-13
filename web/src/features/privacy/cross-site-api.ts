import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { withReauth } from '@/features/iam/reauth'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { joinAnd, t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
/** GET /orgs/{id}: the organization with "Recognize visitors across websites and apps". */
export type OrgDetail = Json<paths['/api/v1/orgs/{org_id}']['get']['responses']['200']>
export type CrossSite = OrgDetail['cross_site_visitors']
export type Journeys = Json<paths['/api/v1/journeys']['get']['responses']['200']>

const orgKey = (orgId: number | undefined) => ['org', orgId, 'detail'] as const

export function useOrgDetail(orgId: number | undefined) {
  return useQuery({
    queryKey: orgKey(orgId),
    queryFn: () =>
      unwrap(api.GET('/api/v1/orgs/{org_id}', { params: { path: { org_id: orgId as number } } })),
    enabled: orgId !== undefined,
    staleTime: 60_000,
  })
}

/** PATCH the mechanisms (owner, step-up); turning one on needs the controller confirmation. */
export function useSaveCrossSite(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { cross_site_visitors: CrossSite; controller_confirmed?: boolean }) =>
      withReauth(() =>
        unwrap(api.PATCH('/api/v1/orgs/{org_id}', { params: { path: { org_id: orgId } }, body })),
      ),
    onSuccess: (org) => {
      qc.setQueryData(orgKey(orgId), org)
      void qc.invalidateQueries({ queryKey: ['site'] }) // snippets list the linked domains
      void qc.invalidateQueries({ queryKey: ['journeys'] })
    },
  })
}

/** People across a group's members, journeys between them and assisted conversions. */
export function useJourneys(siteId: number, period: Period | undefined, timezone: string) {
  return useQuery({
    queryKey: ['journeys', siteId, period, timezone],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/journeys', {
          params: {
            query: {
              site_id: siteId,
              from: period?.from as string,
              to: period?.to as string,
              timezone,
            },
          },
        }),
      ),
    enabled: period !== undefined,
    staleTime: 60_000,
  })
}

/** Whether a mechanism that is off now would be turned on (the owner then confirms the controller). */
export const turnsOn = (from: CrossSite, to: CrossSite) =>
  (Object.keys(to) as (keyof CrossSite)[]).some((k) => to[k] && !from[k])

/**
 * The honest label of figures across websites and apps: cookieless joins are an estimate within one
 * day; consented links and user IDs are exact where they apply. Empty when everything is off.
 */
export function honestLabel(s: CrossSite): string {
  const exact = [s.consented && t('consented links'), s.user_ids && t('signed-in users')].filter(
    Boolean,
  ) as string[]
  if (s.cookieless && exact.length === 0) return t('Estimated, same day only')
  if (s.cookieless)
    return t('Estimated (same day only), exact for {exact}', { exact: joinAnd(exact) })
  if (exact.length > 0) return t('Recognized for {exact}', { exact: joinAnd(exact) })
  return ''
}

/** Compliance presets that pause recognizing visitors on a website or app, by name. */
export const PAUSING_PRESETS: Record<string, string> = {
  cnil: t('CNIL exemption'),
  strict_eu: t('Strict EU'),
}
