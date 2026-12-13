import { useQuery } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import type { ProfileId } from '@/lib/modules'

/*
 * The two app contracts the generated schema does not know yet. Phase 2 (after `make generate`):
 * derive CrashGroup from paths['/api/v1/sites/{id}/exceptions/{fingerprint}'], drop the casts below
 * and inline asApiProfile at its two callers.
 */

/** GET /api/v1/sites/{id}/exceptions/{fingerprint}: one crash group with its latest stack sample. */
export interface CrashGroup {
  fingerprint: string
  type: string
  message: string
  fatal: boolean
  stack: string
  /** Version of the stack sample; "" if none. */
  app_version: string
  first_seen: string
  last_seen: string
}

/** A profile as the API's request bodies type it (they gain 'app' in phase 2). */
export const asApiProfile = (p: ProfileId) => p as components['schemas']['SiteCreate']['profile']

export function useCrashGroup(siteId: number, fingerprint: string) {
  return useQuery({
    queryKey: ['crash-group', siteId, fingerprint],
    queryFn: () =>
      unwrap(
        api.GET(
          '/api/v1/sites/{id}/exceptions/{fingerprint}' as never,
          { params: { path: { id: siteId, fingerprint } } } as never,
        ) as Promise<{ data?: CrashGroup; error?: unknown; response: Response }>,
      ),
    retry: false,
  })
}
