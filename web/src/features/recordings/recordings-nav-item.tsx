import { Link, useRouterState } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import { useCan } from '@/features/iam/api'
import { t } from '@/lib/i18n'
import { carrySiteSearch } from '@/lib/search-params'

/**
 * Behavior › Recordings (headline `none`): with the recordings feature and visits:read in the current
 * org (a UI hint; the API decides per site).
 */
export function RecordingsNavItem({ siteId, page }: { siteId: number; page: boolean }) {
  const can = useCan('visits:read')
  const current = useRouterState({
    select: (s) => /^\/sites\/\d+\/recordings/.test(s.location.pathname),
  })
  if (!can) return null
  return (
    <NavItem
      label={t('Recordings')}
      current={current}
      page={page}
      description={t('Replays of consented visits')}
      render={(p) => (
        <Link
          to="/sites/$siteId/recordings"
          params={{ siteId: String(siteId) }}
          search={carrySiteSearch}
          {...p}
        />
      )}
    />
  )
}
