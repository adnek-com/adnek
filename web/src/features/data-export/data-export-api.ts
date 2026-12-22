import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { withReauth } from '@/features/iam/reauth'
import { api, type Json, unwrap, unwrapEmpty } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { paths } from '@/lib/api/schema.gen'

type Route = paths['/api/v1/orgs/{org_id}/data-export']
/** GET /orgs/{id}/data-export: the bucket (without its secret) and the status per website or app. */
export type DataExport = Json<Route['get']['responses']['200']>
export type DataExportBody = NonNullable<Route['put']['requestBody']>['content']['application/json']

const key = (orgId: number | undefined) => keys.org(orgId, 'data-export')
const path = (orgId: number) => ({ params: { path: { org_id: orgId } } })

export function useDataExport(orgId: number | undefined) {
  return useQuery({
    queryKey: key(orgId),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/data-export', path(orgId as number))),
    enabled: orgId !== undefined,
    staleTime: 60_000,
  })
}

export function useSaveDataExport(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    // Write-only secrets (variables, response) leave the cache with reset().
    gcTime: 0,
    // Sensitive (raw data leaves the instance): a stale sign-in is confirmed again first.
    mutationFn: (body: DataExportBody) =>
      withReauth(() =>
        unwrap(api.PUT('/api/v1/orgs/{org_id}/data-export', { ...path(orgId), body })),
      ),
    onSuccess: (d) => qc.setQueryData(key(orgId), d),
  })
}

export function useDeleteDataExport(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      withReauth(() => unwrapEmpty(api.DELETE('/api/v1/orgs/{org_id}/data-export', path(orgId)))),
    onSuccess: () => qc.setQueryData(key(orgId), { destination: null, sites: [] }),
  })
}
