import { Link, useRouterState } from '@tanstack/react-router'
import { NavItem } from '@/components/ui/nav-item'
import { t } from '@/lib/i18n'
import { carrySiteSearch } from '@/lib/search-params'

/** Behavior › Errors in the ledger, next to Performance (websites with the errors feature). */
export function ErrorsNavItem({ siteId, page }: { siteId: number; page: boolean }) {
  const current = useRouterState({
    select: (s) => /^\/sites\/\d+\/errors/.test(s.location.pathname),
  })
  return (
    <NavItem
      label={t('Errors')}
      current={current}
      page={page}
      description={t('Browser and server errors, grouped by cause')}
      render={(p) => (
        <Link
          to="/sites/$siteId/errors"
          params={{ siteId: String(siteId) }}
          search={carrySiteSearch}
          {...p}
        />
      )}
    />
  )
}
