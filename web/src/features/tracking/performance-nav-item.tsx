import { Link, useRouterState } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import { t } from '@/lib/i18n'
import { carrySiteSearch } from '@/lib/search-params'

/** Behavior › Performance in the ledger (headline `none`). */
export function PerformanceNavItem({ siteId, page }: { siteId: number; page: boolean }) {
  const current = useRouterState({
    select: (s) => /^\/sites\/\d+\/performance/.test(s.location.pathname),
  })
  return (
    <NavItem
      label={t('Performance')}
      current={current}
      page={page}
      description={t('Web Vitals of real visits')}
      render={(p) => (
        <Link
          to="/sites/$siteId/performance"
          params={{ siteId: String(siteId) }}
          search={carrySiteSearch}
          {...p}
        />
      )}
    />
  )
}
