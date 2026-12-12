import { createFileRoute } from '@tanstack/react-router'
import { DashboardPage } from '@/features/dashboards/dashboard-page'

export const Route = createFileRoute('/_app/sites/$siteId/dashboards/$dashboardId')({
  component: DashboardPage,
})
