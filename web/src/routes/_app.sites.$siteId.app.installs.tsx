import { createFileRoute } from '@tanstack/react-router'
import { InstallsPage } from '@/features/app/app-pages'

/** App › Installs & updates. */
export const Route = createFileRoute('/_app/sites/$siteId/app/installs')({
  component: InstallsPage,
})
