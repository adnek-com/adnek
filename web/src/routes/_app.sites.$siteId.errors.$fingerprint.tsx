import { createFileRoute } from '@tanstack/react-router'
import { ErrorGroupPage } from '@/features/errors/error-group-page'
import { validateErrorFilters } from '@/features/errors/errors-api'

/** Behavior › Errors › one error group (the list filters ride along for the way back). */
export const Route = createFileRoute('/_app/sites/$siteId/errors/$fingerprint')({
  validateSearch: validateErrorFilters,
  component: function ErrorGroupRoute() {
    const { fingerprint } = Route.useParams()
    return <ErrorGroupPage key={fingerprint} fingerprint={fingerprint} />
  },
})
