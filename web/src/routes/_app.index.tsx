import { createFileRoute, Navigate } from '@tanstack/react-router'
import { PageSkeleton } from '@/components/layout/page'
import { EmptyState } from '@/components/ui/empty-state'
import { useSites } from '@/lib/api/client'
import { trackedSites } from '@/lib/features'
import { t } from '@/lib/i18n'
import { getLastSite } from '@/lib/last-site'

/** Landing (§5.1): the last-visited site's Overview; with exactly one site the list never shows. */
export const Route = createFileRoute('/_app/')({ component: Landing })

function Landing() {
  const sites = useSites()
  if (sites.isPending) return <PageSkeleton />
  if (sites.isError) {
    return (
      <EmptyState error title={t("Couldn't load your websites and apps")}>
        {sites.error.message}
      </EmptyState>
    )
  }
  const last = getLastSite()
  const tracked = trackedSites(sites.data)
  const target =
    sites.data.find((s) => s.id === last) ?? (tracked.length === 1 ? tracked[0] : undefined)
  // The skeleton stays while the site's route loads (no blank column during the redirect).
  if (target)
    return (
      <>
        <PageSkeleton />
        <Navigate to="/sites/$siteId" params={{ siteId: String(target.id) }} replace />
      </>
    )
  // An empty org starts with onboarding: add the first site.
  return <Navigate to={tracked.length === 0 ? '/sites/new' : '/sites'} replace />
}
