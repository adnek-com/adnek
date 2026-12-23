import { createFileRoute, notFound } from '@tanstack/react-router'
import { AreaReport } from '@/features/report/area-report'
import { firstOfArea, warmDeps, warmSitePage } from '@/features/report/first-queries'
import { CustomDimensionsReport } from '@/features/tracking/dimensions-report'
import { areaById } from '@/lib/areas'

export const Route = createFileRoute('/_app/sites/$siteId/$area/')({
  beforeLoad: ({ params }) => {
    if (!areaById(params.area)) throw notFound()
  },
  loaderDeps: ({ search }) => warmDeps(search),
  // Starts the table beside the shell's requests; never awaited.
  loader: ({ context, params, deps, location }) => {
    void warmSitePage(
      context.queryClient,
      params.siteId,
      deps,
      location.pathname,
      firstOfArea(params.area),
    )
  },
  component: function AreaRoute() {
    const { area } = Route.useParams()
    const a = areaById(area)
    // key: a new area starts with fresh local state (search box, page size).
    if (a?.id === 'dimensions') return <CustomDimensionsReport area={a} />
    return a ? <AreaReport key={a.id} area={a} /> : null
  },
})
