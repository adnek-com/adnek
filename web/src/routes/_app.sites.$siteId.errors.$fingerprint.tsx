import { createFileRoute } from '@tanstack/react-router'
import { validateErrorFilters } from '@/features/errors/errors-api'
import { ErrorGroupPage } from '@/features/errors/errors-report'

/** Behavior › Errors › one error group (the list filters ride along for the way back). */
export const Route = createFileRoute('/_app/sites/$siteId/errors/$fingerprint')({
  validateSearch: validateErrorFilters,
  component: function ErrorGroupRoute() {
    const { fingerprint } = Route.useParams()
    return <ErrorGroupPage key={fingerprint} fingerprint={fingerprint} />
  },
})
