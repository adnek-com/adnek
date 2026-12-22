import { Link, useRouterState } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import { useCan } from '@/features/iam/api'
import { t } from '@/lib/i18n'
import { carrySiteSearch } from '@/lib/search-params'

/**
 * Behavior › Visits log (headline `none`). Listed only with visits:read in the current org (a UI
 * hint; the API decides per site). A site whose visitor log is off still lists it and explains.
 */
export function VisitsNavItem({ siteId, page }: { siteId: number; page: boolean }) {
  const can = useCan('visits:read')
  const current = useRouterState({
    select: (s) => /^\/sites\/\d+\/visits/.test(s.location.pathname),
  })
  if (!can) return null
  return (
    <NavItem
      label={t('Visits log')}
      current={current}
      page={page}
      description={t('Single visits, pseudonymous')}
      render={(p) => (
        <Link
          to="/sites/$siteId/visits"
          params={{ siteId: String(siteId) }}
          search={carrySiteSearch}
          {...p}
        />
      )}
    />
  )
}
