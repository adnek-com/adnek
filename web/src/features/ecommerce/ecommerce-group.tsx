import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useEffect } from 'react'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import { api, type Query, type Site, toRecords, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { Period } from '@/lib/dates'
import { hasFeature, useNavGroup } from '@/lib/features'
import { toApiFilters } from '@/lib/filters'
import { formatMoney, formatWholePercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { isNotable } from '@/lib/index-figures'
import { chipsOf, type SiteSearch } from '@/lib/search-params'
import { ECOMMERCE_ALIASES, ECOMMERCE_VIEWS, type EcommerceView } from './ecommerce-api'

/** Same carry rule as the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
  page: undefined,
})

/**
 * the Ecommerce group (only when the site's ecommerce reports are
 * on). Sales carries the revenue figure and a notable delta; the other rows have no figure.
 */
export function EcommerceGroup({
  site,
  search,
  period,
  comparison,
  comparable,
  current,
  variant,
  filter,
  onDelta,
}: {
  site: Site
  search: SiteSearch
  period: Period
  comparison?: Period
  comparable: boolean
  /** The current ecommerce view: '' = Sales, undefined = another page. */
  current?: '' | EcommerceView
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
  onDelta: (notable: boolean) => void
}) {
  const page = variant === 'page'
  const enabled = hasFeature(site, 'ecommerce')
  const [groupOpen, toggle] = useNavGroup(
    'ecommerce',
    site,
    page || Boolean(filter) || current !== undefined,
  )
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
    metrics: ['revenue'],
  })
  const total = (p?: Period) => ({
    queryKey: keys.query(p ? body(p) : null),
    queryFn: () => unwrap(api.POST('/api/v1/query', { body: body(p as Period) })),
    enabled: enabled && p !== undefined,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
  const now = useQuery(total(period))
  const before = useQuery(total(comparison))
  const cur = now.data ? Number(toRecords(now.data)[0]?.revenue ?? 0) : undefined
  const prev = before.data ? Number(toRecords(before.data)[0]?.revenue ?? 0) : undefined
  const notable =
    cur !== undefined &&
    prev !== undefined &&
    isNotable({ kind: 'count', current: cur, previous: prev }, comparable)
  const change = prev ? ((cur ?? 0) - prev) / prev : 0
  const visible = !filter || ECOMMERCE_ALIASES.some((x) => x.includes(filter))
  useEffect(() => onDelta(enabled && notable && groupOpen), [enabled, notable, groupOpen, onDelta])
  if (!enabled || !visible) return null

  const up = change > 0
  const exact = formatMoney(cur ?? 0, site.currency)
  const sales = {
    loading: now.isPending,
    dim: now.isFetching && !now.isPending,
    value: cur === undefined ? '' : formatMoney(cur, site.currency, 'compact'),
    delta: notable
      ? {
          text: formatWholePercent(Math.abs(change)),
          direction: up ? ('up' as const) : ('down' as const),
          tone: up ? ('good' as const) : ('bad' as const),
        }
      : undefined,
    description: notable
      ? t(up ? '{exact} revenue, up {percent}' : '{exact} revenue, down {percent}', {
          exact,
          percent: formatWholePercent(Math.abs(change)),
        })
      : t('{exact} revenue', { exact }),
    tooltip:
      prev !== undefined
        ? t('Revenue {exact}. Previous period: {previous}.', {
            exact,
            previous: formatMoney(prev, site.currency),
          })
        : t('Revenue {exact}.', { exact }),
  }
  const siteId = String(site.id)
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('Ecommerce')}
          expanded={groupOpen}
          notable={notable ? 1 : 0}
          summary={cur === undefined ? undefined : formatMoney(cur, site.currency, 'compact')}
          onToggle={toggle}
          controls={`ledger-ecommerce-${variant}`}
        />
      )}
      <div id={`ledger-ecommerce-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
        <NavItem
          label={t('Sales')}
          current={current === ''}
          page={page}
          {...sales}
          render={(p) => (
            <Link
              to="/sites/$siteId/ecommerce"
              params={{ siteId }}
              search={carry as never}
              activeOptions={{ exact: true }}
              {...p}
            />
          )}
        />
        {(Object.keys(ECOMMERCE_VIEWS) as EcommerceView[]).map((v) => (
          <NavItem
            key={v}
            label={ECOMMERCE_VIEWS[v].title}
            current={current === v}
            page={page}
            render={(p) => (
              <Link
                to="/sites/$siteId/ecommerce/$view"
                params={{ siteId, view: v }}
                search={carry as never}
                {...p}
              />
            )}
          />
        ))}
      </div>
    </>
  )
}
