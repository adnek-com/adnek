import { createFileRoute, notFound } from '@tanstack/react-router'
import { isEcommerceView } from '@/features/ecommerce/ecommerce-api'
import { EcommerceViewPage } from '@/features/ecommerce/ecommerce-pages'

/** Ecommerce › Products, Categories, Orders. */
export const Route = createFileRoute('/_app/sites/$siteId/ecommerce/$view')({
  beforeLoad: ({ params }) => {
    if (!isEcommerceView(params.view)) throw notFound()
  },
  component: function EcommerceViewRoute() {
    const { view } = Route.useParams()
    return isEcommerceView(view) ? <EcommerceViewPage view={view} /> : null
  },
})
