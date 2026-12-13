import { Link, useRouterState } from '@tanstack/react-router'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import { type Query, type Site, toRecords, useStats } from '@/lib/api/client'
import type { Period } from '@/lib/dates'
import { hasFeature, useNavGroup } from '@/lib/features'
import { toApiFilters } from '@/lib/filters'
import { formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { toFraction } from '@/lib/metrics'
import { chipsOf, type SiteSearch } from '@/lib/search-params'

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
 * The App group (module `app`, mobile-apps-ui.md §2): Versions, Installs & updates, Crashes. The
 * collapsed header reports crash-free visitors (the group's headline figure, like revenue for
 * Ecommerce); no notable delta, a rate has no count floor.
 */
export function AppGroup({
  site,
  search,
  period,
  variant,
  filter,
}: {
  site: Site
  search: SiteSearch
  period: Period
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
}) {
  const page = variant === 'page'
  const enabled = site.kind !== 'group' && hasFeature(site, 'app')
  const view = useRouterState({
    select: (s) => s.location.pathname.match(/^\/sites\/\d+\/app(?:\/(crashes|installs))?/),
  })
  const current = view ? (view[1] ?? 'versions') : undefined
  const [groupOpen, toggle] = useNavGroup(
    'app',
    site,
    page || Boolean(filter) || current !== undefined,
  )
  let filters: Query['filters'] = []
  try {
    filters = toApiFilters(chipsOf(search).chips)
  } catch {
    // Unsupported operator: the page shows the error; the ledger uses no filters.
  }
  const q = useStats(
    enabled && !page && !groupOpen
      ? {
          site_ids: [site.id],
          timezone: site.timezone || 'UTC',
          ...period,
          ...(filters?.length ? { filters } : {}),
          metrics: ['crash_free_visitors'],
        }
      : undefined,
  )
  const rate = q.data ? toFraction('percent', toRecords(q.data)[0]?.crash_free_visitors) : undefined
  if (!enabled) return null
  if (filter && !ALIASES.some((x) => x.includes(filter))) return null
  const siteId = String(site.id)
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('App')}
          expanded={groupOpen}
          notable={0}
          summary={
            rate === undefined ? undefined : t('{pct} crash-free', { pct: formatPercent(rate) })
          }
          onToggle={toggle}
          controls={`ledger-app-${variant}`}
        />
      )}
      <div id={`ledger-app-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
        <NavItem
          label={t('Versions')}
          current={current === 'versions'}
          page={page}
          description={t('Adoption, crash-free rate and platforms')}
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
          label={t('Installs & updates')}
          current={current === 'installs'}
          page={page}
          description={t('Installs and updates by version and platform')}
          render={(p) => (
            <Link
              to="/sites/$siteId/app/installs"
              params={{ siteId }}
              search={carry as never}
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
