import { type QueryClient, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, siteDetailQuery, unwrap, useSiteDetail } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import { customDimensionNames } from '@/lib/areas'
import { t } from '@/lib/i18n'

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

/**
 * Custom property keys seen in the last 30 days, most used first (top 50); with `event` only that custom
 * event's. For suggestions and the event detail's property tabs.
 */
export function usePropKeys(siteId: number | undefined, event?: string) {
  return useQuery({
    queryKey: ['event-props', siteId, event ?? ''],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/event-props', {
          params: { path: { id: siteId as number }, query: event ? { event } : {} },
        }),
      ),
    enabled: siteId !== undefined,
    select: (d) => (d.keys ?? []).map((k) => k.key),
    staleTime: 5 * 60_000,
  })
}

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
 * The tracking snippet is built in one place, on the server (sites.Snippet, the `snippet` of GET /api/v1/sites/{id}),
 * with the site's consent mode, feature modules, tracking host and hosts. Everything that shows or copies it uses
 * useSnippet or fetchSnippet (tracking.test.ts checks that); undefined while loading.
 */
export const useSnippet = (siteId: number | undefined) => useSiteDetail(siteId).data?.snippet

/** useSnippet for event handlers (⌘K): the same cached query. */
export const fetchSnippet = async (qc: QueryClient, siteId: number) =>
  (await qc.fetchQuery(siteDetailQuery(siteId))).snippet ?? ''

/** The value of a snippet attribute, e.g. the hosts of data-cross-domain; '' when absent. */
export const snippetAttr = (snippet: string, name: string) =>
  new RegExp(` ${name}="([^"]*)"`).exec(snippet)?.[1] ?? ''

/** The snippet as a Next.js <Script> element (same attributes). */
export const nextScript = (snippet: string) =>
  snippet
    .replace('<script defer ', '<Script ')
    .replace('></script>', ' strategy="afterInteractive" />')
