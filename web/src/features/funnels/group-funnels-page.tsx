import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { ChevronRight, Pencil, Plus } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { Page } from '@/components/layout/page'
import { type Crumb, Toolbar } from '@/components/layout/toolbar'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { DateRangePicker } from '@/components/ui/date-range-picker'
import { SheetDock } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { CompareControl } from '@/features/sites/all-sites'
import { useMayManage } from '@/features/sites/site-general-pane'
import { ApiError, useSites } from '@/lib/api/client'
import { type Comparability, comparisonBlocked, computeDelta } from '@/lib/compare'
import { ymd } from '@/lib/dates'
import {
  formatCount,
  formatDay,
  formatDayRange,
  formatPercent,
  MISSING,
  middleTruncate,
} from '@/lib/format'
import { t } from '@/lib/i18n'
import { usePageTitle } from '@/lib/page-title'
import {
  comparisonPeriod,
  defaultRangeKey,
  resolvePeriod,
  type SiteSearch,
} from '@/lib/search-params'
import { CONFLICT_PRESETS, honestLabel, type SiteGroup } from '../sites/groups-api'
import { FunnelBars } from './funnel-bars'
import { Stat } from './funnels-page'
import { GroupFunnelSheet } from './group-funnel-builder'
import {
  GROUP_WINDOWS,
  type GroupFunnel,
  type GroupFunnelHeadline,
  type GroupFunnelStep,
  groupStepName,
  groupStepRule,
  groupStepsSummary,
  groupZone,
  toFigures,
  tooLong,
  useGoalsOf,
  useGroupFunnelHeadlines,
  useGroupFunnelRun,
  useGroupFunnels,
  useSiteGroup,
} from './group-funnels-api'

/** Range and comparison carry over between All sites and the group's funnels; per-page state does not. */
const carry = (s: Record<string, unknown>) => ({ ...s, action: undefined })

/**
 * Everything both group funnel pages share: the group, its members (by name), the group's zone, the period of the
 * URL in that zone, the comparison, the head row's date picker and names for steps.
 */
function useGroupScope(groupId: number) {
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as SiteSearch
  const group = useSiteGroup(groupId)
  const sites = useSites().data ?? []
  const g = group.data
  const members = g
    ? sites.filter((s) => g.site_ids.includes(s.id)).sort((a, b) => a.name.localeCompare(b.name))
    : []
  const tz = g ? groupZone(g, sites) : 'UTC'
  const today = ymd(new Date(), tz)
  const firstEvents = members.flatMap((s) => (s.first_event_at ? [s.first_event_at] : [])).sort()
  const firstEventDay = firstEvents[0] ? ymd(new Date(firstEvents[0]), tz) : undefined
  const { period, presetKey } = resolvePeriod(search, today, firstEventDay)
  const comparison = comparisonPeriod(period, search.compare, search)
  // Steps on different sites join only from the group's creation (its first day in the group's zone).
  const startDay = g ? ymd(new Date(g.created_at), tz) : undefined
  const goals = useGoalsOf(g?.site_ids ?? [])
  const names = {
    siteName: (id: number) => members.find((s) => s.id === id)?.name ?? `#${id}`,
    goalName: (id: number) => goals.get(id)?.name,
  }
  const setSearch = (patch: Partial<SiteSearch>) =>
    navigate({
      to: '.',
      search: ((prev: SiteSearch) => {
        const next: Record<string, unknown> = { ...prev, ...patch }
        for (const k of Object.keys(next)) if (next[k] === undefined) delete next[k]
        return next
      }) as never,
    })
  const range = (
    <DateRangePicker
      variant="ghost"
      value={period}
      presetKey={presetKey}
      today={today}
      timeZone={tz}
      onChange={(p, key) =>
        setSearch(
          key
            ? {
                range: key === defaultRangeKey(today, firstEventDay) ? undefined : key,
                from: undefined,
                to: undefined,
              }
            : { range: undefined, from: p.from, to: p.to },
        )
      }
    />
  )
  const crumbs = (last?: string): Crumb[] => [
    { label: t('All websites and apps'), link: { to: '/sites', search: carry({ ...search }) } },
    ...(g
      ? [
          {
            label: t('{name}: funnels', { name: g.name }),
            link: {
              to: '/groups/$groupId/funnels',
              params: { groupId: String(groupId) },
              search: carry({ ...search }),
            },
          },
        ]
      : []),
    ...(last ? [{ label: last }] : []),
  ]
  return {
    group,
    g,
    members,
    tz,
    period,
    comparison,
    startDay,
    names,
    search,
    setSearch,
    range,
    crumbs,
  }
}

