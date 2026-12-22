import { useQuery } from '@tanstack/react-query'
import { api, type Json, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'

/** One crash group with its latest stack sample (`getException`). */
export type CrashGroup = Json<
  paths['/api/v1/sites/{id}/exceptions/{fingerprint}']['get']['responses']['200']
>

export function useCrashGroup(siteId: number, fingerprint: string) {
  return useQuery({
    queryKey: ['crash-group', siteId, fingerprint],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/exceptions/{fingerprint}', {
          params: { path: { id: siteId, fingerprint } },
        }),
      ),
    retry: false,
  })
}
