import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, type Site, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import { customDimensionNames } from '@/lib/areas'
import { t } from '@/lib/i18n'
import { hasModule } from '@/lib/modules'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type CustomDimension = Json<
  paths['/api/v1/sites/{id}/custom-dimensions']['get']['responses']['200']
>['dimensions'][number]
export type CustomDimensionFields = Json<
  paths['/api/v1/sites/{id}/custom-dimensions']['post']['requestBody']
>
export type DimensionScope = CustomDimension['scope']

export const SCOPES: { value: DimensionScope; label: string; description: string }[] = [
  {
    value: 'action',
    label: t('Action'),
    description: t('The value of each pageview or event, e.g. a page category.'),
  },
  {
    value: 'visit',
    label: t('Visit'),
    description: t(
      'The first value in the visit describes the whole visit, e.g. a plan after login.',
    ),
  },
]

/** Client mirror of the API's key rule (the server validates again). */
export const PROP_KEY = /^[A-Za-z0-9_.-]{1,64}$/

/** All custom dimensions of a site, active first. */
export function useCustomDimensions(siteId: number | undefined) {
  return useQuery({
    queryKey: ['custom-dimensions', siteId],
    queryFn: async () => {
      const d = await unwrap(
        api.GET('/api/v1/sites/{id}/custom-dimensions', {
          params: { path: { id: siteId as number } },
        }),
      )
      // Table headers and filter chips name them (dimensionName).
      for (const x of d.dimensions ?? []) customDimensionNames.set(x.dimension, x.name)
      return d
    },
    enabled: siteId !== undefined,
    select: (d) => d.dimensions ?? [],
    staleTime: 60_000,
  })
}

/** Creates (no id) or changes a custom dimension. */
export function useSaveCustomDimension(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: Partial<CustomDimensionFields> & { id?: number }): Promise<CustomDimension> =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/sites/{id}/custom-dimensions', {
              params: { path: { id: siteId } },
              body: body as CustomDimensionFields,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/sites/{id}/custom-dimensions/{dimensionId}', {
              params: { path: { id: siteId, dimensionId: id } },
              body,
            }),
          ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['custom-dimensions', siteId] }),
  })
}

export function useDeleteCustomDimension(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { error, response } = await api.DELETE(
        '/api/v1/sites/{id}/custom-dimensions/{dimensionId}',
        { params: { path: { id: siteId, dimensionId: id } } },
      )
      if (!response.ok) await unwrap(Promise.resolve({ error, response })) // 204 has no body
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['custom-dimensions', siteId] }),
  })
}

export function useSiteSearch(siteId: number | undefined) {
  return useQuery({
    queryKey: ['site-search', siteId],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/site-search', { params: { path: { id: siteId as number } } }),
      ),
    enabled: siteId !== undefined,
  })
}

export function useSaveSiteSearch(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (params: string[]) =>
      unwrap(
        api.PUT('/api/v1/sites/{id}/site-search', {
          params: { path: { id: siteId } },
          body: { params },
        }),
      ),
    onSuccess: (d) => qc.setQueryData(['site-search', siteId], d),
  })
}

/** "q, query, s" → ["q", "query", "s"]: commas or spaces, lower case, no duplicates. */
export const parseParams = (s: string) => [
  ...new Set(
    s
      .split(/[\s,]+/)
      .map((p) => p.trim().toLowerCase())
      .filter(Boolean),
  ),
]

/**
 * The snippet attributes a site's feature modules ask for: Performance →
 * data-vitals, Content tracking → data-content, Behavior off → no heartbeat.
 */
export const siteSnippetAttrs = (
  site: Pick<Site, 'modules' | 'rollup'>,
  crossDomain: string[] = [],
): string =>
  snippetAttrs({
    vitals: hasModule(site, 'performance'),
    content: hasModule(site, 'content'),
    heartbeat: hasModule(site, 'behavior'),
    crossDomain,
  })

/** The snippet attributes of the tracking extensions. */
export interface SnippetOptions {
  vitals: boolean
  content: boolean
  /** The engagement heartbeat (tracker default on); false adds data-heartbeat="0". */
  heartbeat?: boolean
  /** Hosts of a site with cross-domain linking: its domain and allowed hosts; empty when off. */
  crossDomain: string[]
}

export function snippetAttrs(o: SnippetOptions): string {
  return [
    o.vitals && ' data-vitals="true"',
    o.content && ' data-content="true"',
    o.heartbeat === false && ' data-heartbeat="0"',
    o.crossDomain.length > 0 && ` data-cross-domain="${o.crossDomain.join(' ')}"`,
  ]
    .filter(Boolean)
    .join('')
}
