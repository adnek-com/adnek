import { createFileRoute } from '@tanstack/react-router'
import { ApprovalPage } from '@/features/approvals/approvals'

/**
 * An MCP approval or agent proposal (MCP concept §6.7): the link carries no credential; the signed-in person sees it
 * only when it waits for them (or they manage AI access), and only they can approve it.
 */
export const Route = createFileRoute('/_app/approve/$approvalId')({
  component: function ApproveRoute() {
    const { approvalId } = Route.useParams()
    return <ApprovalPage id={approvalId} />
  },
})
