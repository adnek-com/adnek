import { createFileRoute, Link, Outlet, useRouterState } from '@tanstack/react-router'
import { useEffect } from 'react'
import { Page } from '@/components/layout/page'
import { buttonVariants } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useCan } from '@/features/iam/api'
import { SiteProvider } from '@/features/report/site-context'
import { useSites } from '@/lib/api/client'
import { type FeatureId, featureById, featureOfPath, hasFeature, scopeLabel } from '@/lib/features'
import { t } from '@/lib/i18n'
import { setLastSite } from '@/lib/last-site'
import { validateSiteSearch } from '@/lib/search-params'

/** Site layout: resolves the site and the URL state (range, compare, f, metric, tab, sort) once. */
export const Route = createFileRoute('/_app/sites/$siteId')({
  validateSearch: validateSiteSearch,
  component: SiteLayout,
})

function SiteLayout() {
  const { siteId } = Route.useParams()
  const search = Route.useSearch()
  const sites = useSites()
  const site = sites.data?.find((s) => s.id === Number(siteId))
  const pathModule = featureOfPath(useRouterState({ select: (s) => s.location.pathname }))
  useEffect(() => {
    if (site) setLastSite(site.id)
  }, [site])

  if (sites.isPending) {
    return (
      <div aria-busy="true" className="flex flex-col gap-4 pt-4">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-28 rounded-lg" />
        <Skeleton className="h-72 rounded-lg" />
      </div>
    )
  }
  if (sites.isError) {
    return (
      <EmptyState
        error
        title={t("Couldn't load the website or app")}
        onRetry={() => sites.refetch()}
        details={sites.error.message}
      />
    )
  }
  if (!site) {
    return (
      <EmptyState
        size="page"
        title={t('Website or app not found')}
        action={
          <Link
            to="/sites"
            activeOptions={{ exact: true }}
            className="font-medium text-fg underline underline-offset-[3px]"
          >
            {scopeLabel(sites.data)}
          </Link>
        }
      >
        {t("It doesn't exist or belongs to another organization.")}
      </EmptyState>
    )
  }
  return (
    <SiteProvider site={site} sites={sites.data ?? []} search={search}>
      {/* v3 §2.1: every site page is a `report` container (head row, filters and cards share edges). */}
      <Page>
        {pathModule && !hasFeature(site, pathModule) ? (
          <ModuleOff module={pathModule} siteName={site.name} />
        ) : (
          <Outlet />
        )}
      </Page>
    </SiteProvider>
  )
}

/**
 * A report of a module that is off for the site, reached by URL. Only the
 * page hides: collection, the query API and MCP keep answering, so turning it on shows the history.
 */
function ModuleOff({ module, siteName }: { module: FeatureId; siteName: string }) {
  const canManage = useCan('sites:manage')
  return (
    <EmptyState
      size="page"
      title={t('{label} is off for {siteName}', { label: featureById(module).label, siteName })}
      action={
        canManage && (
          <Link
            to="/settings/$pane"
            params={{ pane: 'features' }}
            className={buttonVariants({ variant: 'secondary', size: 'sm' })}
          >
            {t('Turn it on in Features')}
          </Link>
        )
      }
    >
      {canManage
        ? t('Its data is still collected, so turning it on shows the full history.')
        : t('An owner or admin can turn it on in Features. Its data is still collected.')}
    </EmptyState>
  )
}
