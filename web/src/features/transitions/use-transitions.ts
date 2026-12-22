import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useSite } from '@/features/report/site-context'
import { api, unwrap } from '@/lib/api/client'
import type { TransitionsQuery } from './transitions-model'

/**
 * One API call per focus change (§8), keyed by site, page, period, timezone and filters. While a
 * new focus loads, the previous result stays (dimmed by the view).
 */
export function useTransitions(page: string | undefined, limit = 10) {
  const { site, base, period, filterError } = useSite()
  const body: TransitionsQuery | undefined = page
    ? {
        page,
        ...period,
        timezone: base.timezone,
        ...(base.filters?.length ? { filters: base.filters } : {}),
        limit,
      }
    : undefined
  return useQuery({
    queryKey: ['transitions', site.id, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/transitions', {
          params: { path: { id: site.id } },
          body: body as TransitionsQuery,
        }),
      ),
    enabled: body !== undefined && !filterError,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
}
