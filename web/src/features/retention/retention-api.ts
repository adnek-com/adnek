import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ApiError, api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type RetentionQuery = Json<paths['/api/v1/sites/{id}/retention']['post']['requestBody']>
export type RetentionResult = Json<
  paths['/api/v1/sites/{id}/retention']['post']['responses']['200']
>
export type RetentionCohort = RetentionResult['cohorts'][number]
export type RetentionCell = RetentionCohort['cells'][number]
export type Condition = NonNullable<RetentionQuery['entry']>
export type Granularity = NonNullable<RetentionQuery['granularity']>
export type By = NonNullable<RetentionQuery['by']>

/** The cohort table of one site (website, app or group); 4xx answers are final. */
export function useRetention(siteId: number, q: RetentionQuery, enabled = true) {
  return useQuery({
    queryKey: ['retention', siteId, q],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/retention', { params: { path: { id: siteId } }, body: q }),
      ),
    enabled,
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
}

/** URL form of a condition: "first_visit", "goal_id:5", "event_name:workout". */
export function parseCondition(s: unknown, all: 'first_visit' | 'any_visit'): Condition {
  if (typeof s !== 'string') return { type: all }
  const [type, ...rest] = s.split(':')
  const value = rest.join(':')
  if ((type === 'goal_id' && /^\d+$/.test(value)) || (type === 'event_name' && value))
    return { type, value }
  return { type: all }
}

export const serializeCondition = (c: Condition): string | undefined =>
  c.type === 'first_visit' || c.type === 'any_visit' ? undefined : `${c.type}:${c.value ?? ''}`

/**
 * Cell fill strength (percent of the data colour mixed with transparent): proportional to the rate
 * relative to the table's largest rate, so small retention rates still read; at most 45 % keeps text
 * contrast in both themes.
 */
export function shade(rate: number, max: number): number {
  if (!(rate > 0) || !(max > 0)) return 0
  return Math.round(4 + 41 * Math.min(1, rate / max))
}
