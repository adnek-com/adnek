import { useQuery } from '@tanstack/react-query'
import { withReauth } from '@/features/iam/reauth'
import { api, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { components } from '@/lib/api/schema.gen'

// MCP approvals and agent proposals (MCP concept §6.7, §7): the API calls of the inbox, the AI access page and the
// approval page /approve/<id>.

type S = components['schemas']
export type Approval = S['Approval']
export type ApprovalChange = S['ApprovalChange']
export type DiffField = S['Field']
export type IngestTokenSecret = S['IngestTokenSecret']

/** Approvals and proposals waiting for the signed-in person, in every organization. */
export const useMyApprovals = () =>
  useQuery({
    queryKey: keys.me('approvals'),
    queryFn: () => unwrap(api.GET('/api/v1/me/approvals')),
    select: (d) => d.approvals,
  })

/** The organization's open approvals and proposals (Settings › AI access; tokens:manage). */
export const useOrgApprovals = (org?: number, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'approvals'),
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{org_id}/approvals', { params: { path: { org_id: org as number } } }),
      ),
    select: (d) => d.approvals,
    enabled: org !== undefined && enabled,
  })

export const useApproval = (id: string) =>
  useQuery({
    queryKey: ['approval', id],
    queryFn: () => unwrap(api.GET('/api/v1/approvals/{id}', { params: { path: { id } } })),
  })

/**
 * Approves and runs the changes; deletions and secrets (step_up) ask for a fresh sign-in first (withReauth). The
 * answer carries an ingest token's secret once: keep it out of the query cache.
 */
export const approveApproval = (id: string) =>
  withReauth(() => unwrap(api.POST('/api/v1/approvals/{id}/approve', { params: { path: { id } } })))

export const denyApproval = (id: string) =>
  unwrap(api.POST('/api/v1/approvals/{id}/deny', { params: { path: { id } } }))
