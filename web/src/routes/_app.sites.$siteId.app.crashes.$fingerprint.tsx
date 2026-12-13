import { createFileRoute } from '@tanstack/react-router'
import { CrashPage } from '@/features/app/app-pages'
import { validateErrorFilters } from '@/features/errors/errors-api'

/** App › Crashes › one crash group. */
export const Route = createFileRoute('/_app/sites/$siteId/app/crashes/$fingerprint')({
  validateSearch: validateErrorFilters,
  component: function CrashRoute() {
    const { fingerprint } = Route.useParams()
    return <CrashPage key={fingerprint} fingerprint={fingerprint} />
  },
})
