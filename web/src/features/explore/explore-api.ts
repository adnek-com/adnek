import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, type Query, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type CustomReport = Json<
  paths['/api/v1/custom-reports']['get']['responses']['200']
>['reports'][number]
export type ReportDefinition = CustomReport['definition']
export type Annotation = Json<
  paths['/api/v1/annotations']['get']['responses']['200']
>['annotations'][number]
export type AnnotationFields = Json<paths['/api/v1/annotations']['post']['requestBody']>
export type Insights = Json<paths['/api/v1/sites/{id}/insights']['post']['responses']['200']>
export type InsightsQuery = Json<paths['/api/v1/sites/{id}/insights']['post']['requestBody']>
type SiteCreate = Json<paths['/api/v1/sites']['post']['requestBody']>
type SitePatch = Json<paths['/api/v1/sites/{id}']['patch']['requestBody']>
/** A roll-up is a site of kind group: name, members and (optionally) time zone and currency. */
export type RollupFields = Pick<
  SiteCreate,
  'org_id' | 'name' | 'site_ids' | 'timezone' | 'currency'
>

/** DELETE without a body: resolves on 204, throws ApiError otherwise. */
async function del(call: Promise<{ error?: unknown; response: Response }>) {
  const { response, error } = await call
  if (!response.ok) await unwrap(Promise.resolve({ error, response }))
}

// ---- Saved reports

export function useCustomReports(siteId: number) {
  return useQuery({
    queryKey: ['custom-reports', siteId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/custom-reports', { params: { query: { site_id: siteId } } })),
    select: (d) => d.reports,
    staleTime: 30_000,
  })
}

export function useSaveReport(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: {
      id?: number
      name: string
      definition: ReportDefinition
      visibility: 'private' | 'org'
    }) =>
      id
        ? unwrap(api.PATCH('/api/v1/custom-reports/{id}', { params: { path: { id } }, body }))
        : unwrap(api.POST('/api/v1/custom-reports', { body: { site_id: siteId, ...body } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['custom-reports'] }),
  })
}

export function useDeleteReport() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      del(api.DELETE('/api/v1/custom-reports/{id}', { params: { path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['custom-reports'] }),
  })
}

// ---- Annotations

/** The notes of a site (a roll-up: and its members) overlapping the period. */
export function useAnnotations(siteId: number | undefined, period: Period) {
  return useQuery({
    queryKey: ['annotations', siteId, period.from, period.to],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/annotations', {
          params: { query: { site_id: siteId as number, from: period.from, to: period.to } },
        }),
      ),
    select: (d) => d.annotations,
    enabled: siteId !== undefined,
    staleTime: 30_000,
  })
}

export function useSaveAnnotation() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: AnnotationFields & { id?: number }) =>
      id
        ? unwrap(
            api.PATCH('/api/v1/annotations/{id}', {
              params: { path: { id } },
              body: {
                day: body.day,
                end_day: body.end_day ?? '',
                note: body.note,
                visibility: body.visibility,
              },
            }),
          )
        : unwrap(api.POST('/api/v1/annotations', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['annotations'] }),
  })
}

export function useDeleteAnnotation() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      del(api.DELETE('/api/v1/annotations/{id}', { params: { path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['annotations'] }),
  })
}

// ---- Insights

export function useInsights(siteId: number, body: InsightsQuery | undefined) {
  return useQuery({
    queryKey: ['insights', siteId, body],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/insights', {
          params: { path: { id: siteId } },
          body: body as InsightsQuery,
        }),
      ),
    enabled: body !== undefined,
  })
}

// ---- Roll-ups

export function useSaveRollup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, org_id, ...body }: RollupFields & { id?: number }) =>
      id
        ? unwrap(
            api.PATCH('/api/v1/sites/{id}', { params: { path: { id } }, body: body as SitePatch }),
          )
        : unwrap(api.POST('/api/v1/sites', { body: { ...body, org_id, kind: 'group' } })),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['sites'] })
      qc.invalidateQueries({ queryKey: ['site'] })
    },
  })
}

/** A report definition as a semantic query for a period (site ids and time zone from the page). */
export function definitionQuery(
  d: ReportDefinition,
  base: Pick<Query, 'site_ids' | 'timezone' | 'filters'>,
  period: Period,
): Query {
  const sortField = d.sort_field || (d.interval ? 'date' : d.metrics[0])
  return {
    ...base,
    ...period,
    metrics: d.metrics,
    ...(d.dimensions?.length ? { dimensions: d.dimensions } : {}),
    ...(d.interval ? { interval: d.interval } : {}),
    sort: [{ field: sortField as string, desc: d.sort_field ? Boolean(d.sort_desc) : !d.interval }],
    limit: d.limit || 50,
    totals: true,
  }
}
