import { createFileRoute } from '@tanstack/react-router'
import { FunnelsPage } from '@/features/funnels/funnels-page'
import { firstOfFunnels, warmDeps, warmSitePage } from '@/features/report/first-queries'

/** Conversions › Funnels; `?action=new` opens the builder (⌘K "New funnel"). */
export const Route = createFileRoute('/_app/sites/$siteId/funnels/')({
  validateSearch: (s: Record<string, unknown>): { action?: string } =>
    s.action === 'new' ? { action: 'new' } : {},
  loaderDeps: ({ search }) => warmDeps(search),
  // Starts the funnel list and its figures beside the shell's requests; never awaited.
  loader: ({ context, params, deps, location }) => {
    void warmSitePage(context.queryClient, params.siteId, deps, location.pathname, firstOfFunnels)
  },
  component: FunnelsPage,
})
