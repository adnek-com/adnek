import { Link } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import { t } from '@/lib/i18n'
import { useDashboards } from './dashboards-api'

/**
 * Ledger row "Dashboards" (dashboards.md §2): top level after Realtime, the number of dashboards
 * you can see in the value column ("None yet" when there are none).
 */
export function DashboardsNavItem({
  siteId,
  current,
  page,
}: {
  siteId: number
  current: boolean
  page: boolean
}) {
  const list = useDashboards(siteId)
  const n = list.data?.length
  return (
    <NavItem
      label={t('Dashboards')}
      current={current}
      page={page}
      value={n === undefined ? undefined : n === 0 ? t('None yet') : String(n)}
      description={n === undefined ? undefined : t('{count} dashboards', { count: n })}
      loading={list.isPending}
      render={(p) => (
        <Link
          to="/sites/$siteId/dashboards"
          params={{ siteId: String(siteId) }}
          // Range, comparison and filters carry over (they drive every widget).
          search={(s) => ({ ...s, tab: undefined, sort: undefined, metric: undefined }) as never}
          {...p}
        />
      )}
    />
  )
}
