import { createFileRoute } from '@tanstack/react-router'
import { GoalsReport } from '@/features/goals/goals-report'

export const Route = createFileRoute('/_app/sites/$siteId/goals/')({ component: GoalsReport })
