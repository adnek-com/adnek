import { createFileRoute } from '@tanstack/react-router'
import { CrashesPage } from '@/features/app/app-pages'

/** App › Crashes. */
export const Route = createFileRoute('/_app/sites/$siteId/app/crashes/')({ component: CrashesPage })
