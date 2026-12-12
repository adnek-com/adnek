import { createFileRoute, notFound } from '@tanstack/react-router'
import { FunnelDetail } from '@/features/funnels/funnels-page'

/** One funnel report; `breakdown` and `view=table` are its URL state. */
export const Route = createFileRoute('/_app/sites/$siteId/funnels/$funnelId')({
  beforeLoad: ({ params }) => {
    if (!/^\d+$/.test(params.funnelId)) throw notFound()
  },
  validateSearch: (s: Record<string, unknown>): { breakdown?: string; view?: string } => ({
    ...(typeof s.breakdown === 'string' && s.breakdown ? { breakdown: s.breakdown } : {}),
    ...(s.view === 'table' ? { view: 'table' } : {}),
  }),
  component: function FunnelRoute() {
    const { funnelId } = Route.useParams()
    // key: another funnel starts with fresh local state.
    return <FunnelDetail key={funnelId} funnelId={Number(funnelId)} />
  },
})
