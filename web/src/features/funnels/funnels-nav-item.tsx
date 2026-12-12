import { Link } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import type { Site } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { useFunnels } from './funnels-api'

/** Same carry rule as the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
  page: undefined,
})

/** Conversions › Funnels in the ledger: the number of active funnels, "None yet" without one. */
export function FunnelsNavItem({
  site,
  current,
  page,
}: {
  site: Site
  current: boolean
  page: boolean
}) {
  const funnels = useFunnels(site.id)
  const n = funnels.data?.filter((f) => !f.archived).length
  const figure = !funnels.data
    ? { loading: funnels.isPending }
    : n
      ? { value: String(n), description: t('{count} funnels', { count: n }) }
      : {
          value: t('None yet'),
          description: t('No funnels yet'),
          tooltip: t('Create a funnel to see drop-off.'),
        }
  return (
    <NavItem
      label={t('Funnels')}
      current={current}
      page={page}
      {...figure}
      render={(p) => (
        <Link
          to="/sites/$siteId/funnels"
          params={{ siteId: String(site.id) }}
          search={carry as never}
          {...p}
        />
      )}
    />
  )
}
