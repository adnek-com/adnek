import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, type Query, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type Dashboard = Json<paths['/api/v1/dashboards/{id}']['get']['responses']['200']>
export type Widget = Dashboard['widgets'][number]
export type WidgetType = Widget['type']
export type WidgetData = Json<paths['/api/v1/sites/{id}/widget-data']['post']['responses']['200']>
type SharesBody = Json<paths['/api/v1/dashboards/{id}/shares']['get']['responses']['200']>
export type DashboardShare = SharesBody['shares'][number]
export type ShareFields = Json<paths['/api/v1/dashboards/{id}/shares']['post']['requestBody']>
export type ShareCreated = Json<paths['/api/v1/dashboards/{id}/shares']['post']['responses']['201']>
export type PublicDashboard = Json<
  paths['/api/v1/public/dashboards/{token}']['get']['responses']['200']
>

const key = (siteId: number) => ['dashboards', siteId] as const
// Every site's list (and its ledger count): an all-sites dashboard appears under each site.
const ALL = ['dashboards'] as const

/** The dashboards of a site (shared ones and your private ones, all-sites included). */
export function useDashboards(siteId: number) {
  return useQuery({
    queryKey: key(siteId),
    queryFn: () =>
      unwrap(api.GET('/api/v1/dashboards', { params: { query: { site_id: siteId } } })),
    select: (d) => d.dashboards,
  })
}

export function useDashboard(id: number) {
  return useQuery({
    queryKey: ['dashboard', id],
    queryFn: () => unwrap(api.GET('/api/v1/dashboards/{id}', { params: { path: { id } } })),
  })
}

export function useCreateDashboard(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: {
      name: string
      widgets: Widget[]
      visibility: 'private' | 'org'
      all_sites?: boolean
    }) => unwrap(api.POST('/api/v1/dashboards', { body: { site_id: siteId, ...body } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ALL }),
  })
}

export function useUpdateDashboard(_siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: {
      id: number
      name?: string
      widgets?: Widget[]
      visibility?: 'private' | 'org'
    }) => unwrap(api.PATCH('/api/v1/dashboards/{id}', { params: { path: { id } }, body })),
    onSuccess: (d) => {
      qc.setQueryData(['dashboard', d.id], d)
      void qc.invalidateQueries({ queryKey: ALL })
    },
  })
}

export function useDeleteDashboard(_siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { response, error } = await api.DELETE('/api/v1/dashboards/{id}', {
        params: { path: { id } },
      })
      if (!response.ok) await unwrap(Promise.resolve({ error, response }))
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ALL }),
  })
}

export function useDuplicateDashboard(_siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrap(api.POST('/api/v1/dashboards/{id}/duplicate', { params: { path: { id } }, body: {} })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ALL }),
  })
}

export function useShares(dashboardId: number, enabled: boolean) {
  return useQuery({
    queryKey: ['dashboard-shares', dashboardId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/dashboards/{id}/shares', { params: { path: { id: dashboardId } } })),
    select: (d) => d.shares,
    enabled,
  })
}

export function useCreateShare(dashboardId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: ShareFields) =>
      unwrap(
        api.POST('/api/v1/dashboards/{id}/shares', { params: { path: { id: dashboardId } }, body }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['dashboard-shares', dashboardId] }),
  })
}

export function useRevokeShare(dashboardId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (shareId: number) => {
      const { response, error } = await api.DELETE('/api/v1/dashboards/{id}/shares/{share_id}', {
        params: { path: { id: dashboardId, share_id: shareId } },
      })
      if (!response.ok) await unwrap(Promise.resolve({ error, response }))
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['dashboard-shares', dashboardId] }),
  })
}

/** Everything a widget query depends on besides its spec (the dashboard's scope). */
export interface WidgetScope {
  siteId: number
  period: Period
  comparison?: Period
  filters?: Query['filters']
}

/** One widget's data via POST /sites/{id}/widget-data (text widgets need none). */
export function useWidgetData(scope: WidgetScope, widget: Widget) {
  const { x: _x, y: _y, w: _w, h: _h, title: _t, text: _txt, ...spec } = widget
  const body = {
    from: scope.period.from,
    to: scope.period.to,
    ...(scope.comparison
      ? { compare_from: scope.comparison.from, compare_to: scope.comparison.to }
      : {}),
    ...(scope.filters?.length ? { filters: scope.filters } : {}),
    widget: { ...spec, x: 0, y: 0, w: 1, h: 1 },
  }
  return useQuery({
    // The layout (x/y/w/h) and the title are not part of the key: moving a widget never refetches.
    queryKey: ['widget-data', scope.siteId, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/widget-data', {
          params: { path: { id: scope.siteId } },
          body: body as never,
        }),
      ),
    enabled: widget.type !== 'text',
    refetchInterval: widget.type === 'realtime' ? 15_000 : false,
  })
}

/** The public page's data: plain fetch, never with the signed-in user's credential. */
export async function fetchPublicDashboard(token: string): Promise<PublicDashboard> {
  const r = await fetch(`/api/v1/public/dashboards/${encodeURIComponent(token)}`, {
    credentials: 'omit',
  })
  if (!r.ok) {
    const e = new Error(r.status === 429 ? t('Too many requests') : `HTTP ${r.status}`) as Error & {
      status: number
    }
    e.status = r.status
    throw e
  }
  return (await r.json()) as PublicDashboard
}
