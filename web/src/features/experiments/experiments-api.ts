import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ApiError, api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type ExperimentsQuery = Json<paths['/api/v1/sites/{id}/experiments']['post']['requestBody']>
export type ExperimentsResult = Json<
  paths['/api/v1/sites/{id}/experiments']['post']['responses']['200']
>
export type Experiment = ExperimentsResult['experiments'][number]
export type ExperimentVariant = Experiment['variants'][number]

/** The Experiments report of a website or app for one goal; off without a goal. 4xx answers are final. */
export function useExperiments(siteId: number, q: ExperimentsQuery | undefined) {
  return useQuery({
    queryKey: ['experiments', siteId, q],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/experiments', {
          params: { path: { id: siteId } },
          body: q as ExperimentsQuery,
        }),
      ),
    enabled: q !== undefined,
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
}
