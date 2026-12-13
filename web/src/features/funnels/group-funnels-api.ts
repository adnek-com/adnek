import {
  keepPreviousData,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { api, type Site, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { eachDay, type Period } from '@/lib/dates'
import { t } from '@/lib/i18n'
import type { SiteGroup } from '../sites/groups-api'
import { nextUid } from './funnel-builder'

/** Saved cross-site funnels of a site group: steps on member sites, counting people. */
export type GroupFunnel = components['schemas']['GroupFunnel']
export type GroupFunnelStep = components['schemas']['GroupFunnelStep']
export type GroupFunnelResult = components['schemas']['GroupFunnelResult']
export type GroupFunnelFigures = components['schemas']['GroupFunnelFigures']
export type GroupFunnelHeadline = components['schemas']['GroupFunnelHeadlineRow']
type Goal = components['schemas']['Goal']

/** The longest period a cross-site funnel runs over (the API's limit). */
export const MAX_GROUP_DAYS = 92

/** Time limits of the cross-site builder, in days. */
export const GROUP_WINDOWS: { value: number; label: string }[] = [
  { value: 1, label: t('1 day') },
  { value: 7, label: t('7 days') },
  { value: 14, label: t('14 days') },
  { value: 30, label: t('30 days') },
]

/** What a step matches: any page of its site, a path prefix, or a goal of its site. */
export type StepKind = 'any' | 'path' | 'goal'

/** A step as the builder edits it. */
export type StepRow = {
  uid: number
  site_id: number
  kind: StepKind
  path: string
  goal_id?: number
  label: string
}

export const kindOf = (s: GroupFunnelStep): StepKind =>
  s.goal_id ? 'goal' : s.path ? 'path' : 'any'

export const toRows = (steps: GroupFunnelStep[]): StepRow[] =>
  steps.map((s) => ({
    uid: nextUid(),
    site_id: s.site_id,
    kind: kindOf(s),
    path: s.path ?? '',
    goal_id: s.goal_id || undefined,
    label: s.label ?? '',
  }))

/** The API steps of rows: trimmed, only the field the kind uses. */
export const fromRows = (rows: StepRow[]): GroupFunnelStep[] =>
  rows.map((r) => ({
    site_id: r.site_id,
    ...(r.kind === 'path' && r.path.trim() ? { path: r.path.trim() } : {}),
    ...(r.kind === 'goal' && r.goal_id ? { goal_id: r.goal_id } : {}),
    ...(r.label.trim() ? { label: r.label.trim() } : {}),
  }))

/** A new row on site_id (any page). */
export const newRow = (site_id: number): StepRow => ({
  uid: nextUid(),
  site_id,
  kind: 'any',
  path: '',
  label: '',
})

/** A new funnel: step 1 on the first member, step 2 on the second (members in the order given). */
export const newFunnelRows = (members: number[]): StepRow[] => [
  newRow(members[0] ?? 0),
  newRow(members[1] ?? members[0] ?? 0),
]

/** "Add step" copies the previous step's site. */
export const nextRow = (last: StepRow | undefined, members: number[]): StepRow =>
  newRow(last?.site_id ?? members[0] ?? 0)

/** Another site for a step: a goal belongs to its site, so it is cleared. */
export const withSite = (r: StepRow, site_id: number): StepRow =>
  r.site_id === site_id ? r : { ...r, site_id, goal_id: undefined }

/** Client-side mirror of the API's rules (the server validates again), per step. */
export function groupFunnelErrors(f: { name: string; steps: StepRow[] }) {
  const e: { name?: string; steps: (string | undefined)[] } = { steps: [] }
  const name = f.name.trim()
  if (!name) e.name = t('Enter a name.')
  else if ([...name].length > 100) e.name = t('Use at most 100 characters.')
  e.steps = f.steps.map((s) => {
    if (s.kind === 'goal' && !s.goal_id) return t('Choose a goal.')
    if (s.kind === 'path') {
      const v = s.path.trim()
      if (!v) return t('Enter a path.')
      if (!v.startsWith('/')) return t('Paths start with “/”, e.g. /pricing.')
      if (v.length > 1024) return t('Use at most 1,024 characters.')
    }
    if ([...s.label.trim()].length > 100) return t('Labels have at most 100 characters.')
    return undefined
  })
  return e
}

export const hasGroupErrors = (e: ReturnType<typeof groupFunnelErrors>) =>
  Boolean(e.name) || e.steps.some(Boolean)

type Names = {
  siteName: (id: number) => string
  goalName: (id: number) => string | undefined
}

/** The short name of a step: its label, else its path, goal or "Any page". */
export function groupStepName(s: GroupFunnelStep, { goalName }: Pick<Names, 'goalName'>): string {
  if (s.label) return s.label
  if (s.goal_id) return goalName(s.goal_id) ?? t('Goal #{value}', { value: s.goal_id })
  return s.path || t('Any page')
}

/** "Acme Shop · Page starts with /pricing", "Acme Shop · Goal Purchase", "Acme Blog · Any page". */
export function groupStepRule(s: GroupFunnelStep, { siteName, goalName }: Names): string {
  const rule = s.goal_id
    ? `${t('Goal')} ${goalName(s.goal_id) ?? `#${s.goal_id}`}`
    : s.path
      ? `${t('Page starts with')} ${s.path}`
      : t('Any page')
  return `${siteName(s.site_id)} · ${rule}`
}

/** "Acme Blog /blog/ → Acme Shop Purchase" */
export const groupStepsSummary = (steps: GroupFunnelStep[], { siteName, goalName }: Names) =>
  steps
    .map((s) =>
      [siteName(s.site_id), s.goal_id ? (goalName(s.goal_id) ?? `#${s.goal_id}`) : s.path]
        .filter(Boolean)
        .join(' '),
    )
    .join(' → ')

/**
 * The figures FunnelBars and the Stats read: count = people, shares of step 1. Never the server's `rate`
 * (a rounded percentage); no median (cross-site funnels have none).
 */
export function toFigures(r: GroupFunnelFigures) {
  const first = r.steps[0]?.people ?? 0
  const steps = r.steps.map((s) => ({
    count: s.people,
    from_first: first ? s.people / first : 0,
    median_seconds_to_next: null,
  }))
  return {
    steps,
    total: first,
    entered: first,
    completed: r.steps[r.steps.length - 1]?.people ?? 0,
  }
}

/** The group's zone: that of its member with the lowest site id (the day its cookieless ids share). */
export function groupZone(group: Pick<SiteGroup, 'site_ids'>, sites: Site[]): string {
  const first = Math.min(...group.site_ids)
  return sites.find((s) => s.id === first)?.timezone || 'UTC'
}

/** Whether a period is too long to run (> 92 days). */
export const tooLong = (p: Period) => eachDay(p).length > MAX_GROUP_DAYS

/** With cookieless sharing only, steps on different sites join only on the same day. */
export const sameDayOnly = (s: SiteGroup['sharing']) => s.cookieless && !s.consented && !s.user_ids

export function useSiteGroup(groupId: number) {
  return useQuery({
    queryKey: ['site-group', groupId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/site-groups/{groupId}', { params: { path: { groupId } } })),
    staleTime: 60_000,
    retry: false,
  })
}

export function useGroupFunnels(groupId: number | undefined) {
  return useQuery({
    queryKey: ['group-funnels', groupId],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/site-groups/{groupId}/funnels', {
          params: { path: { groupId: groupId as number } },
        }),
      ),
    enabled: groupId !== undefined,
    select: (d) => d.funnels ?? [],
    staleTime: 30_000,
    retry: false,
  })
}

