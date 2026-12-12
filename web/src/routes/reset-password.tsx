import { createFileRoute } from '@tanstack/react-router'
import { ResetPasswordPage } from '@/features/iam/link-pages'

export const Route = createFileRoute('/reset-password')({
  validateSearch: (s: Record<string, unknown>): { token?: string } =>
    typeof s.token === 'string' && s.token ? { token: s.token } : {},
  component: function LinkRoute() {
    const { token } = Route.useSearch()
    return <ResetPasswordPage token={token ?? ''} />
  },
})
