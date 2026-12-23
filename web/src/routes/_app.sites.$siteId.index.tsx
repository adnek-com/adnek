import { createFileRoute } from '@tanstack/react-router'
import { Overview } from '@/features/overview/overview'
import { firstOfOverview, warmDeps, warmSitePage } from '@/features/report/first-queries'

export const Route = createFileRoute('/_app/sites/$siteId/')({
  loaderDeps: ({ search }) => warmDeps(search),
  // Starts the KPI strip (or the first-data probe) beside the shell's requests; never awaited.
  loader: ({ context, params, deps, location }) => {
    void warmSitePage(context.queryClient, params.siteId, deps, location.pathname, firstOfOverview)
  },
  component: Overview,
})