type Scope = ReturnType<typeof useGroupScope>

/** "Paused for Acme Shop (Strict EU): its new visits no longer join across sites." */
function PausedBanner({ group, scope }: { group?: SiteGroup; scope: Scope }) {
  if (!group?.conflicts.length) return null
  return (
    <Banner tone="warning">
      {t('Paused for {map}: its new visits no longer join across sites.', {
        map: group.conflicts
          .map(
            (c) => `${scope.names.siteName(c.site_id)} (${CONFLICT_PRESETS[c.preset] ?? c.preset})`,
          )
          .join(', '),
      })}
    </Banner>
  )
}

/** The page states that replace a group page's content: loading, unknown group, partial access. */
function GroupGate({
  scope,
  denied,
  children,
}: {
  scope: Scope
  denied: boolean
  children: ReactNode
}) {
  if (scope.group.isPending) return <Skeleton className="h-40 rounded-lg" />
  if (denied)
    return (
      <EmptyState size="page" title={t("This group includes sites you can't read")}>
        {t('Ask an admin for access to all of its sites.')}
      </EmptyState>
    )
  if (!scope.g)
    return (
      <EmptyState
        size="page"
        title={t('Page not found')}
        action={
          <Button asChild>
            <Link to="/sites">{t('All websites and apps')}</Link>
          </Button>
        }
      />
    )
  return children
}

const forbidden = (e: unknown) => e instanceof ApiError && e.status === 403

/** A group's cross-site funnels, with this period's conversion; opened from the group's section in All sites. */
export function GroupFunnelsPage({ groupId }: { groupId: number }) {
  const scope = useGroupScope(groupId)
  const { g, members, period } = scope
  const navigate = useNavigate()
  const funnels = useGroupFunnels(g ? groupId : undefined)
  const canEdit = useMayManage('funnels:write')
  const search = useSearch({ strict: false }) as { action?: string }
  const [creating, setCreating] = useState(search.action === 'new' && canEdit)
  usePageTitle(g ? t('{name}: funnels', { name: g.name }) : t('Funnels'))
  // ?action=new opens the builder (above), then the URL is cleaned.
  useEffect(() => {
    if (search.action) navigate({ to: '.', search: carry as never, replace: true })
  }, [search.action, navigate])
  const denied = forbidden(funnels.error)
  const all = funnels.data ?? []
  const open = (f: GroupFunnel) =>
    navigate({
      to: '/groups/$groupId/funnels/$funnelId',
      params: { groupId: String(groupId), funnelId: String(f.id) },
      search: carry as never,
    })
  const ready = Boolean(g) && funnels.isSuccess
  return (
    <Page width="wide">
      <Toolbar
        crumbs={scope.crumbs()}
        scope={ready && all.length > 0 && scope.range}
        actions={
          ready &&
          canEdit && (
            <Button variant="primary" aria-haspopup="dialog" onClick={() => setCreating(true)}>
              <Plus aria-hidden="true" />
              {t('New funnel')}
            </Button>
          )
        }
        banner={
          ready && (g?.conflicts.length || (all.length > 0 && tooLong(period))) ? (
            <div className="flex flex-col gap-2">
              <PausedBanner group={g} scope={scope} />
              {all.length > 0 && tooLong(period) && (
                <Banner tone="warning">
                  {t('Cross-site funnels cover at most 92 days. Choose a shorter period.')}
                </Banner>
              )}
            </div>
          ) : undefined
        }
      />
      <GroupGate scope={scope} denied={denied}>
        <SheetDock
          sheet={
            creating &&
            g && (
              <GroupFunnelSheet
                group={g}
                members={members}
                onClose={() => setCreating(false)}
                onSaved={(f) => {
                  setCreating(false)
                  toast({ title: t('{name} created', { name: f.name }), tone: 'success' })
                  open(f)
                }}
              />
            )
          }
        >
          {funnels.isPending ? (
            <Skeleton className="h-40 rounded-lg" />
          ) : funnels.isError ? (
            <Card>
              <EmptyState
                error
                title={t("Cross-site funnels couldn't load.")}
                onRetry={() => funnels.refetch()}
                details={funnels.error.message}
              />
            </Card>
          ) : all.length === 0 ? (
            <EmptyState
              size="page"
              title={t('Cross-site funnels show where people leave a path across your sites')}
            >
              {t(
                'Steps can be on different sites of {name}, e.g. an article on the blog, then a purchase in the shop.',
                { name: g?.name ?? '' },
              )}
              {!canEdit && t(' Ask someone who can edit funnels to add one.')}
            </EmptyState>
          ) : (
            // No card title: it would repeat the h1. clip keeps the sticky header in place.
            <Card className="overflow-clip">
              <GroupFunnelsTable scope={scope} funnels={all} onOpen={open} />
            </Card>
          )}
        </SheetDock>
      </GroupGate>
    </Page>
  )
}

