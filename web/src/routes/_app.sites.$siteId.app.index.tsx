import { createFileRoute } from '@tanstack/react-router'
import { VersionsPage } from '@/features/app/app-pages'

/** App › Versions. */
export const Route = createFileRoute('/_app/sites/$siteId/app/')({ component: VersionsPage })
