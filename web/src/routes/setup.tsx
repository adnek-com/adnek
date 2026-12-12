import { createFileRoute } from '@tanstack/react-router'
import { SetupWizard } from '@/features/iam/setup-wizard'

export const Route = createFileRoute('/setup')({
  validateSearch: (s: Record<string, unknown>): { token?: string } =>
    typeof s.token === 'string' && s.token ? { token: s.token } : {},
  component: function SetupRoute() {
    const { token } = Route.useSearch()
    return <SetupWizard token={token} />
  },
})
