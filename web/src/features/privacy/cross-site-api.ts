import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { joinAnd, t } from '@/lib/i18n'

/** Site groups: sites that share visitor identity, opt-in per group. */
export type SiteGroup = components['schemas']['SiteGroup']
export type GroupSharing = components['schemas']['GroupSharing']
export type SiteGroupFields = components['schemas']['SiteGroupFields']

export function useSiteGroups(orgId: number | undefined) {
  return useQuery({
    queryKey: ['site-groups', orgId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/site-groups', { params: { query: { org_id: orgId } } })).then(
        (r) => r.groups,
      ),
    enabled: orgId !== undefined,
    staleTime: 60_000,
  })
}

/** Create (no id) or change a group; the list refetches. */
export function useSaveSiteGroup(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: SiteGroupFields & { id?: number }) =>
      id
        ? unwrap(
            api.PATCH('/api/v1/site-groups/{groupId}', {
              params: { path: { groupId: id } },
              body: {
                name: body.name,
                site_ids: body.site_ids,
                sharing: body.sharing,
                controller_confirmed: body.controller_confirmed,
              },
            }),
          )
        : unwrap(api.POST('/api/v1/site-groups', { body: { ...body, org_id: orgId } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['site-groups', orgId] })
      void qc.invalidateQueries({ queryKey: ['site'] }) // members' snippets list the group's hosts
    },
  })
}

export function useDeleteSiteGroup(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { error, response } = await api.DELETE('/api/v1/site-groups/{groupId}', {
        params: { path: { groupId: id } },
      })
      if (!response.ok) await unwrap(Promise.resolve({ error, response }))
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['site-groups', orgId] })
      void qc.invalidateQueries({ queryKey: ['site'] }) // members' snippets list the group's hosts
    },
  })
}

export function useGroupJourneys(groupId: number, period: Period | undefined, timezone: string) {
  return useQuery({
    queryKey: ['group-journeys', groupId, period, timezone],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/site-groups/{groupId}/journeys', {
          params: {
            path: { groupId },
            query: { from: period?.from as string, to: period?.to as string, timezone },
          },
        }),
      ),
    enabled: period !== undefined,
    staleTime: 60_000,
  })
}

/** The on mechanisms in words, e.g. "Cookieless · Consented · User IDs". */
export function sharingText(s: GroupSharing): string {
  return [
    s.cookieless && t('Cookieless'),
    s.consented && t('Consented'),
    s.user_ids && t('User IDs'),
  ]
    .filter(Boolean)
    .join(' · ')
}

/**
 * The honest label of a group's cross-site figures (§3): cookieless joins are an estimate within one
 * day; consented links and user ids are exact where they apply.
 */
export function honestLabel(s: GroupSharing): string {
  const exact = [s.consented && t('consented links'), s.user_ids && t('signed-in users')].filter(
    Boolean,
  )
  if (s.cookieless && exact.length === 0) return t('Estimated across sites, same day only')
  if (s.cookieless)
    return t('Estimated across sites (same day only), exact for {exact}', {
      exact: joinAnd(exact as string[]),
    })
  return t('Joined across sites for {exact}', { exact: joinAnd(exact as string[]) })
}

/** Preset ids that keep a site out of identity sharing, by name. */
export const CONFLICT_PRESETS: Record<string, string> = {
  cnil: t('CNIL exemption'),
  strict_eu: t('Strict EU'),
}
