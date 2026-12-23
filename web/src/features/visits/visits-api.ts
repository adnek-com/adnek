import {
  infiniteQueryOptions,
  keepPreviousData,
  useInfiniteQuery,
  useQuery,
} from '@tanstack/react-query'
import { ApiError, api, type Json, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { type FilterChip, serializeFilters } from '@/lib/filters'

export type VisitList = Json<paths['/api/v1/sites/{id}/visits']['get']['responses']['200']>
export type Visit = VisitList['visits'][number]
export type VisitDetail = Json<
  paths['/api/v1/sites/{id}/visits/{visit_id}']['get']['responses']['200']
>
export type VisitAction = VisitDetail['action_list'][number]
export type VisitorProfile = Json<
  paths['/api/v1/sites/{id}/visitors/{visitor_id}']['get']['responses']['200']
>
export type UserProfile = Json<
  paths['/api/v1/sites/{id}/users/{user_id}']['get']['responses']['200']
>
/** What visitor and user profiles share: the visits and the totals over them. */
export type ProfileSummary = Omit<VisitorProfile, 'visitor_id' | 'persistent'>

/** What every visits-log request of the page shares: site, range (site time zone) and the `f` filter. */
export interface VisitsScope {
  siteId: number
  from: string
  to: string
  filter?: string
}

export const PAGE_SIZE = 25
/** the live poll interval. */
export const LIVE_MS = 10_000

const page = (s: VisitsScope, cursor?: string) =>
  unwrap(
    api.GET('/api/v1/sites/{id}/visits', {
      params: {
        path: { id: s.siteId },
        query: {
          from: s.from,
          to: s.to,
          limit: PAGE_SIZE,
          ...(s.filter ? { filter: s.filter } : {}),
          ...(cursor ? { cursor } : {}),
        },
      },
    }),
  )

/** 4xx answers are final (no access, log off, bad filter): no retries. */
const retry = (n: number, e: unknown) => !(e instanceof ApiError && e.status < 500) && n < 2

/** The scope of the page: the site, the period and the `f` filter chips. */
export const visitsScope = (siteId: number, period: Period, chips: FilterChip[]): VisitsScope => ({
  siteId,
  from: period.from,
  to: period.to,
  filter: serializeFilters(chips) || undefined,
})

/** Keyset pages of the visits log, newest first ("Load more visits"); shared by the route loader. */
export const visitPagesQuery = (s: VisitsScope) =>
  infiniteQueryOptions({
    queryKey: keys.visits(s),
    queryFn: ({ pageParam }) => page(s, pageParam),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor || undefined,
    retry,
    staleTime: 30_000,
  })

export function useVisitPages(s: VisitsScope, enabled: boolean) {
  return useInfiniteQuery({ ...visitPagesQuery(s), enabled, placeholderData: keepPreviousData })
}

/** Live mode: the newest page, polled every 10 s while `active` (paused on hover/focus). */
export function useVisitsHead(s: VisitsScope, active: boolean) {
  return useQuery({
    queryKey: ['visits-head', s],
    queryFn: () => page(s),
    enabled: active,
    refetchInterval: active ? LIVE_MS : false,
    refetchIntervalInBackground: false,
    retry,
  })
}

export const useVisit = (siteId: number, id: string, enabled: boolean) =>
  useQuery({
    queryKey: ['visit', siteId, id],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/visits/{visit_id}', {
          params: { path: { id: siteId, visit_id: id } },
        }),
      ),
    enabled,
    retry,
    staleTime: 60_000,
  })

export const useVisitor = (siteId: number, id: string | undefined) =>
  useQuery({
    queryKey: ['visitor', siteId, id],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/visitors/{visitor_id}', {
          params: { path: { id: siteId, visitor_id: id ?? '' } },
        }),
      ),
    enabled: Boolean(id),
    retry,
    staleTime: 60_000,
  })

/** The profile of one pseudonymised user id (64 hex): every visit with it, from every device. */
export const useUserProfile = (siteId: number, id: string | undefined) =>
  useQuery({
    queryKey: ['user-profile', siteId, id],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/users/{user_id}', {
          params: { path: { id: siteId, user_id: id ?? '' } },
        }),
      ),
    enabled: Boolean(id),
    retry,
    staleTime: 60_000,
  })

/**
 * The rows to show: the paged visits plus, in live mode, the polled newest ones. Union by id (the
 * polled row wins: a running visit gains actions), newest first.
 */
export function mergeVisits(head: readonly Visit[] | undefined, pages: readonly Visit[]): Visit[] {
  if (!head?.length) return [...pages]
  const byId = new Map<string, Visit>()
  for (const v of pages) byId.set(v.id, v)
  for (const v of head) byId.set(v.id, v)
  return [...byId.values()].sort((a, b) => Date.parse(b.start) - Date.parse(a.start))
}

/** "3fK9xQ": the visible part of an opaque visitor key. */
export const pseudonym = (key: string) => key.slice(0, 6)

/** "visitor_data" 403s: no visits:read, or the site's visitor log is off (§4). */
export const isNoAccess = (e: unknown) =>
  e instanceof ApiError && e.status === 403 && e.type === 'visitor_data'
