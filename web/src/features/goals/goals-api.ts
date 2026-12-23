import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, type Json, type Query, unwrap, unwrapEmpty } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { paths } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'
import { conditionsSummary } from './prop-conditions'

export type Goal = Json<
  paths['/api/v1/sites/{id}/goals']['get']['responses']['200']
>['goals'][number]
export type GoalFields = Json<paths['/api/v1/sites/{id}/goals']['post']['requestBody']>
export type MatchType = Goal['match_type']
type QueryFilter = NonNullable<Query['filters']>[number]

/** Per-goal metric ids of the semantic layer. */
export const goalMetric = (id: number, kind: 'conversions' | 'conversion_rate' | 'revenue') =>
  `goal:${id}:${kind}`

export const MATCH_TYPES: { value: MatchType; label: string; field: string; example: string }[] = [
  { value: 'path_equals', label: t('Page path is'), field: t('Path'), example: '/signup/done' },
  {
    value: 'path_starts_with',
    label: t('Page path starts with'),
    field: t('Path'),
    example: '/docs',
  },
  {
    value: 'path_contains',
    label: t('Page path contains'),
    field: t('Path'),
    example: '/thank-you',
  },
  {
    value: 'path_matches',
    label: t('Page path matches'),
    field: t('Pattern'),
    example: '/blog/*/comments',
  },
  { value: 'event_name', label: t('Custom event is'), field: t('Event name'), example: 'signup' },
  // Visit goals: the number is seconds or pageviews (≥).
  {
    value: 'visit_duration',
    label: t('Visit lasts at least'),
    field: t('Seconds'),
    example: '120',
  },
  { value: 'pages_per_visit', label: t('Pageviews at least'), field: t('Pageviews'), example: '5' },
  { value: 'manual', label: t('Tracker command'), field: '', example: '' },
]

/** Visit goals: decided over the whole visit; match_value is a number. */
export const isVisitGoal = (item: string) => item === 'visit_duration' || item === 'pages_per_visit'

/** The tracker call that converts a manual goal (Matomo: trackGoal). */
export const goalCommand = (id?: number) => `adnek('goal', ${id ?? '<id>'})`

/**
 * The query filter that selects visits a goal rule would match (the live preview); undefined for
 * visit, manual and pattern goals (no filter expresses them). ponytail: an approximation of the goal
 * evaluation: `event_name` also matches outlink/download targets.
 */
export function goalFilter(type: MatchType, value: string): QueryFilter | undefined {
  return goalFilters(type, value)?.[0]
}

/** goalFilter plus one filter per property condition (all event-level, so they meet on the same event). */
export function goalFilters(
  type: MatchType,
  value: string,
  conditions: { key: string; op: QueryFilter['op']; value: string }[] = [],
): QueryFilter[] | undefined {
  const op: Partial<Record<MatchType, QueryFilter['op']>> = {
    path_equals: 'eq',
    path_starts_with: 'starts_with',
    path_contains: 'contains',
  }
  if (type === 'event_name')
    return [
      { dimension: 'event_name', op: 'eq', values: [value] },
      ...conditions.map((c) => ({ dimension: `props.${c.key}`, op: c.op, values: [c.value] })),
    ]
  const o = op[type]
  return o ? [{ dimension: 'page', op: o, values: [value] }] : undefined
}

/** "Page path is /signup" — one line describing what converts. */
export function matchSummary(
  g: Pick<Goal, 'match_type' | 'match_value'> & { id?: number; conditions?: Goal['conditions'] },
): string {
  if (g.match_type === 'manual')
    return t('Tracker command {goalCommand}', { goalCommand: goalCommand(g.id) })
  const item = MATCH_TYPES.find((m) => m.value === g.match_type)
  const unit = g.match_type === 'visit_duration' ? t(' seconds') : ''
  const where = g.conditions?.length ? ` · ${conditionsSummary(g.conditions)}` : ''
  return `${item?.label ?? g.match_type} ${g.match_value}${unit}${where}`
}

/** All goals of a site, active first (archived ones included); shared by useGoals and route loaders. */
export const goalsQuery = (siteId: number | undefined) =>
  queryOptions({
    queryKey: keys.goals(siteId),
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/goals', { params: { path: { id: siteId as number } } })),
    staleTime: 30_000,
  })

export function useGoals(siteId: number | undefined) {
  return useQuery({
    ...goalsQuery(siteId),
    enabled: siteId !== undefined,
    select: (d) => d.goals ?? [],
  })
}

/** The Goals report's KPI strip. */
export const GOAL_KPIS = ['conversions', 'conversion_rate', 'visits']

/** Creates (no id) or changes a goal; refreshes goals and every figure, since conversions changed. */
export function useSaveGoal(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: Partial<GoalFields> & { id?: number; archived?: boolean }): Promise<Goal> =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/sites/{id}/goals', {
              params: { path: { id: siteId } },
              body: body as GoalFields,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/sites/{id}/goals/{goalId}', {
              params: { path: { id: siteId, goalId: id } },
              body: { ...body, conditions: body.conditions ?? undefined },
            }),
          ),
    onSuccess: (g) => {
      // The list shows the goal at once (the new row can take focus), then refetches.
      qc.setQueryData<{ goals: Goal[] | null }>(keys.goals(siteId), (d) => {
        if (!d) return d
        const all = d.goals ?? []
        return {
          goals: all.some((x) => x.id === g.id)
            ? all.map((x) => (x.id === g.id ? g : x))
            : [...all, g],
        }
      })
      qc.invalidateQueries({ queryKey: keys.goals(siteId) })
      qc.invalidateQueries({ queryKey: keys.query() })
    },
  })
}

/** Client-side mirror of the API's goal rules (the server validates again). */
export function goalErrors(f: {
  name: string
  match_type: string
  match_value: string
  value: string
}) {
  const e: Partial<Record<'name' | 'match_value' | 'value', string>> = {}
  const name = f.name.trim()
  const v = f.match_value.trim()
  if (!name) e.name = t('Enter a name.')
  else if ([...name].length > 100) e.name = t('Use at most 100 characters.')
  if (f.match_type === 'manual') {
    // converts on the goal's own id: nothing to enter
  } else if (isVisitGoal(f.match_type)) {
    const max = f.match_type === 'visit_duration' ? 86400 : 1000
    if (!/^\d+$/.test(v) || Number(v) < 1 || Number(v) > max)
      e.match_value = t('Enter a whole number from 1 to {max}.', { max })
  } else if (!v)
    e.match_value = f.match_type === 'event_name' ? t('Enter an event name.') : t('Enter a path.')
  else if ([...v].length > 512) e.match_value = t('Use at most 512 characters.')
  else if (f.match_type !== 'event_name' && !v.startsWith('/'))
    e.match_value = t('Paths start with “/”, e.g. /signup.')
  if (f.value.trim()) {
    const n = Number(f.value.replace(',', '.'))
    if (!Number.isFinite(n) || n < 0 || n >= 1e14) e.value = t('Enter an amount of 0 or more.')
  }
  return e
}

/** Deletes a goal for good (m9: offered for archived goals only); refreshes goals and figures. */
export function useDeleteGoal(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrapEmpty(
        api.DELETE('/api/v1/sites/{id}/goals/{goalId}', {
          params: { path: { id: siteId, goalId: id } },
        }),
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: keys.goals(siteId) })
      qc.invalidateQueries({ queryKey: keys.query() })
    },
  })
}
