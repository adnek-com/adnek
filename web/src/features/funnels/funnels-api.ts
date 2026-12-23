import {
  keepPreviousData,
  queryOptions,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { api, type Json, type Site, unwrap, unwrapEmpty, useSites } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { paths } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'
import type { SiteState } from '@/lib/search-params'
import { conditionsError, conditionsSummary } from '../goals/prop-conditions'

export type Funnel = Json<
  paths['/api/v1/sites/{id}/funnels']['get']['responses']['200']
>['funnels'][number]
export type FunnelFields = Json<paths['/api/v1/sites/{id}/funnels']['post']['requestBody']>
export type FunnelStep = Funnel['steps'][number]
export type StepType = FunnelStep['type']
export type FunnelRun = Json<
  paths['/api/v1/sites/{id}/funnels/{funnelId}/run']['post']['requestBody']
>
export type FunnelResult = Json<
  paths['/api/v1/sites/{id}/funnels/{funnelId}/run']['post']['responses']['200']
>
export type FunnelHeadline = Json<
  paths['/api/v1/sites/{id}/funnels/run']['post']['responses']['200']
>['funnels'][number]
export type FunnelBatchRun = Json<paths['/api/v1/sites/{id}/funnels/run']['post']['requestBody']>
export type Definition = Pick<FunnelFields, 'steps' | 'window_seconds' | 'mode' | 'strict_order'>
type Goal = Json<paths['/api/v1/sites/{id}/goals']['get']['responses']['200']>['goals'][number]

export const STEP_TYPES: { value: StepType; label: string; field: string; example: string }[] = [
  { value: 'path_equals', label: t('Page is'), field: t('Path'), example: '/pricing' },
  { value: 'path_starts_with', label: t('Page starts with'), field: t('Path'), example: '/docs' },
  { value: 'path_contains', label: t('Page contains'), field: t('Path'), example: '/thank-you' },
  {
    value: 'path_matches',
    label: t('Page matches'),
    field: t('Pattern'),
    example: '/blog/*/comments',
  },
  { value: 'event_name', label: t('Event is'), field: t('Event name'), example: 'signup' },
  { value: 'goal_id', label: t('Goal'), field: t('Goal'), example: '' },
]

/** Time limits of the builder; 0 = the whole visit. */
export const WINDOWS: { value: number; label: string }[] = [
  { value: 0, label: t('No limit (whole visit)') },
  { value: 1800, label: t('30 minutes') },
  { value: 3600, label: t('1 hour') },
  { value: 86400, label: t('1 day') },
  { value: 604800, label: t('7 days') },
  { value: 1209600, label: t('14 days') },
  { value: 2592000, label: t('30 days') },
]

export const MAX_STEPS = 10
export const MIN_STEPS = 2

/** Empty-state templates (§3.1): open the builder pre-filled. */
export const TEMPLATES: { name: string; steps: FunnelStep[] }[] = [
  {
    name: 'Landing → Pricing → Signup',
    steps: [
      { type: 'path_equals', value: '/', label: t('Landing') },
      { type: 'path_equals', value: '/pricing', label: t('Pricing') },
      { type: 'path_equals', value: '/signup', label: t('Signup') },
    ],
  },
  {
    name: 'Docs onboarding',
    steps: [
      { type: 'path_equals', value: '/docs/getting-started', label: t('Getting started') },
      { type: 'path_equals', value: '/docs/api', label: t('API docs') },
    ],
  },
  {
    name: 'Blog to signup',
    steps: [
      { type: 'path_starts_with', value: '/blog', label: t('Blog') },
      { type: 'path_equals', value: '/signup', label: t('Signup') },
    ],
  },
]

/** "Page is /pricing", "Goal Signup" — what a step matches; on a group "Shop · Page is /cart". */
export function stepRule(
  s: FunnelStep,
  goalName?: (id: number) => string | undefined,
  siteName?: (id: number) => string | undefined,
): string {
  const on = s.site_id && siteName ? `${siteName(s.site_id) ?? `#${s.site_id}`} · ` : ''
  const item = STEP_TYPES.find((x) => x.value === s.type)
  if (s.type === 'goal_id') return `${on}Goal ${goalName?.(Number(s.value)) ?? `#${s.value}`}`
  const where = s.conditions?.length ? ` · ${conditionsSummary(s.conditions)}` : ''
  return `${on}${item?.label ?? s.type} ${s.value}${where}`
}

/** Steps on two different websites or apps: only "Across visits" can join them (a visit stays on one). */
export const spansSites = (steps: Pick<FunnelStep, 'site_id'>[]) =>
  new Set(steps.map((s) => s.site_id).filter(Boolean)).size > 1

/** The short name of a step: its label, else its value. */
export const stepName = (s: FunnelStep, goalName?: (id: number) => string | undefined) =>
  s.label ||
  (s.type === 'goal_id'
    ? (goalName?.(Number(s.value)) ?? t('Goal #{value}', { value: s.value }))
    : s.value)

/** "/ → /pricing → /signup" */
export const stepsSummary = (steps: FunnelStep[], goalName?: (id: number) => string | undefined) =>
  steps.map((s) => stepName(s, goalName)).join(' → ')

/** "Same visit · 30 minutes · direct order" — the options of a definition in words. */
export function optionsSummary(d: Partial<Definition>): string {
  const parts = [d.mode === 'across_visits' ? t('Across visits') : t('Same visit')]
  const w = WINDOWS.find((x) => x.value === (d.window_seconds ?? 0))
  if (d.window_seconds)
    parts.push(t('Within {window}', { window: w?.label ?? `${d.window_seconds} s` }))
  if (d.strict_order) parts.push(t('steps directly in a row'))
  return parts.join(' · ')
}

/** Moves step `from` to `to` (both in range); returns a new array. */
export function moveStep<T>(steps: T[], from: number, to: number): T[] {
  if (to < 0 || to >= steps.length || from === to) return steps
  const out = [...steps]
  const [s] = out.splice(from, 1)
  out.splice(to, 0, s as T)
  return out
}

/**
 * Fill of every step bar: the steps are one series, so one colour (design-system G9, ui-review;
 * it replaces the ordinal ramp, which drew step 1 and the last step in two different teals).
 */
export const STEP_FILL = 'bg-series-1'

/** Client-side mirror of the API's funnel rules (the server validates again), per step. */
export function funnelErrors(f: { name: string; steps: FunnelStep[] }) {
  const e: { name?: string; steps: (string | undefined)[] } = { steps: [] }
  const name = f.name.trim()
  if (!name) e.name = t('Enter a name.')
  else if ([...name].length > 100) e.name = t('Use at most 100 characters.')
  e.steps = f.steps.map((s) => {
    const v = s.value.trim()
    if (!v)
      return s.type === 'goal_id'
        ? t('Choose a goal.')
        : s.type === 'event_name'
          ? t('Enter an event name.')
          : t('Enter a path.')
    if ([...v].length > 512) return t('Use at most 512 characters.')
    if (s.type.startsWith('path_') && !v.startsWith('/'))
      return t('Paths start with “/”, e.g. /pricing.')
    if ((s.label ?? '').trim().length > 100) return t('Labels have at most 100 characters.')
    if (s.type === 'event_name' && s.conditions?.length) return conditionsError(s.conditions)
    return undefined
  })
  return e
}

export const hasErrors = (e: ReturnType<typeof funnelErrors>) =>
  Boolean(e.name) || e.steps.some(Boolean)

/** All funnels of a site, active first (archived ones included); shared by useFunnels and route loaders. */
export const funnelsQuery = (siteId: number | undefined) =>
  queryOptions({
    queryKey: keys.funnels(siteId),
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/funnels', { params: { path: { id: siteId as number } } })),
    staleTime: 30_000,
  })

export function useFunnels(siteId: number | undefined) {
  return useQuery({
    ...funnelsQuery(siteId),
    enabled: siteId !== undefined,
    select: (d) => d.funnels ?? [],
  })
}

/** The run body of a page: period, timezone and filter chips (+ breakdown, comparison); none while `f` is invalid. */
export function runBody(
  s: Pick<SiteState, 'base' | 'period' | 'comparison' | 'filterError'>,
  extra?: Pick<FunnelRun, 'breakdown'>,
  withCompare = false,
): FunnelRun | undefined {
  if (s.filterError) return undefined
  return {
    ...s.period,
    timezone: s.base.timezone,
    ...(s.base.filters?.length ? { filters: s.base.filters } : {}),
    ...(extra?.breakdown ? { breakdown: extra.breakdown } : {}),
    ...(withCompare && s.comparison ? { compare: s.comparison } : {}),
  }
}

/** Runs a saved funnel; the previous result stays while a new one loads. */
export function useFunnelRun(siteId: number, funnelId: number | undefined, body?: FunnelRun) {
  return useQuery({
    queryKey: keys.funnelRun(siteId, funnelId, body),
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/funnels/{funnelId}/run', {
          params: { path: { id: siteId, funnelId: funnelId as number } },
          body: body as FunnelRun,
        }),
      ),
    enabled: funnelId !== undefined && body !== undefined,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
}

