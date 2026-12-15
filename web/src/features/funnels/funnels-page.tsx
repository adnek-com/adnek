import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { ChevronDown, ChevronRight, Pencil, Plus } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { Delta } from '@/components/ui/delta'
import { SheetDock } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { usePublishCompareNote, useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { useMayManage } from '@/features/sites/site-general-pane'
import { ApiError, api, type Site, toRecords, unwrap, useStats } from '@/lib/api/client'
import { dimensionName } from '@/lib/areas'
import { type Comparability, checkComparability, computeDelta } from '@/lib/compare'
import { dayKey, eachDay, ymd } from '@/lib/dates'
import {
  dimensionValueLabel,
  formatCount,
  formatDayRange,
  formatDuration,
  formatPercent,
  MISSING,
  middleTruncate,
} from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { useGoals } from '../goals/goals-api'
import { NoDataEmpty } from '../report/breakdown'
import { FunnelBars } from './funnel-bars'
import { type BuilderTarget, FunnelSheet } from './funnel-builder'
import {
  type Funnel,
  type FunnelHeadline,
  type FunnelResult,
  type FunnelRun,
  optionsSummary,
  stepName,
  stepRule,
  stepsSummary,
  TEMPLATES,
  unitWord,
  useFunnelHeadlines,
  useFunnelRun,
  useFunnels,
  useGoalsOf,
  useSiteName,
} from './funnels-api'

const BREAKDOWNS = ['channel', 'device_type', 'country', 'entry_page'] as const

/** Carry rule of the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
})

/** The run body of the page: period, timezone and filter chips (+ breakdown, comparison). */
function useRunBody(
  extra?: Pick<FunnelRun, 'breakdown'>,
  withCompare = false,
): FunnelRun | undefined {
  const { base, period, comparison, filterError } = useSite()
  if (filterError) return undefined
  return {
    ...period,
    timezone: base.timezone,
    ...(base.filters?.length ? { filters: base.filters } : {}),
    ...(extra?.breakdown ? { breakdown: extra.breakdown } : {}),
    ...(withCompare && comparison ? { compare: comparison } : {}),
  }
}

/**
 * T2/T2a (design-system §4.7), as the KPI strip: no deltas against days before the site's first event, and no
 * deltas ("Not enough data") when under 90 % of the comparison days have visits; a partial note below 100 %.
 */
function useComparability(): Comparability | undefined {
  const { site, base, comparison, timezone } = useSite()
  const daily = useStats(
    comparison ? { ...base, ...comparison, metrics: ['visits'], interval: 'day' } : undefined,
  )
  if (!comparison) return undefined
  const firstEventDay = site.first_event_at
    ? ymd(new Date(site.first_event_at), timezone)
    : undefined
  const c: Comparability = {
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay,
  }
  if (!daily.data) return c
  const withData = new Set(
    toRecords(daily.data)
      .filter((r) => Number(r.visits ?? 0) > 0)
      .map((r) => dayKey(r.date, timezone)),
  )
  const days = eachDay(comparison)
  return {
    ...c,
    previousDaysWithData: days.filter((d) => withData.has(d)).length,
    missingDays: days.filter((d) => !withData.has(d)),
  }
}
/** Goal id → name, for goal steps (a group's goals are its members'). */
function useGoalName(site: Site) {
  const group = site.kind === 'group'
  const goals = useGoals(group ? undefined : site.id).data
  const memberGoals = useGoalsOf(group ? (site.site_ids ?? []) : [])
  return (id: number) => (group ? memberGoals.get(id) : goals?.find((g) => g.id === id))?.name
}

/** Funnels area (Conversions group): the site's funnels with this period's conversion, templates when empty. */
export function FunnelsPage() {
  const { site } = useSite()
  const funnels = useFunnels(site.id)
  const canEdit = useMayManage('funnels:write')
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as { action?: string }
  const [status, setStatus] = useState<'active' | 'archived'>('active')
  const [target, setTarget] = useState<BuilderTarget | null>(
    search.action === 'new' && canEdit ? {} : null,
  )
  // ⌘K "New funnel" arrives with ?action=new: the builder opened above, then the URL is cleaned.
  useEffect(() => {
    if (search.action)
      navigate({
        to: '.',
        search: ((s: Record<string, unknown>) => ({ ...s, action: undefined })) as never,
        replace: true,
      })
  }, [search.action, navigate])
  const goalName = useGoalName(site)
  const all = funnels.data ?? []
  const visible = all.filter((f) => f.archived === (status === 'archived'))
  const archivedCount = all.filter((f) => f.archived).length
  const open = (f: Funnel) =>
    navigate({
      to: '/sites/$siteId/funnels/$funnelId',
      params: { siteId: String(site.id), funnelId: String(f.id) },
      search: carry as never,
    })
  function saved(f: Funnel, created: boolean) {
    setTarget(null)
    toast({
      title: created ? t('{name} created', { name: f.name }) : t('Changes saved'),
      description: created ? t('It already covers your stored history.') : undefined,
      tone: 'success',
    })
    if (created) open(f)
  }
  const empty = funnels.isSuccess && all.length === 0
  return (
    <>
      <SiteToolbar
        title={t('Funnels')}
        // §2.3: no scope controls and no Share while there is nothing to report.
        scope={!empty}
        // §5.13.3: the list has no Δ column, so the compare control would act on nothing (M1).
        compare={false}
        share={!empty}
        // D8: the one create action lives in the head row (Share as ghost to its left).
        actions={
          canEdit && (
            <Button variant="primary" aria-haspopup="dialog" onClick={() => setTarget({})}>
              <Plus aria-hidden="true" />
              {t('New funnel')}
            </Button>
          )
        }
      />
      {/* M2: the funnel sheet docks next to the list from 64rem, as New alert does. */}
      <SheetDock
        sheet={
          target && (
            <FunnelSheet
              site={site}
              target={target}
              onClose={() => setTarget(null)}
              onSaved={saved}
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
              title={t("Funnels couldn't load.")}
              onRetry={() => funnels.refetch()}
              details={funnels.error.message}
            />
          </Card>
        ) : empty ? (
          <EmptyState
            size="page"
            title={t('Funnels show where people leave a path')}
            action={
              canEdit && (
                // The one secondary action (D8): differs from the head row's "New funnel".
                <Menu modal={false}>
                  <MenuTrigger asChild>
                    <Button>
                      {t('Start from a template')}
                      <ChevronDown aria-hidden="true" />
                    </Button>
                  </MenuTrigger>
                  <MenuContent align="start">
                    {TEMPLATES.map((item) => (
                      <MenuItem key={item.name} onSelect={() => setTarget({ template: item })}>
                        {item.name}
                      </MenuItem>
                    ))}
                  </MenuContent>
                </Menu>
              )
            }
          >
            {t(
              'Define the steps once and see conversion and drop-off for your whole history, not just from today.',
            )}
            {!canEdit && t(' Ask someone who can edit funnels to add one.')}
          </EmptyState>
        ) : (
          // No card title: it would repeat the h1 (§3). clip keeps the sticky header in place.
          <Card className="overflow-clip">
            {archivedCount > 0 && (
              <CardHeader>
                <SegmentedControl
                  label={t('Show')}
                  value={status}
                  onValueChange={setStatus}
                  options={[
                    {
                      value: 'active',
                      label: t('Active {count}', { count: all.length - archivedCount }),
                    },
                    { value: 'archived', label: t('Archived {count}', { count: archivedCount }) },
                  ]}
                />
              </CardHeader>
            )}
            <FunnelsTable funnels={visible} goalName={goalName} onOpen={open} />
          </Card>
        )}
      </SheetDock>
    </>
  )
}

type ListRow = { f: Funnel; h?: FunnelHeadline }

function FunnelsTable({
  funnels,
  goalName,
  onOpen,
}: {
  funnels: Funnel[]
  goalName: (id: number) => string | undefined
  onOpen: (f: Funnel) => void
}) {
  const { site } = useSite()
  const body = useRunBody()
  const heads = useFunnelHeadlines(
    site.id,
    funnels.map((f) => f.id),
    body,
  )
  const rows: ListRow[] = funnels.map((f) => ({ f, h: heads.byId.get(f.id) }))
  const entered = (h?: FunnelHeadline) => h?.entered
  const completed = (h?: FunnelHeadline) => h?.completed
  const rate = (h?: FunnelHeadline) => (h?.entered ? h.conversion : undefined)
  const columns: DataTableColumn<ListRow>[] = [
    {
      id: 'name',
      header: t('Funnel'),
      kind: 'dimension',
      value: (x) => x.f.name,
      title: (x) => `${x.f.name}: ${stepsSummary(x.f.steps, goalName)}`,
      render: (x) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate font-medium">{x.f.name}</span>
          <span className="truncate text-callout text-fg-subtle">
            {middleTruncate(stepsSummary(x.f.steps, goalName), 80)}
          </span>
        </span>
      ),
    },
    {
      id: 'entered',
      header: t('Entered'),
      kind: 'metric',
      className: 'w-28',
      value: (x) => entered(x.h) ?? -1,
      render: (x) => (x.h ? formatCount(entered(x.h)) : <Skeleton className="ml-auto h-3 w-12" />),
    },
    {
      id: 'completed',
      header: t('Completed'),
      kind: 'metric',
      className: 'w-28 max-md:hidden',
      value: (x) => completed(x.h) ?? -1,
      render: (x) => (x.h ? formatCount(completed(x.h)) : MISSING),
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
        if (v === undefined) return x.h ? MISSING : <Skeleton className="ml-auto h-3 w-16" />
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
  const failed = heads.failed
  return (
    <DataTable
      caption={t('Funnels of {name}', { name: site.name })}
      rows={rows}
      rowId={(x) => String(x.f.id)}
      columns={columns}
      rowHeight="double"
      error={failed?.error?.message}
      onRetry={() => failed?.refetch()}
      onRowActivate={(x) => onOpen(x.f)}
      onRowDetail={(x) => onOpen(x.f)}
      rowActions={[{ label: t('Open funnel'), icon: ChevronRight, onSelect: (x) => onOpen(x.f) }]}
      listRow={{
        secondary: (x) => stepsSummary(x.f.steps, goalName),
        trailing: (x) => {
          const v = rate(x.h)
          return v === undefined ? null : formatPercent(v)
        },
      }}
      empty={<EmptyState title={t('No archived funnels')} />}
      footnote={t('Conversion = completed ÷ entered, for visits in the selected period.')}
    />
  )
}

/** One funnel: KPIs, step bars with drop-off exploration, breakdown and comparison. */
export function FunnelDetail({ funnelId }: { funnelId: number }) {
  const { site, search, comparison } = useSite()
  const funnels = useFunnels(site.id)
  const canEdit = useMayManage('funnels:write')
  const navigate = useNavigate()
  const goalName = useGoalName(site)
  const siteName = useSiteName(site)
  const url = useSearch({ strict: false }) as { breakdown?: string; view?: string }
  const breakdown = BREAKDOWNS.find((b) => b === url.breakdown)
  const view = url.view === 'table' ? 'table' : 'chart'
  const setUrl = (p: { breakdown?: string; view?: string }) =>
    navigate({
      to: '.',
      search: ((s: Record<string, unknown>) => ({ ...s, ...p })) as never,
      replace: true,
    })
  const [editing, setEditing] = useState(false)
  const [gap, setGap] = useState<number>()
  const funnel = funnels.data?.find((f) => f.id === funnelId)
  const body = useRunBody(breakdown ? { breakdown } : undefined, true)
  const run = useFunnelRun(site.id, funnel?.id, body)
  const comparability = useComparability()
  const check = comparability ? checkComparability(comparability) : undefined
  usePublishCompareNote(check && !check.ok ? check.message : undefined)
  // Bars grow in on the first result only (design-system §3.8), never on refetch or a Chart/Table switch.
  const animated = useRef(false)
  useEffect(() => {
    if (run.data) animated.current = true
  }, [run.data])
  if (funnels.isPending) return <Skeleton className="h-40 rounded-lg" />
  if (!funnel) {
    return (
      <>
        <SiteToolbar title={t('Funnel not found')} scope={false} share={false} />
        <EmptyState
          size="page"
          title={t('Funnel not found')}
          action={
            <Button asChild>
              <Link to="/sites/$siteId/funnels" params={{ siteId: String(site.id) }}>
                {t('All funnels')}
              </Link>
            </Button>
          }
        >
          {t('It was deleted or belongs to another website or app.')}
        </EmptyState>
      </>
    )
  }
  const r = run.data
  const unit = r?.unit ?? (funnel.mode === 'across_visits' ? 'visitors' : 'visits')
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const entered = r?.steps[0]?.count ?? 0
  const done = r?.steps[r.steps.length - 1]?.count ?? 0
  const prev = r?.previous
  const prevEntered = prev?.steps[0]?.count
  const prevDone = prev?.steps[prev.steps.length - 1]?.count
  const missingGoal =
    run.error instanceof ApiError &&
    run.error.status === 400 &&
    /unknown goal/.test(run.error.message)
  return (
    <>
      <SiteToolbar
        title={funnel.name}
        crumbs={[
          {
            label: t('Funnels'),
            link: {
              to: '/sites/$siteId/funnels',
              params: { siteId: String(site.id) },
              search: { ...search },
            },
          },
          { label: funnel.name },
        ]}
      />
      <SheetDock
        sheet={
          editing && (
            <FunnelSheet
              site={site}
              target={{ funnel }}
              onClose={() => setEditing(false)}
              onDeleted={() => {
                toast({ title: t('{name} deleted', { name: funnel.name }), tone: 'success' })
                navigate({
                  to: '/sites/$siteId/funnels',
                  params: { siteId: String(site.id) },
                  search: carry as never,
                })
              }}
              onSaved={(f) => {
                setEditing(false)
                toast({
                  title:
                    f.archived !== funnel.archived
                      ? f.archived
                        ? t('{name} archived', { name: f.name })
                        : t('{name} restored', { name: f.name })
                      : t('Changes saved'),
                  tone: 'success',
                })
              }}
            />
          )
        }
      >
        <Stack>
          <p className="-mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-callout text-fg-muted">
            <span className="min-w-0 truncate" title={stepsSummary(funnel.steps, goalName)}>
              {stepsSummary(funnel.steps, goalName)}
            </span>
            <span>{optionsSummary(funnel)}</span>
            {funnel.archived && <Badge>{t('Archived')}</Badge>}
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
          {missingGoal && (
            <Banner
              tone="danger"
              action={
                canEdit && <Button onClick={() => setEditing(true)}>{t('Edit funnel')}</Button>
              }
            >
              {t('A step uses a goal that no longer exists.')}
            </Banner>
          )}
          {r && entered > 0 && entered < 30 && (
            <Banner>
              {t('Only {entered} entered, too few {unit} for stable rates.', {
                entered: formatCount(entered),
                unit: unitWord(unit),
              })}
            </Banner>
          )}
          <dl className="grid grid-cols-3 overflow-hidden rounded-lg border bg-card divide-x">
            <Stat
              label={t('Entered')}
              value={r ? formatCount(entered) : undefined}
              note={
                r?.total
                  ? t('{share} of {label}', {
                      share: formatPercent(entered / r.total),
                      label: unitWord(unit),
                    })
                  : undefined
              }
              delta={
                prevEntered !== undefined
                  ? computeDelta({
                      current: entered,
                      previous: prevEntered,
                      unit: 'count',
                      comparability,
                    })
                  : undefined
              }
              previous={formatCount(prevEntered)}
              comparisonLabel={comparisonLabel}
            />
            <Stat
              label={t('Completed')}
              value={r ? formatCount(done) : undefined}
              note={
                r?.median_seconds_to_complete != null
                  ? t('median {median_seconds_to_complete} to complete', {
                      median_seconds_to_complete: formatDuration(r.median_seconds_to_complete),
                    })
                  : undefined
              }
              delta={
                prevDone !== undefined
                  ? computeDelta({
                      current: done,
                      previous: prevDone,
                      unit: 'count',
                      comparability,
                    })
                  : undefined
              }
              previous={formatCount(prevDone)}
              comparisonLabel={comparisonLabel}
            />
            <Stat
              label={t('Conversion')}
              value={r ? formatPercent(entered ? done / entered : 0) : undefined}
              delta={
                prevEntered
                  ? computeDelta({
                      current: entered ? done / entered : 0,
                      previous: (prevDone ?? 0) / prevEntered,
                      unit: 'percent',
                      comparability,
                    })
                  : undefined
              }
              previous={prevEntered ? formatPercent((prevDone ?? 0) / prevEntered) : undefined}
              comparisonLabel={comparisonLabel}
            />
          </dl>
          <Card>
            <CardHeader className="flex-wrap gap-2">
              <CardTitle>{t('Steps')}</CardTitle>
              <span className="flex flex-wrap items-center gap-2">
                <Select
                  aria-label={t('Breakdown')}
                  className="w-44"
                  value={breakdown ?? 'none'}
                  onValueChange={(v) => setUrl({ breakdown: v === 'none' ? undefined : v })}
                  options={[
                    { value: 'none', label: t('No breakdown') },
                    ...BREAKDOWNS.map((b) => ({
                      value: b,
                      label: t('By {dimensionName}', { dimensionName: lower(dimensionName(b)) }),
                    })),
                  ]}
                />
                <SegmentedControl
                  label={t('View')}
                  value={view}
                  onValueChange={(v) => setUrl({ view: v === 'table' ? 'table' : undefined })}
                  options={[
                    { value: 'chart', label: t('Chart') },
                    { value: 'table', label: t('Table') },
                  ]}
                />
              </span>
            </CardHeader>
            <div
              aria-busy={run.isFetching || undefined}
              className={view === 'chart' ? 'px-(--card-p) pt-3 pb-(--card-p)' : 'pt-3'}
            >
              {run.isPending && body ? (
                <div className="flex flex-col gap-3">
                  {funnel.steps.map((s) => (
                    <Skeleton key={`${s.type}${s.value}`} className="h-9 rounded-md" />
                  ))}
                </div>
              ) : run.isError && !missingGoal ? (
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
              ) : !r ? null : r.total === 0 ? (
                <NoDataEmpty />
              ) : entered === 0 ? (
                <EmptyState title={t('Nobody reached step 1 in this period')} className="px-0">
                  {stepRule(funnel.steps[0] as Funnel['steps'][number], goalName, siteName)}
                </EmptyState>
              ) : (
                <div className="refetching" aria-busy={run.isFetching || undefined}>
                  {view === 'chart' ? (
                    <FunnelBars
                      result={r}
                      previous={prev}
                      animate={!animated.current}
                      unit={unit}
                      goalName={goalName}
                      siteName={siteName}
                      comparisonLabel={comparisonLabel}
                      comparability={comparability}
                      open={gap}
                      onToggle={(i) => setGap((g) => (g === i ? undefined : i))}
                      dropOff={(i) => (
                        <DropOff
                          step={funnel.steps[i] as Funnel['steps'][number]}
                          goalName={goalName}
                        />
                      )}
                    />
                  ) : (
                    <StepsTable
                      result={r}
                      unit={unit}
                      goalName={goalName}
                      comparable={Boolean(check?.ok)}
                    />
                  )}
                </div>
              )}
            </div>
          </Card>
          {breakdown && r?.breakdown && (
            <BreakdownTable result={r} dimension={breakdown} funnel={funnel} goalName={goalName} />
          )}
        </Stack>
      </SheetDock>
    </>
  )
}

export function Stat({
  label,
  value,
  note,
  delta,
  previous,
  comparisonLabel,
}: {
  label: string
  value?: string
  note?: string
  delta?: ReturnType<typeof computeDelta>
  previous?: string
  comparisonLabel: string
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1 p-3 md:p-4">
      <dt className="text-callout text-fg-muted">{label}</dt>
      <dd className="flex flex-wrap items-baseline gap-x-2">
        {value === undefined ? (
          <Skeleton className="h-7 w-16" />
        ) : (
          <span className="text-title2 text-fg tabular-nums">{value}</span>
        )}
        {delta && value !== undefined && (
          <Delta delta={delta} comparisonLabel={comparisonLabel} previousText={previous} />
        )}
      </dd>
      {note && <dd className="text-caption text-fg-subtle">{note}</dd>}
    </div>
  )
}

/** The table alternative of the step bars (§3.2). */
function StepsTable({
  result,
  unit,
  goalName,
  comparable,
}: {
  result: FunnelResult
  unit: string
  goalName: (id: number) => string | undefined
  /** §3: the Previous column hides when the comparison fails the trust rules. */
  comparable: boolean
}) {
  const siteName = useSiteName(useSite().site)
  type R = FunnelResult['steps'][number] & { i: number }
  const rows: R[] = result.steps.map((s, i) => ({ ...s, i }))
  const prev = comparable ? result.previous?.steps : undefined
  const columns: DataTableColumn<R>[] = [
    {
      id: 'step',
      header: t('Step'),
      kind: 'dimension',
      value: (s) => s.i,
      title: (s) => stepRule(s, goalName, siteName),
      render: (s) => `${s.i + 1}. ${stepName(s, goalName)}`,
    },
    {
      id: 'count',
      header: unit === 'visitors' ? t('Visitors') : t('Visits'),
      kind: 'metric',
      emphasis: true,
      value: (s) => s.count,
      render: (s) => formatCount(s.count),
    },
    {
      id: 'from_previous',
      header: t('From previous'),
      kind: 'metric',
      value: (s) => s.from_previous,
      render: (s) => formatPercent(s.from_previous),
    },
    {
      id: 'from_first',
      header: t('From first'),
      kind: 'metric',
      value: (s) => s.from_first,
      render: (s) => formatPercent(s.from_first),
    },
    {
      id: 'median',
      header: t('Median to next'),
      kind: 'metric',
      className: 'max-lg:hidden',
      value: (s) => s.median_seconds_to_next ?? -1,
      render: (s) => formatDuration(s.median_seconds_to_next),
    },
    {
      id: 'drop_off',
      header: t('Dropped off'),
      kind: 'metric',
      className: 'max-md:hidden',
      value: (s) => s.drop_off,
      render: (s) => formatCount(s.drop_off),
    },
    ...(prev
      ? [
          {
            id: 'previous',
            header: t('Previous'),
            kind: 'metric' as const,
            className: 'max-md:hidden',
            value: (s: R) => prev[s.i]?.count ?? 0,
            render: (s: R) => formatCount(prev[s.i]?.count),
          },
        ]
      : []),
  ]
  return (
    <DataTable
      caption={t('Funnel steps')}
      rows={rows}
      rowId={(s) => String(s.i)}
      columns={columns}
      footnote={t(
        'Step 1 “From previous” is entered / all {unit} ({total}); its drop-off counts those who never entered.',
        { unit: unitWord(unit), total: result.total },
      )}
    />
  )
}

/** Where people went after a step (§3.2 drop-off panel): Transitions for page steps, links otherwise. */
function DropOff({
  step,
  goalName,
}: {
  step: Funnel['steps'][number]
  goalName: (id: number) => string | undefined
}) {
  const { site, base, period, search } = useSite()
  const siteName = useSiteName(site)
  const page = step.type === 'path_equals' ? step.value : undefined
  const q = useQuery({
    queryKey: ['transitions', site.id, page, period, base.filters, 5],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/transitions', {
          params: { path: { id: site.id } },
          body: {
            page: page as string,
            ...period,
            timezone: base.timezone,
            ...(base.filters?.length ? { filters: base.filters } : {}),
            limit: 5,
          },
        }),
      ),
    enabled: page !== undefined,
    staleTime: 60_000,
  })
  const linkClass = 'link hit-area inline-flex items-center gap-1 text-callout text-fg'
  const links = (
    <span className="flex flex-wrap gap-x-4 gap-y-1">
      {page && (
        <Link
          to="/sites/$siteId/transitions"
          params={{ siteId: String(site.id) }}
          search={{ ...carry({ ...search }), page } as never}
          className={linkClass}
        >
          {t('Open Transitions for {middleTruncate}', { middleTruncate: middleTruncate(page, 40) })}
          <ChevronRight aria-hidden="true" className="size-3.5" />
        </Link>
      )}
      <Link
        to="/sites/$siteId/$area"
        params={{ siteId: String(site.id), area: 'pages' }}
        search={{ ...carry({ ...search }), tab: 'exit_page' } as never}
        className={linkClass}
      >
        {t('Exit pages')}
        <ChevronRight aria-hidden="true" className="size-3.5" />
      </Link>
    </span>
  )
  if (!page) {
    return (
      <div className="flex flex-col gap-2 rounded-md bg-subtle p-3">
        <p className="text-callout text-fg-muted">
          {t("{stepRule} is not a single page, so next pages can't be listed here.", {
            stepRule: stepRule(step, goalName, siteName),
          })}
        </p>
        {links}
      </div>
    )
  }
  const next = q.data?.next ?? []
  const pages = next.find((g) => g.kind === 'page')?.items ?? []
  const exits = next.find((g) => g.kind === 'exit')
  return (
    <div className="flex flex-col gap-2 rounded-md bg-subtle p-3">
      <p className="text-callout text-fg-muted">
        {t('After {page}, all visits that saw it went to:', { page })}
      </p>
      {q.isPending ? (
        <Skeleton className="h-16 rounded-md" />
      ) : q.isError ? (
        <p className="text-callout text-danger">{q.error.message}</p>
      ) : (
        <ul className="flex flex-col gap-1 text-callout">
          {exits && (
            <li className="flex justify-between gap-3">
              <span className="text-fg">{t('Exited')}</span>
              <span className="text-fg-muted tabular-nums">{formatPercent(exits.share)}</span>
            </li>
          )}
          {pages.map((p) => (
            <li key={p.value} className="flex justify-between gap-3">
              <span className="min-w-0 truncate font-mono text-fg" title={p.value}>
                {p.value}
              </span>
              <span className="text-fg-muted tabular-nums">{formatPercent(p.share)}</span>
            </li>
          ))}
        </ul>
      )}
      {links}
    </div>
  )
}

