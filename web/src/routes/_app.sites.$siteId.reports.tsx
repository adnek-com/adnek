import { createFileRoute } from '@tanstack/react-router'
import { ReportsList } from '@/features/report/reports-list'

export const Route = createFileRoute('/_app/sites/$siteId/reports')({ component: ReportsList })