type ListRow = { f: GroupFunnel; h?: GroupFunnelHeadline }

function GroupFunnelsTable({
  scope,
  funnels,
  onOpen,
}: {
  scope: Scope
  funnels: GroupFunnel[]
  onOpen: (f: GroupFunnel) => void
}) {
  const { g, period, tz, names } = scope
  const body = tooLong(period) ? undefined : { ...period, timezone: tz }
  const heads = useGroupFunnelHeadlines(
    g?.id ?? 0,
    funnels.map((f) => f.id),
    body,
  )
  const rows: ListRow[] = funnels.map((f) => ({ f, h: heads.byId.get(f.id) }))
  const rate = (h?: GroupFunnelHeadline) => (h?.entered ? h.conversion : undefined)
  // Without a run (period too long) the figures are "–", never a skeleton that never resolves.
  const pending = (x: ListRow, w: string) =>
    body && !x.h ? <Skeleton className={`ml-auto h-3 ${w}`} /> : MISSING
  const summary = (f: GroupFunnel) => groupStepsSummary(f.steps, names)
  const columns: DataTableColumn<ListRow>[] = [
    {
      id: 'name',
      header: t('Funnel'),
      kind: 'dimension',
      value: (x) => x.f.name,
      title: (x) => `${x.f.name}: ${summary(x.f)}`,
      render: (x) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate font-medium">{x.f.name}</span>
          <span className="truncate text-callout text-fg-subtle">
            {middleTruncate(summary(x.f), 80)}
          </span>
        </span>
      ),
    },
    {
      id: 'entered',
      header: t('Entered'),
      kind: 'metric',
      className: 'w-28',
      value: (x) => x.h?.entered ?? -1,
      render: (x) => (x.h ? formatCount(x.h.entered) : pending(x, 'w-12')),
    },
    {
      id: 'completed',
      header: t('Completed'),
      kind: 'metric',
      className: 'w-28 max-md:hidden',
      value: (x) => x.h?.completed ?? -1,
      render: (x) => (x.h ? formatCount(x.h.completed) : MISSING),
    },
    {
      id: 'conversion',
      header: t('Conversion'),
      kind: 'metric',
      emphasis: true,
      className: 'w-40',
      value: (x) => rate(x.h) ?? -1,
      render: (x) => {
        const v = rate(x.h)
        if (x.h?.error) return <span title={x.h.error}>{MISSING}</span>
        if (v === undefined) return x.h ? MISSING : pending(x, 'w-16')
        return (
          <span className="inline-flex items-center justify-end gap-2">
            <span aria-hidden="true" className="h-1.5 w-12 overflow-hidden rounded-full bg-subtle">
              <span className="block h-full bg-series-1" style={{ width: `${v * 100}%` }} />
            </span>
            {formatPercent(v)}
          </span>
        )
      },
    },
  ]
  return (
    <DataTable
      caption={t('Funnels of {name}', { name: g?.name ?? '' })}
      rows={rows}
      rowId={(x) => String(x.f.id)}
      columns={columns}
      rowHeight="double"
      error={heads.failed?.error?.message}
      onRetry={() => heads.failed?.refetch()}
      onRowActivate={(x) => onOpen(x.f)}
      onRowDetail={(x) => onOpen(x.f)}
      rowActions={[{ label: t('Open funnel'), icon: ChevronRight, onSelect: (x) => onOpen(x.f) }]}
      listRow={{
        secondary: (x) => summary(x.f),
        trailing: (x) => {
          const v = rate(x.h)
          return v === undefined ? null : formatPercent(v)
        },
      }}
      footnote={t('Conversion = completed ÷ entered, for people in the selected period.')}
    />
  )
}

