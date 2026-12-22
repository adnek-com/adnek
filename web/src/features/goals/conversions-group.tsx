import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useEffect } from 'react'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import { FunnelsNavItem } from '@/features/funnels/funnels-nav-item'
import { api, type Query, type Site, toRecords, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { Period } from '@/lib/dates'
import { hasFeature, useNavGroup } from '@/lib/features'
import { toApiFilters } from '@/lib/filters'
import { formatCount, formatWholePercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { isNotable } from '@/lib/index-figures'
import { chipsOf, type SiteSearch } from '@/lib/search-params'
import { SUBSCRIPTION_ALIASES } from '../subscriptions/subscriptions-api'
import { useGoals } from './goals-api'

/** Same carry rule as the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
  page: undefined,
})

/**
 * navigation.md §6.1: the Conversions group with its Goals row (headline `count` = conversions).
 * No figure until the site has an active goal (§6.3, module empty; the tooltip says what to do). Reports a notable delta through
 * `onDelta` so the ledger opens its delta column.
 */
export function ConversionsGroup({
  site,
  search,
  period,
  comparison,
  comparable,
  current,
  funnelsCurrent = false,
  subscriptionsCurrent = false,
  experimentsCurrent = false,
  variant,
  filter,
  onDelta,
}: {
  site: Site
  search: SiteSearch
  period: Period
  comparison?: Period
  comparable: boolean
  current: boolean
  /** The Funnels area is open. */
  funnelsCurrent?: boolean
  /** The Subscriptions report is open. */
  subscriptionsCurrent?: boolean
  /** The Experiments report is open. */
  experimentsCurrent?: boolean
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
  onDelta: (notable: boolean) => void
}) {
  const page = variant === 'page'
  const [groupOpen, toggle] = useNavGroup(
    'conversions',
    site,
    page ||
      Boolean(filter) ||
      current ||
      funnelsCurrent ||
      subscriptionsCurrent ||
      experimentsCurrent,
  )
  const group = site.kind === 'group'
  const goals = useGoals(group ? undefined : site.id)
  const any = goals.data?.some((g) => !g.archived) ?? false
  let filters: Query['filters'] = []
  try {
    filters = toApiFilters(chipsOf(search).chips)
  } catch {
    // Unsupported operator: the page shows the error; the ledger uses no filters.
  }
  const body = (p: Period): Query => ({
    site_ids: [site.id],
    timezone: site.timezone || 'UTC',
    ...p,
    ...(filters?.length ? { filters } : {}),
    metrics: ['conversions'],
  })
  const total = (p?: Period) => ({
    queryKey: keys.query(p ? body(p) : null),
    queryFn: () => unwrap(api.POST('/api/v1/query', { body: body(p as Period) })),
    enabled: any && p !== undefined,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
  const now = useQuery(total(period))
  const before = useQuery(total(comparison))
  const cur = now.data ? Number(toRecords(now.data)[0]?.conversions ?? 0) : undefined
  const prev = before.data ? Number(toRecords(before.data)[0]?.conversions ?? 0) : undefined
  const notable =
    cur !== undefined &&
    prev !== undefined &&
    isNotable({ kind: 'count', current: cur, previous: prev }, comparable)
  const change = prev ? ((cur ?? 0) - prev) / prev : 0
  const visible =
    !filter ||
    [
      'goals',
      'conversions',
      'objectives',
      'funnels',
      'experiments',
      'a/b tests',
      ...SUBSCRIPTION_ALIASES,
    ].some((x) => x.includes(filter))
  useEffect(() => onDelta(notable && groupOpen), [notable, groupOpen, onDelta])
  // A group has no goals of its own; its Conversions hold only Funnels (steps on its members).
  if (!visible || (group && !hasFeature(site, 'funnels'))) return null

  const up = change > 0
  const figure = !goals.data
    ? { loading: goals.isPending }
    : !any
      ? {
          description: t('No goals yet'),
          tooltip: t('Create a goal to count conversions.'),
        }
      : {
          loading: now.isPending,
          dim: now.isFetching && !now.isPending,
          value: cur === undefined ? '' : formatCount(cur, 'compact'),
          delta: notable
            ? {
                text: formatWholePercent(Math.abs(change)),
                direction: up ? ('up' as const) : ('down' as const),
                tone: up ? ('good' as const) : ('bad' as const),
              }
            : undefined,
          description: notable
            ? t(up ? '{count} conversions, up {percent}' : '{count} conversions, down {percent}', {
                count: cur ?? 0,
                percent: formatWholePercent(Math.abs(change)),
              })
            : t('{count} conversions', { count: cur ?? 0 }),
          tooltip:
            prev !== undefined
              ? t('Conversions {count}. Previous period: {previous}.', {
                  count: formatCount(cur ?? 0),
                  previous: formatCount(prev),
                })
              : t('Conversions {count}.', { count: formatCount(cur ?? 0) }),
        }
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('Conversions')}
          expanded={groupOpen}
          notable={notable ? 1 : 0}
          summary={any && cur !== undefined ? formatCount(cur, 'compact') : undefined}
          onToggle={toggle}
          controls={`ledger-conversions-${variant}`}
        />
      )}
      <div
        id={`ledger-conversions-${variant}`}
        hidden={!groupOpen}
        className="flex flex-col gap-0.5"
      >
        {!group && (
          <NavItem
            label={t('Goals')}
            current={current}
            page={page}
            {...figure}
            render={(p) => (
              <Link
                to="/sites/$siteId/goals"
                params={{ siteId: String(site.id) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
        {hasFeature(site, 'funnels') && (
          <FunnelsNavItem site={site} current={funnelsCurrent} page={page} />
        )}
        {!group && hasFeature(site, 'subscriptions') && (
          <NavItem
            label={t('Subscriptions')}
            current={subscriptionsCurrent}
            page={page}
            render={(p) => (
              <Link
                to="/sites/$siteId/subscriptions"
                params={{ siteId: String(site.id) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
        {/* Experiments compare a goal per variant: listed once the website or app has an active goal. */}
        {!group && (any || experimentsCurrent) && (
          <NavItem
            label={t('Experiments')}
            current={experimentsCurrent}
            page={page}
            render={(p) => (
              <Link
                to="/sites/$siteId/experiments"
                params={{ siteId: String(site.id) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
      </div>
    </>
  )
}