function BreakdownTable({
  result,
  dimension,
  funnel,
  goalName,
}: {
  result: FunnelResult
  dimension: string
  funnel: Funnel
  goalName: (id: number) => string | undefined
}) {
  type R = NonNullable<FunnelResult['breakdown']>[number]
  const n = funnel.steps.length
  const last = (x: R) => x.counts[n - 1] ?? 0
  const rate = (x: R) => (x.counts[0] ? last(x) / x.counts[0] : 0)
  const columns: DataTableColumn<R>[] = [
    {
      id: 'value',
      header: dimensionName(dimension),
      kind: 'dimension',
      value: (x) => x.value,
      muted: (x) => !x.value,
      render: (x) => dimensionValueLabel(dimension, x.value),
    },
    {
      id: 'entered',
      header: t('Entered'),
      kind: 'metric',
      value: (x) => x.counts[0] ?? 0,
      render: (x) => formatCount(x.counts[0]),
    },
    ...funnel.steps.slice(1).map((s, j) => ({
      id: `s${j + 1}`,
      header: `${j + 2}. ${middleTruncate(stepName(s, goalName), 18)}`,
      kind: 'metric' as const,
      className: j === n - 2 ? 'max-md:hidden' : 'max-lg:hidden',
      value: (x: R) => x.counts[j + 1] ?? 0,
      render: (x: R) => formatPercent(x.counts[0] ? (x.counts[j + 1] ?? 0) / x.counts[0] : 0),
    })),
    {
      id: 'conversion',
      header: t('Conversion'),
      kind: 'metric',
      emphasis: true,
      value: rate,
      render: (x) => formatPercent(rate(x)),
    },
  ]
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          {t('By {dimensionName}', { dimensionName: lower(dimensionName(dimension)) })}
        </CardTitle>
      </CardHeader>
      <div className="pt-3">
        <DataTable
          caption={t('Funnel by {dimensionName}', {
            dimensionName: lower(dimensionName(dimension)),
          })}
          rows={result.breakdown ?? []}
          rowId={(x) => x.value}
          columns={columns}
          footnote={t(
            'Top 10 values by entered. Step columns: share of entered that reached the step.',
          )}
        />
      </div>
    </Card>
  )
}
