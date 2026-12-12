import { createFileRoute } from '@tanstack/react-router'
import { PublicDashboardPage } from '@/features/dashboards/public-dashboard'

/** Public dashboard: outside the app shell, no session needed. */
export const Route = createFileRoute('/share/d/$token')({
  component: function SharedDashboardRoute() {
    const { token } = Route.useParams()
    return <PublicDashboardPage token={token} />
  },
})
