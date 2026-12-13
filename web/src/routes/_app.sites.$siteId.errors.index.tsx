import { createFileRoute } from '@tanstack/react-router'
import { validateErrorFilters } from '@/features/errors/errors-api'
import { ErrorGroupsPage } from '@/features/errors/errors-report'

/** Behavior › Errors (feature errors): error groups of the website; source, state, release, env are URL state. */
export const Route = createFileRoute('/_app/sites/$siteId/errors/')({
  validateSearch: validateErrorFilters,
  component: function ErrorsRoute() {
    return <ErrorGroupsPage />
  },
})
