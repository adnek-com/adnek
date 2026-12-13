import { createFileRoute, notFound } from '@tanstack/react-router'
import { GroupFunnelDetail } from '@/features/funnels/group-funnels-page'
import { validateSiteSearch } from '@/lib/search-params'

/** One cross-site funnel of a site group; range and compare are its URL state. */
export const Route = createFileRoute('/_app/groups/$groupId/funnels/$funnelId')({
  beforeLoad: ({ params }) => {
    if (!/^\d+$/.test(params.groupId) || !/^\d+$/.test(params.funnelId)) throw notFound()
  },
  validateSearch: validateSiteSearch,
  component: function GroupFunnelRoute() {
    const { groupId, funnelId } = Route.useParams()
    // key: another funnel starts with fresh local state.
    return (
      <GroupFunnelDetail
        key={`${groupId}/${funnelId}`}
        groupId={Number(groupId)}
        funnelId={Number(funnelId)}
      />
    )
  },
})
