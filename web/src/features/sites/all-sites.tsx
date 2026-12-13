import { useQueries } from '@tanstack/react-query'
import { Link, Navigate, useNavigate, useSearch } from '@tanstack/react-router'
import { AlertTriangle, ChevronDown, Plus } from 'lucide-react'
import { useId, useState } from 'react'
import { Page } from '@/components/layout/page'
import { Toolbar } from '@/components/layout/toolbar'
import { CollectionToolbar } from '@/components/settings/page'
import { Banner } from '@/components/ui/banner'
import { Button, buttonVariants } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { DataTable } from '@/components/ui/data-table'
import { DateRangePicker } from '@/components/ui/date-range-picker'
import { Delta } from '@/components/ui/delta'
import { EmptyState } from '@/components/ui/empty-state'
import { Sparkline } from '@/components/ui/kpi-strip'
import {
  Menu,
  MenuContent,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
  MenuTrigger,
} from '@/components/ui/menu'
import { Tooltip } from '@/components/ui/tooltip'
import { NewGroupButton, siteCaption } from '@/features/sites/group'
import { SiteNetwork } from '@/features/sites/site-network'
import { api, type QueryResult, type Site, toRecords, unwrap, useSites } from '@/lib/api/client'
import { comparisonBlocked, computeDelta } from '@/lib/compare'
import { dayKey, eachDay, type Period, ymd } from '@/lib/dates'
import { trackedSites } from '@/lib/features'
import { formatCount, formatDayRange, formatMoney, formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { usePageTitle } from '@/lib/page-title'
import {
  type CompareMode,
  compareModeOf,
  comparePatch,
  comparisonPeriod,
  defaultRangeKey,
  resolvePeriod,
  type SiteSearch,
} from '@/lib/search-params'
import { cn } from '@/lib/utils'

type Row = Site & {
  visitors?: number
  previous?: number
  revenue?: number
  daily?: number[]
  period: Period
  comparison?: Period
  firstEventDay?: string
  /** The batch with this site failed: "Couldn't load", not "–" (no data). */
  failed?: boolean
}

/** No events for this long ⇒ "⚠ No events in 24 h" and Needs attention (UX-04). */
const QUIET_MS = 86_400_000
/** Needs attention: visitors fell by half against a previous period with at least this many. */
const DROP = -0.5
const DROP_FLOOR = 20

/** A site to look at first: never tracked, quiet for 24 h, failed to load, or traffic halved. */
function needsAttention(r: Row): boolean {
  if (r.kind === 'group') return false
  if (r.failed || !r.last_event_at) return true
  if (Date.now() - Date.parse(r.last_event_at) > QUIET_MS) return true
  return (
    changeOf(r) !== undefined && (changeOf(r) as number) <= DROP && (r.previous ?? 0) >= DROP_FLOOR
  )
}

/** Relative change of visitors (sorting and Needs attention); undefined without a comparable previous period. */
function changeOf(r: Row): number | undefined {
  if (!r.comparison || r.visitors === undefined || !r.previous) return undefined
  if (r.firstEventDay && r.comparison.from < r.firstEventDay) return undefined
  return (r.visitors - r.previous) / r.previous
}

type Batch = {
  ids: number[]
  split: boolean
  tz: string
  period: Period
  comparison?: Period
  revenue: boolean
}

/**
 * Groups sites with the same time zone, period and comparison into multi-site queries (site dimension);
 * chunks keep 100 sites and 10,000 daily rows per query (the API limits). Groups query alone.
 */
function batchesOf(
  per: { site: Site; tz: string; period: Period; comparison?: Period }[],
): Batch[] {
  const groups = new Map<string, Batch>()
  const out: Batch[] = []
  for (const { site, tz, period, comparison } of per) {
    const revenue = Boolean(site.features.includes('ecommerce'))
    if (site.kind === 'group') {
      out.push({ ids: [site.id], split: false, tz, period, comparison, revenue })
      continue
    }
    const key = JSON.stringify([tz, period, comparison])
    const size = Math.max(1, Math.min(100, Math.floor(10_000 / eachDay(period).length)))
    let g = groups.get(key)
    if (!g || g.ids.length >= size) {
      g = { ids: [], split: true, tz, period, comparison, revenue: false }
      groups.set(key, g)
      out.push(g)
    }
    g.ids.push(site.id)
    g.revenue ||= revenue
  }
  return out
}

/** One site's period: the same rules as its Overview (site-context), so the figures agree (B17). */
function periodsOf(s: Site, search: SiteSearch) {
  const tz = s.timezone || 'UTC'
  const firstEventDay = s.first_event_at ? ymd(new Date(s.first_event_at), tz) : undefined
  const today = ymd(new Date(), tz)
  const { period, presetKey } = resolvePeriod(search, today, firstEventDay)
  return {
    tz,
    today,
    firstEventDay,
    period,
    presetKey,
    defaultKey: defaultRangeKey(today, firstEventDay),
    comparison: comparisonPeriod(period, search.compare, search),
  }
}

/**
 * All websites and apps: the automatic group's reports when the API lists it (the person can read
 * every website and app, terminology.md D4), else the portfolio table.
 */
export function AllSites() {
  const search = useSearch({ strict: false }) as SiteSearch
  const sites = useSites().data
  const all = sites?.find((s) => s.all)
  if (all && trackedSites(sites).length >= 2)
    return (
      <Navigate
        to="/sites/$siteId"
        params={{ siteId: String(all.id) }}
        search={search as never}
        replace
      />
    )
  return <Portfolio />
}

/**
 * §5.11 the portfolio (v3: `wide` page, D3): the list of websites and apps. Follows the global range
 * and compare, so a visitor count equals its switcher figure and its Overview KPI.
 */
function Portfolio() {
  usePageTitle(t('All websites and apps'))
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as SiteSearch
  const sites = useSites()
  const list = (sites.data ?? []).filter((s) => !s.all)
  const anyEcommerce = list.some((s) => s.features.includes('ecommerce'))
  const per = list.map((s) => ({ site: s, ...periodsOf(s, search) }))
  // UX-04: one batched query pair per group of sites that share time zone, period and comparison (usually
  // one group), split by the site dimension, instead of three queries per site. Groups span their
  // members, so each keeps its own pair.
  const batches = batchesOf(per)
  const results = useQueries({
    queries: batches.flatMap(({ ids, split, tz, period, comparison, revenue }) => {
      const scope = {
        site_ids: ids,
        timezone: tz,
        ...period,
        ...(split ? { dimensions: ['site'] } : {}),
      }
      const bodies = [
        {
          ...scope,
          metrics: revenue ? ['visitors', 'revenue'] : ['visitors'],
          limit: ids.length,
          ...(comparison ? { compare_from: comparison.from, compare_to: comparison.to } : {}),
        },
        { ...scope, metrics: ['visitors'], interval: 'day' as const, limit: 10_000 },
      ]
      return bodies.map((body) => ({
        queryKey: ['query', body],
        queryFn: () => unwrap(api.POST('/api/v1/query', { body })),
        staleTime: 60_000,
      }))
    }),
  })
  const bySite = new Map<number, Partial<Row>>()
  batches.forEach(({ ids, split, tz, period }, b) => {
    const totals = results[2 * b]
    const daily = results[2 * b + 1]
    const siteOf = (r: Record<string, unknown>) => (split ? Number(r.site) : (ids[0] as number))
    const now = totals?.data ? toRecords(totals.data as QueryResult) : undefined
    const before = (totals?.data as QueryResult | undefined)?.comparison
    const prev = before
      ? toRecords({ ...(totals?.data as QueryResult), rows: before.rows })
      : undefined
    const days = daily?.data ? toRecords(daily.data as QueryResult) : undefined
    for (const id of ids) {
      const mine = <T extends Record<string, unknown>>(rs: T[] | undefined) =>
        rs?.filter((r) => siteOf(r) === id)
      const cur = mine(now)?.[0]
      const byDay =
        mine(days) && new Map(mine(days)?.map((r) => [dayKey(r.date, tz), Number(r.visitors ?? 0)]))
      bySite.set(id, {
        failed: Boolean(totals?.isError),
        visitors: now ? Number(cur?.visitors ?? 0) : undefined,
        revenue: now ? Number(cur?.revenue ?? 0) : undefined,
        previous: prev ? Number(mine(prev)?.[0]?.visitors ?? 0) : undefined,
        daily: byDay && eachDay(period).map((d) => byDay.get(d) ?? 0),
      })
    }
  })
  const retry = () => {
    for (const r of results) if (r.isError) r.refetch()
  }
  const failed = results.some((r) => r.isError)
  const rows: Row[] = per.map(({ site, period, comparison, firstEventDay }) => {
    const got = bySite.get(site.id) ?? {}
    return {
      ...site,
      ...got,
      period,
      comparison,
      firstEventDay,
      revenue: site.features.includes('ecommerce') ? got.revenue : undefined,
    }
  })
  const [query, setQuery] = useState('')
  const [view, setView] = useState<'all' | 'attention'>('all')
  const attention = rows.filter(needsAttention)
  const needle = query.trim().toLowerCase()
  const shown = (view === 'attention' ? attention : rows).filter(
    (r) =>
      !needle || r.name.toLowerCase().includes(needle) || r.domain.toLowerCase().includes(needle),
  )

  const lead = per[0]
  // M1: when no listed site can be compared, the control says so (every Change cell is "–").
  const notes = per.map((p) => comparisonBlocked(p.comparison, p.firstEventDay))
  const blocked = notes.length > 0 && notes.every(Boolean) ? notes[0] : undefined
  const setSearch = (patch: Partial<SiteSearch>) =>
    navigate({
      to: '.',
      search: ((prev: SiteSearch) => {
        const next: Record<string, unknown> = { ...prev, ...patch }
        for (const k of Object.keys(next)) if (next[k] === undefined) delete next[k]
        return next
      }) as never,
    })

  return (
    <Page width="wide">
      <Toolbar
        title={t('All websites and apps')}
        scope={
          lead && (
            <>
              <DateRangePicker
                variant="ghost"
                value={lead.period}
                presetKey={lead.presetKey}
                today={lead.today}
                timeZone={lead.tz}
                onChange={(p, key) =>
                  setSearch(
                    key
                      ? {
                          range: key === lead.defaultKey ? undefined : key,
                          from: undefined,
                          to: undefined,
                        }
                      : { range: undefined, from: p.from, to: p.to },
                  )
                }
              />
              <CompareControl search={search} onChange={setSearch} note={blocked} />
            </>
          )
        }
        actions={
          <>
            <NewGroupButton />
            <Button asChild>
              <Link to="/sites/new" search={{ kind: 'app' }}>
                {t('Add app')}
              </Link>
            </Button>
            <Button asChild variant="primary">
              <Link to="/sites/new">
                <Plus aria-hidden="true" />
                {t('Add website')}
              </Link>
            </Button>
          </>
        }
      />
      {/* UX-04: an agency triages 40 sites here: find one, or only those that need attention. */}
      {list.length > 0 && (
        <CollectionToolbar
          search={{
            value: query,
            onChange: setQuery,
            label: t('Find a website or app'),
            rows: list.length,
          }}
          filter={{
            value: view,
            onChange: setView,
            options: [
              { value: 'all', label: t('All'), count: rows.length },
              { value: 'attention', label: t('Needs attention'), count: attention.length },
            ],
          }}
        />
      )}
      {failed && (
        <Banner tone="danger" className="mb-2">
          {t("Some figures couldn't load.")}{' '}
          <button
            type="button"
            onClick={retry}
            className="hit-area rounded-sm font-medium text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
          >
            {t('Try again')}
          </button>
        </Banner>
      )}
      <Card>
        {sites.isError ? (
          <EmptyState
            error
            title={t("The list of websites and apps couldn't load.")}
            onRetry={() => sites.refetch()}
            details={sites.error.message}
          />
        ) : (
          <DataTable<Row>
            caption={t('All websites and apps, visitors in the selected period')}
            rows={shown}
            rowId={(r) => String(r.id)}
            loading={sites.isPending}
            loadingRows={3}
            rowHeight="double"
            onRowActivate={(r) =>
              navigate({
                to: '/sites/$siteId',
                params: { siteId: String(r.id) },
                search: search as never,
              })
            }
            empty={
              rows.length === 0 ? (
                <EmptyState title={t('No websites or apps yet')}>
                  {t('Add a website or app to get its tracking code.')}
                </EmptyState>
              ) : view === 'attention' && !needle ? (
                <EmptyState title={t('Nothing needs attention')}>
                  {t(
                    'Every website and app sent events in the last 24 hours and none lost half its visitors.',
                  )}
                </EmptyState>
              ) : (
                <EmptyState title={t('No matching websites or apps')} />
              )
            }
            listRow={{ trailing: (r) => formatCount(r.visitors) }}
            columns={[
              {
                id: 'name',
                header: t('Name'),
                kind: 'dimension',
                value: (r) => r.name,
                title: (r) => `${r.name}, ${siteCaption(r)}`,
                // Two lines in the table (52 px rows) and in the phone list row alike.
                render: (r) => (
                  <span className="flex min-w-0 flex-col *:truncate">
                    <span className="font-medium text-fg">{r.name}</span>
                    <span className="text-callout font-normal text-fg-muted">{siteCaption(r)}</span>
                  </span>
                ),
              },
              {
                id: 'visitors',
                header: t('Visitors'),
                kind: 'metric',
                value: (r) => r.visitors ?? -1,
                render: (r) => (r.failed ? <Failed /> : formatCount(r.visitors)),
              },
              {
                id: 'change',
                header: t('Change'),
                kind: 'metric',
                // Sortable: "who dropped most" first (rows without a comparable period sort last).
                value: (r) => changeOf(r) ?? -1e9,
                className: 'max-md:hidden',
                render: (r) =>
                  r.failed ? (
                    <span className="text-fg-subtle">–</span>
                  ) : r.comparison &&
                    r.last_event_at &&
                    r.visitors !== undefined &&
                    r.previous !== undefined ? (
                    <Delta
                      delta={deltaOf(r)}
                      comparisonLabel={formatDayRange(r.comparison.from, r.comparison.to)}
                      previousText={formatCount(r.previous)}
                    />
                  ) : (
                    <span className="text-fg-subtle">–</span>
                  ),
              },
              {
                id: 'trend',
                header: t('Trend'),
                kind: 'metric',
                sortable: false,
                value: () => 0,
                className: 'max-lg:hidden',
                render: (r) =>
                  r.daily && r.daily.length > 1 ? (
                    <Sparkline values={r.daily} width={64} className="ml-auto block" />
                  ) : null,
              },
              ...(anyEcommerce
                ? [
                    {
                      id: 'revenue',
                      header: t('Revenue'),
                      kind: 'metric' as const,
                      value: (r: Row) => r.revenue ?? 0,
                      className: 'max-md:hidden',
                      render: (r: Row) =>
                        r.features.includes('ecommerce')
                          ? formatMoney(r.revenue, r.currency, 'kpi')
                          : '–',
                    },
                  ]
                : []),
              {
                id: 'tracking',
                header: t('Tracking'),
                kind: 'metric',
                // Sortable: the longest-quiet sites first (never tracked count as the oldest).
                value: (r) => (r.last_event_at ? Date.parse(r.last_event_at) : 0),
                className: 'w-52 text-left font-normal max-md:hidden',
                render: (r) => <TrackingStatus site={r} />,
              },
            ]}
          />
        )}
      </Card>
      {/* traffic between the websites (readable ones only). */}
      {lead && (
        <SiteNetwork
          siteIds={list.filter((s) => s.kind !== 'group').map((s) => s.id)}
          period={lead.period}
          timezone={lead.tz}
        />
      )}
    </Page>
  )
}

/** T2(a): "–" with the reason when the previous period predates tracking; never "New" (B18). */
function deltaOf(r: Row) {
  const d = computeDelta({
    current: r.visitors,
    previous: r.previous,
    unit: 'count',
    comparability: r.comparison && {
      previousFrom: r.comparison.from,
      previousTo: r.comparison.to,
      firstEventDay: r.firstEventDay,
    },
  })
  return d.kind === 'new'
    ? ({
        kind: 'none',
        reason: 'unavailable',
        message: t('No visitors in the previous period.'),
      } as const)
    : d
}

/** A row whose figures failed to load: says so (the banner above retries), never a bare "–". */
function Failed() {
  return (
    <span className="inline-flex items-center gap-1 text-danger">
      <AlertTriangle aria-hidden="true" className="size-3.5" />
      {t("Couldn't load")}
    </span>
  )
}

function TrackingStatus({ site }: { site: Site }) {
  if (!site.last_event_at) return <span className="text-fg-muted">{t('No events yet')}</span>
  const ago = Date.now() - Date.parse(site.last_event_at)
  if (ago > QUIET_MS)
    return (
      <span className="text-warning-subtle-fg">
        <span aria-hidden="true">⚠ </span>
        {ago < 2 * 86_400_000
          ? t('No events in 24 hours')
          : t('No events in {floor} days', { floor: Math.floor(ago / 86_400_000) })}
      </span>
    )
  return (
    <span className="text-fg-muted">
      <span
        aria-hidden="true"
        className="mr-1.5 inline-block size-1.5 rounded-full bg-success align-middle"
      />
      {t('Receiving · {relativeTime}', { relativeTime: formatRelativeTime(ago / 1000) })}
    </span>
  )
}

/** The bar's compare control on All sites (§5.4 without the custom range, which needs one site). */
export function CompareControl({
  search,
  onChange,
  note,
}: {
  search: SiteSearch
  onChange: (patch: Partial<SiteSearch>) => void
  /** Why no listed site can be compared; the button then reads "No comparison" (M1). */
  note?: string
}) {
  const mode = compareModeOf(search)
  const noteId = useId()
  const label = {
    previous: t('vs previous period'),
    year: t('vs last year'),
    off: t('No comparison'),
    custom: t('vs custom range'),
  }[mode]
  return (
    <Menu modal={false}>
      <Tooltip content={note}>
        <MenuTrigger
          aria-describedby={note ? noteId : undefined}
          className={cn(
            buttonVariants({ variant: 'ghost' }),
            'px-2 data-[state=open]:bg-muted',
            note ? 'text-fg-muted' : 'text-fg',
          )}
        >
          {note ? t('No comparison') : label}
          <ChevronDown aria-hidden="true" className="size-3.5 text-fg-subtle" />
        </MenuTrigger>
      </Tooltip>
      {note && (
        <span id={noteId} hidden>
          {note}
        </span>
      )}
      <MenuContent>
        <MenuRadioGroup
          value={mode}
          onValueChange={(v) => onChange(comparePatch(v as CompareMode))}
        >
          <MenuRadioItem value="previous">{t('Previous period')}</MenuRadioItem>
          <MenuRadioItem value="year">{t('Same period last year')}</MenuRadioItem>
          {mode === 'custom' && <MenuRadioItem value="custom">{label}</MenuRadioItem>}
          <MenuSeparator />
          <MenuRadioItem value="off">{t('No comparison')}</MenuRadioItem>
        </MenuRadioGroup>
      </MenuContent>
    </Menu>
  )
}
