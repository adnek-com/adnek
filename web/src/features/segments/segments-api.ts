import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import { type FilterChip, parseFilters, serializeFilters } from '@/lib/filters'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type Segment = Json<paths['/api/v1/segments']['get']['responses']['200']>['segments'][number]
export type SegmentFields = Json<paths['/api/v1/segments']['post']['requestBody']>
export type SegmentPatch = Json<paths['/api/v1/segments/{id}']['patch']['requestBody']>

const key = (siteId: number) => ['segments', siteId]

/** Shared segments and the caller's private ones for a site (incl. all-sites segments). */
export function useSegments(siteId: number) {
  return useQuery({
    queryKey: key(siteId),
    queryFn: () => unwrap(api.GET('/api/v1/segments', { params: { query: { site_id: siteId } } })),
    select: (d) => d.segments ?? [],
    staleTime: 30_000,
  })
}

/** The saved segment whose filter is exactly the current `f` (design-system §5.5 segment chip). */
export function activeSegment(list: Segment[] | undefined, chips: FilterChip[]) {
  const f = serializeFilters(chips)
  return f ? list?.find((s) => canonical(s.filter) === f) : undefined
}

/** A segment string as the chips would write it (API-made segments may differ in form). */
function canonical(filter: string): string {
  try {
    return serializeFilters(parseFilters(filter))
  } catch {
    return filter
  }
}

export function useCreateSegment() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: SegmentFields) => unwrap(api.POST('/api/v1/segments', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['segments'] }),
  })
}

export function useUpdateSegment() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: SegmentPatch & { id: number }) =>
      unwrap(api.PATCH('/api/v1/segments/{id}', { params: { path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['segments'] }),
  })
}

export function useDeleteSegment() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { response, error } = await api.DELETE('/api/v1/segments/{id}', {
        params: { path: { id } },
      })
      if (!response.ok) await unwrap(Promise.resolve({ error, response }))
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['segments'] }),
  })
}

/** Client-side mirror of the API's rules (the server validates again). */
export function segmentNameError(name: string): string | undefined {
  const n = name.trim()
  if (!n) return t('Enter a name.')
  if ([...n].length > 100) return t('Use at most 100 characters.')
  return undefined
}
