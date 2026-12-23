import { createFileRoute } from '@tanstack/react-router'
import { GoalsReport } from '@/features/goals/goals-report'
import { firstOfGoals, warmDeps, warmSitePage } from '@/features/report/first-queries'

export const Route = createFileRoute('/_app/sites/$siteId/goals/')({
  loaderDeps: ({ search }) => warmDeps(search),
  // Starts the goals and the KPI strip beside the shell's requests; never awaited.
  loader: ({ context, params, deps, location }) => {
    void warmSitePage(context.queryClient, params.siteId, deps, location.pathname, firstOfGoals)
  },
  component: GoalsReport,
})