/** The batch size of runFunnels (the API's cap). */
export const BATCH_MAX = 50

/** One batch query per 50 funnels; shared by useFunnelHeadlines and the route loader. */
export function funnelHeadlineQueries(
  siteId: number,
  ids: number[],
  body: Omit<FunnelBatchRun, 'ids'> | undefined,
) {
  const chunks: number[][] = []
  for (let i = 0; i < ids.length; i += BATCH_MAX) chunks.push(ids.slice(i, i + BATCH_MAX))
  return chunks.map((chunk) =>
    queryOptions({
      queryKey: keys.funnelRun(siteId, 'batch', chunk, body),
      queryFn: () =>
        unwrap(
          api.POST('/api/v1/sites/{id}/funnels/run', {
            params: { path: { id: siteId } },
            body: { ...(body as FunnelBatchRun), ids: chunk },
          }),
        ),
      staleTime: 60_000,
    }),
  )
}

/**
 * Entered / completed / conversion of the given funnels: one query per 50 funnels (runFunnels), so the list costs
 * one ClickHouse query and one query-limit slot instead of one per funnel. Keyed by funnel id.
 */
export function useFunnelHeadlines(
  siteId: number,
  ids: number[],
  body?: Omit<FunnelBatchRun, 'ids'>,
) {
  const results = useQueries({
    queries: funnelHeadlineQueries(siteId, ids, body).map((q) => ({
      ...q,
      enabled: body !== undefined,
      placeholderData: keepPreviousData,
    })),
  })
  const byId = new Map<number, FunnelHeadline>()
  for (const r of results) for (const h of r.data?.funnels ?? []) byId.set(h.id, h)
  return { byId, failed: results.find((r) => r.isError), pending: results.some((r) => r.isPending) }
}

