import { createFileRoute } from '@tanstack/react-router'
import { CrashPage } from '@/features/app/app-pages'

/** App › Crashes › one crash group. */
export const Route = createFileRoute('/_app/sites/$siteId/app/crashes/$fingerprint')({
  component: function CrashRoute() {
    const { fingerprint } = Route.useParams()
    return <CrashPage key={fingerprint} fingerprint={fingerprint} />
  },
})