type RunBody = components['schemas']['GroupFunnelRunBody']

/** Runs a saved funnel; the previous result stays while a new one loads. */
export function useGroupFunnelRun(groupId: number, funnelId: number | undefined, body?: RunBody) {
  return useQuery({
    queryKey: ['group-funnel-run', groupId, funnelId, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/site-groups/{groupId}/funnels/{funnelId}/run', {
          params: { path: { groupId, funnelId: funnelId as number } },
          body: body as RunBody,
        }),
      ),
    enabled: funnelId !== undefined && body !== undefined,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
}

/** Entered / completed / conversion of a group's funnels: one batch per 50 (runGroupFunnels). Keyed by id. */
export function useGroupFunnelHeadlines(
  groupId: number,
  ids: number[],
  body?: Omit<components['schemas']['GroupFunnelBatchBody'], 'ids'>,
) {
  const chunks: number[][] = []
  for (let i = 0; i < ids.length; i += 50) chunks.push(ids.slice(i, i + 50))
  const results = useQueries({
    queries: chunks.map((chunk) => ({
      queryKey: ['group-funnel-run', groupId, 'batch', chunk, body],
      queryFn: () =>
        unwrap(
          api.POST('/api/v1/site-groups/{groupId}/funnels/run', {
            params: { path: { groupId } },
            body: { ...(body as components['schemas']['GroupFunnelBatchBody']), ids: chunk },
          }),
        ),
      enabled: body !== undefined,
      staleTime: 60_000,
      placeholderData: keepPreviousData,
    })),
  })
  const byId = new Map<number, GroupFunnelHeadline>()
  for (const r of results) for (const h of r.data?.funnels ?? []) byId.set(h.id, h)
  return { byId, failed: results.find((r) => r.isError) }
}

type Query = components['schemas']['GroupFunnelQuery']

/** Runs unsaved steps on the ad-hoc endpoint (the builder's preview). */
export function useGroupFunnelPreview(groupId: number, body?: Query) {
  return useQuery({
    queryKey: ['group-funnel-preview', groupId, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/site-groups/{groupId}/funnel', {
          params: { path: { groupId } },
          body: body as Query,
        }),
      ),
    enabled: body !== undefined,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
    retry: false,
  })
}

type Fields = components['schemas']['GroupFunnelFields']

/** Creates (no id) or changes a funnel; refreshes the list and every run. */
export function useSaveGroupFunnel(groupId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: Fields & { id?: number }): Promise<GroupFunnel> =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/site-groups/{groupId}/funnels', {
              params: { path: { groupId } },
              body,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/site-groups/{groupId}/funnels/{funnelId}', {
              params: { path: { groupId, funnelId: id } },
              body,
            }),
          ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['group-funnels', groupId] })
      qc.invalidateQueries({ queryKey: ['group-funnel-run', groupId] })
    },
  })
}

export function useDeleteGroupFunnel(groupId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { error, response } = await api.DELETE(
        '/api/v1/site-groups/{groupId}/funnels/{funnelId}',
        { params: { path: { groupId, funnelId: id } } },
      )
      if (!response.ok) await unwrap(Promise.resolve({ error, response })) // 204 has no body
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['group-funnels', groupId] }),
  })
}

/** Goal id → goal over the goals of several sites (one cached query per site, as useGoals). */
export function useGoalsOf(siteIds: number[]) {
  const ids = [...new Set(siteIds)].sort((a, b) => a - b)
  const results = useQueries({
    queries: ids.map((id) => ({
      queryKey: ['goals', id],
      queryFn: () => unwrap(api.GET('/api/v1/sites/{id}/goals', { params: { path: { id } } })),
      staleTime: 30_000,
    })),
  })
  const byId = new Map<number, Goal>()
  for (const r of results) for (const g of r.data?.goals ?? []) byId.set(g.id, g)
  return byId
}
