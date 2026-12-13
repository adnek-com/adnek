import { createFileRoute } from '@tanstack/react-router'
import { CrashesPage } from '@/features/app/app-pages'
import { validateErrorFilters } from '@/features/errors/errors-api'

/** App › Crashes (state, release and env filters as URL state). */
export const Route = createFileRoute('/_app/sites/$siteId/app/crashes/')({
  validateSearch: validateErrorFilters,
  component: CrashesPage,
})
