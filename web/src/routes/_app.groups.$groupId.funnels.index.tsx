import { createFileRoute, notFound } from '@tanstack/react-router'
import { GroupFunnelsPage } from '@/features/funnels/group-funnels-page'
import { type SiteSearch, validateSiteSearch } from '@/lib/search-params'

/** A site group's cross-site funnels; range and compare carry over from All sites; `?action=new` opens the builder. */
export const Route = createFileRoute('/_app/groups/$groupId/funnels/')({
  beforeLoad: ({ params }) => {
    if (!/^\d+$/.test(params.groupId)) throw notFound()
  },
  validateSearch: (s: Record<string, unknown>): SiteSearch & { action?: string } => ({
    ...validateSiteSearch(s),
    ...(s.action === 'new' ? { action: 'new' } : {}),
  }),
  component: function GroupFunnelsRoute() {
    const { groupId } = Route.useParams()
    return <GroupFunnelsPage key={groupId} groupId={Number(groupId)} />
  },
})
