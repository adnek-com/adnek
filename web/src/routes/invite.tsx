import { createFileRoute } from '@tanstack/react-router'
import { InvitePage } from '@/features/iam/link-pages'

export const Route = createFileRoute('/invite')({
  validateSearch: (s: Record<string, unknown>): { token?: string } =>
    typeof s.token === 'string' && s.token ? { token: s.token } : {},
  component: function LinkRoute() {
    const { token } = Route.useSearch()
    return <InvitePage token={token ?? ''} />
  },
})