/** Runs an unsaved definition (the builder's live preview). */
export function useFunnelPreview(siteId: number, body?: Definition & FunnelRun) {
  return useQuery({
    queryKey: ['funnel-preview', siteId, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/funnels/preview', {
          params: { path: { id: siteId } },
          body: body as Definition & FunnelRun,
        }),
      ),
    enabled: body !== undefined,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
    retry: false,
  })
}

/** Creates (no id) or changes a funnel; refreshes the list and every run. */
export function useSaveFunnel(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: Partial<FunnelFields> & { id?: number; archived?: boolean }): Promise<Funnel> =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/sites/{id}/funnels', {
              params: { path: { id: siteId } },
              body: body as FunnelFields,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/sites/{id}/funnels/{funnelId}', {
              params: { path: { id: siteId, funnelId: id } },
              body,
            }),
          ),
    onSuccess: (f) => {
      qc.setQueryData<{ funnels: Funnel[] | null }>(keys.funnels(siteId), (d) => {
        if (!d) return d
        const all = d.funnels ?? []
        return {
          funnels: all.some((x) => x.id === f.id)
            ? all.map((x) => (x.id === f.id ? f : x))
            : [...all, f],
        }
      })
      qc.invalidateQueries({ queryKey: keys.funnels(siteId) })
      qc.invalidateQueries({ queryKey: keys.funnelRun(siteId) })
    },
  })
}

export function useDeleteFunnel(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrapEmpty(
        api.DELETE('/api/v1/sites/{id}/funnels/{funnelId}', {
          params: { path: { id: siteId, funnelId: id } },
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.funnels(siteId) }),
  })
}

/** The funnel's counting unit inside a sentence ("a few visits"). */
export const unitWord = (unit: string) =>
  unit === 'visitors' ? t('visitors') : unit === 'people' ? t('people') : t('visits')

/** Goals of several websites and apps by id (the goal steps of a group's funnel). */
export function useGoalsOf(siteIds: number[]) {
  const ids = [...new Set(siteIds)].sort((a, b) => a - b)
  const results = useQueries({
    queries: ids.map((id) => ({
      queryKey: keys.goals(id),
      queryFn: () => unwrap(api.GET('/api/v1/sites/{id}/goals', { params: { path: { id } } })),
      staleTime: 30_000,
    })),
  })
  const byId = new Map<number, Goal>()
  for (const r of results) for (const g of r.data?.goals ?? []) byId.set(g.id, g)
  return byId
}

/** A group's funnel: website or app id → name (a step can name a member); undefined elsewhere. */
export function useSiteName(site: Site) {
  const sites = useSites().data
  return site.kind === 'group' ? (id: number) => sites?.find((s) => s.id === id)?.name : undefined
}
