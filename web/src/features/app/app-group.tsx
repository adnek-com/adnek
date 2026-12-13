import { Link, useRouterState } from '@tanstack/react-router'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import type { Site } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { hasModule, useNavGroup } from '@/lib/modules'

/** Same carry rule as the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
})

const ALIASES = [
  'app',
  'mobile',
  'versions',
  'releases',
  'installs',
  'updates',
  'platforms',
  'crashes',
  'exceptions',
  'errors',
  'stack trace',
]

/**
 * The App group (module `app`, mobile-apps-ui.md §2): Versions and Crashes. No ledger figure in
 * phase 1 (headline `none`, like Behavior).
 */
export function AppGroup({
  site,
  variant,
  filter,
}: {
  site: Site
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
}) {
  const page = variant === 'page'
  const view = useRouterState({
    select: (s) => s.location.pathname.match(/^\/sites\/\d+\/app(\/crashes)?/),
  })
  const current = view ? (view[1] ? 'crashes' : 'versions') : undefined
  const [groupOpen, toggle] = useNavGroup(
    'app',
    site,
    page || Boolean(filter) || current !== undefined,
  )
  if (site.rollup || !hasModule(site, 'app')) return null
  if (filter && !ALIASES.some((x) => x.includes(filter))) return null
  const siteId = String(site.id)
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('App')}
          expanded={groupOpen}
          notable={0}
          onToggle={toggle}
          controls={`ledger-app-${variant}`}
        />
      )}
      <div id={`ledger-app-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
        <NavItem
          label={t('Versions')}
          current={current === 'versions'}
          page={page}
          description={t('Adoption, installs and platforms')}
          render={(p) => (
            <Link
              to="/sites/$siteId/app"
              params={{ siteId }}
              search={carry as never}
              activeOptions={{ exact: true }}
              {...p}
            />
          )}
        />
        <NavItem
          label={t('Crashes')}
          current={current === 'crashes'}
          page={page}
          description={t('Crash-free rate and crash groups')}
          render={(p) => (
            <Link
              to="/sites/$siteId/app/crashes"
              params={{ siteId }}
              search={carry as never}
              {...p}
            />
          )}
        />
      </div>
    </>
  )
}