/** One cross-site funnel: Entered, Completed, Conversion with deltas, and the step bars. */
export function GroupFunnelDetail({ groupId, funnelId }: { groupId: number; funnelId: number }) {
  const scope = useGroupScope(groupId)
  const { g, members, period, comparison, startDay, names, tz } = scope
  const navigate = useNavigate()
  const funnels = useGroupFunnels(g ? groupId : undefined)
  const canEdit = useMayManage('funnels:write')
  const [editing, setEditing] = useState(false)
  const funnel = funnels.data?.find((f) => f.id === funnelId)
  usePageTitle(funnel?.name ?? t('Funnels'), g?.name)
  const long = tooLong(period)
  const body = long
    ? undefined
    : { ...period, timezone: tz, ...(comparison ? { compare: comparison } : {}) }
  const run = useGroupFunnelRun(groupId, funnel?.id, body)
  // Bars grow in on the first result only, never on refetch.
  const animated = useRef(false)
  useEffect(() => {
    if (run.data) animated.current = true
  }, [run.data])
  const denied = forbidden(funnels.error)
  const ready = Boolean(g) && funnels.isSuccess
  const toList = () =>
    navigate({
      to: '/groups/$groupId/funnels',
      params: { groupId: String(groupId) },
      search: carry as never,
    })
  const comparability: Comparability | undefined = comparison && {
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay: startDay,
  }
  const head = (
    <Toolbar
      crumbs={scope.crumbs(funnel?.name ?? (ready ? t('Funnel not found') : undefined))}
      scope={
        funnel && (
          <>
            {scope.range}
            <CompareControl
              search={scope.search}
              onChange={scope.setSearch}
              note={comparisonBlocked(comparison, startDay)}
            />
          </>
        )
      }
      banner={funnel && g?.conflicts.length ? <PausedBanner group={g} scope={scope} /> : undefined}
    />
  )
  if (!ready || !funnel)
    return (
      <Page width="wide">
        {head}
        <GroupGate scope={scope} denied={denied}>
          {funnels.isPending ? (
            <Skeleton className="h-40 rounded-lg" />
          ) : funnels.isError ? (
            <Card>
              <EmptyState
                error
                title={t("Cross-site funnels couldn't load.")}
                onRetry={() => funnels.refetch()}
                details={funnels.error.message}
              />
            </Card>
          ) : (
            <EmptyState
              size="page"
              title={t('Funnel not found')}
              action={
                <Button asChild>
                  <Link
                    to="/groups/$groupId/funnels"
                    params={{ groupId: String(groupId) }}
                    search={carry as never}
                  >
                    {t('All funnels')}
                  </Link>
                </Button>
              }
            >
              {t('It was deleted or belongs to another group.')}
            </EmptyState>
          )}
        </GroupGate>
      </Page>
    )
  const group = g as SiteGroup
  const r = run.data
  const f = r && toFigures(r)
  const prev = r?.previous && toFigures(r.previous)
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const entered = f?.entered ?? 0
  const done = f?.completed ?? 0
  const gone =
    run.error instanceof ApiError &&
    run.error.status === 400 &&
    /not in the group|unknown goal/.test(run.error.message)
  const window = GROUP_WINDOWS.find((w) => w.value === funnel.window_days)?.label
  const stat = (v: string | undefined) => (long ? MISSING : f ? v : undefined)
  const describe = (i: number) => {
    const s = funnel.steps[i] as GroupFunnelStep
    return { name: groupStepName(s, names), rule: groupStepRule(s, names) }
  }
  return (
    <Page width="wide">
      {head}
      <SheetDock
        sheet={
          editing && (
            <GroupFunnelSheet
              group={group}
              members={members}
              funnel={funnel}
              onClose={() => setEditing(false)}
              onDeleted={() => {
                toast({ title: t('{name} deleted', { name: funnel.name }), tone: 'success' })
                toList()
              }}
              onSaved={() => {
                setEditing(false)
                toast({ title: t('Changes saved'), tone: 'success' })
              }}
            />
          )
        }
      >
        <Stack>
          <p className="-mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-callout text-fg-muted">
            <span className="min-w-0 truncate" title={groupStepsSummary(funnel.steps, names)}>
              {groupStepsSummary(funnel.steps, names)}
            </span>
            <span>{t('Within {window}', { window: window ?? funnel.window_days })}</span>
            <span>{honestLabel(group.sharing)}</span>
            {canEdit && (
              <Button
                size="sm"
                variant="ghost"
                aria-haspopup="dialog"
                onClick={() => setEditing(true)}
              >
                <Pencil aria-hidden="true" className="size-3.5" />
                {t('Edit funnel')}
              </Button>
            )}
          </p>
          {startDay && period.from < startDay && (
            <Banner>
              {t(
                "The group started on {date}. Before that, steps on different sites can't be joined, so earlier days undercount.",
                { date: formatDay(startDay, 'medium') },
              )}
            </Banner>
          )}
          {gone && (
            <Banner
              tone="danger"
              action={
                canEdit && <Button onClick={() => setEditing(true)}>{t('Edit funnel')}</Button>
              }
            >
              {t('A step uses a site or goal that is no longer in this group.')}
            </Banner>
          )}
          {f && entered > 0 && entered < 30 && (
            <Banner>
              {t('Only {entered} entered: rates can change a lot with a few {unit}.', {
                entered: formatCount(entered),
                unit: t('people'),
              })}
            </Banner>
          )}
          <dl className="grid grid-cols-3 overflow-hidden rounded-lg border bg-card [&>div]:shadow-[1px_0_0_var(--border)]">
            <Stat
              label={t('Entered')}
              value={stat(formatCount(entered))}
              delta={
                prev && f
                  ? computeDelta({
                      current: entered,
                      previous: prev.entered,
                      unit: 'count',
                      comparability,
                    })
                  : undefined
              }
              previous={formatCount(prev?.entered)}
              comparisonLabel={comparisonLabel}
            />
            <Stat
              label={t('Completed')}
              value={stat(formatCount(done))}
              delta={
                prev && f
                  ? computeDelta({
                      current: done,
                      previous: prev.completed,
                      unit: 'count',
                      comparability,
                    })
                  : undefined
              }
              previous={formatCount(prev?.completed)}
              comparisonLabel={comparisonLabel}
            />
            <Stat
              label={t('Conversion')}
              value={stat(formatPercent(entered ? done / entered : 0))}
              delta={
                prev?.entered && f
                  ? computeDelta({
                      current: entered ? done / entered : 0,
                      previous: prev.completed / prev.entered,
                      unit: 'percent',
                      comparability,
                    })
                  : undefined
              }
              previous={prev?.entered ? formatPercent(prev.completed / prev.entered) : undefined}
              comparisonLabel={comparisonLabel}
            />
          </dl>
          <Card>
            <CardHeader>
              <CardTitle>{t('Steps')}</CardTitle>
            </CardHeader>
            <div
              aria-busy={run.isFetching || undefined}
              className="px-(--card-p) pt-3 pb-(--card-p)"
            >
              {long ? (
                <EmptyState
                  className="px-0"
                  title={t('Cross-site funnels cover at most 92 days. Choose a shorter period.')}
                />
              ) : run.isPending ? (
                <div className="flex flex-col gap-3">
                  {funnel.steps.map((_, i) => (
                    // biome-ignore lint/suspicious/noArrayIndexKey: a step is its position.
                    <Skeleton key={i} className="h-9 rounded-md" />
                  ))}
                </div>
              ) : run.isError && !gone ? (
                <EmptyState
                  error
                  title={t("This funnel couldn't run.")}
                  className="px-0"
                  onRetry={() => run.refetch()}
                  details={run.error.message}
                >
                  {run.error instanceof ApiError && run.error.status === 429
                    ? t('Too many queries right now; try again in a few seconds.')
                    : undefined}
                </EmptyState>
              ) : !f ? null : entered === 0 ? (
                <EmptyState title={t('Nobody reached step 1 in this period')} className="px-0">
                  {describe(0).rule}
                </EmptyState>
              ) : (
                <div className={run.isFetching ? 'opacity-60 transition-opacity' : undefined}>
                  <FunnelBars
                    result={f}
                    previous={prev}
                    animate={!animated.current}
                    unit="people"
                    comparisonLabel={comparisonLabel}
                    comparability={comparability}
                    describe={describe}
                  />
                </div>
              )}
            </div>
          </Card>
        </Stack>
      </SheetDock>
    </Page>
  )
}
