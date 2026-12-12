import { createFileRoute, notFound } from '@tanstack/react-router'
import { DetailPage } from '@/features/report/detail-page'
import { areaById } from '@/lib/areas'

export const Route = createFileRoute('/_app/sites/$siteId/$area/$dimension/$value')({
  beforeLoad: ({ params }) => {
    if (!areaById(params.area)) throw notFound()
  },
  component: function DetailRoute() {
    const { area, dimension, value } = Route.useParams()
    const a = areaById(area)
    return a ? <DetailPage area={a} dimension={dimension} value={value} /> : null
  },
})
