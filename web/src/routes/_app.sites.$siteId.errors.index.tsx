import { createFileRoute } from '@tanstack/react-router'
import { ErrorGroupsPage } from '@/features/errors/error-groups-page'
import { validateErrorFilters } from '@/features/errors/errors-api'

/** Behavior › Errors (feature errors): error groups of the website; source, state, release, env are URL state. */
export const Route = createFileRoute('/_app/sites/$siteId/errors/')({
  validateSearch: validateErrorFilters,
  component: function ErrorsRoute() {
    return <ErrorGroupsPage />
  },
})
