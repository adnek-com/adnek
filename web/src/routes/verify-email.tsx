import { createFileRoute } from '@tanstack/react-router'
import { VerifyEmailPage } from '@/features/iam/link-pages'

export const Route = createFileRoute('/verify-email')({
  validateSearch: (s: Record<string, unknown>): { token?: string } =>
    typeof s.token === 'string' && s.token ? { token: s.token } : {},
  component: function LinkRoute() {
    const { token } = Route.useSearch()
    return <VerifyEmailPage token={token ?? ''} />
  },
})
