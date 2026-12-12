import { createFileRoute } from '@tanstack/react-router'
import { DashboardsList } from '@/features/dashboards/dashboards-list'

export const Route = createFileRoute('/_app/sites/$siteId/dashboards/')({
  component: DashboardsList,
})
