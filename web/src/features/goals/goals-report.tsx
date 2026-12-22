import { useQueries } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { ChevronRight, Pencil, Plus } from 'lucide-react'
import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { SheetDock } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { useMayManage } from '@/features/sites/site-general-pane'
import { api, type Query, toRecords, unwrap, useStats } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { dimensionName } from '@/lib/areas'
import { formatCount, formatPercent, formatMoney as money } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { dimensionColumns, NoDataEmpty } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import { useRowGestures } from '../report/row-actions'
import {
  AttributedBreakdown,
  AttributionBar,
  type AttributionSettings,
  acrossVisits,
  DEFAULT_HALF_LIFE,
  DEFAULT_MODEL,
  useAttribution,
} from './attribution'
import { type Goal, goalMetric, matchSummary, useGoals } from './goals-api'
import { GoalEditorSheet } from './goals-pane'

/** Revenue in the site currency ("€1,234.50"); "–" when the goal has no value. */
export function formatMoney(v: number | undefined, currency: string): string {
  return money(v, currency)
}

const editLink = 'link hit-area inline-flex items-center gap-1 text-body text-fg'

/**
 * The Goals area (Conversions group): KPI strip + chart of all goals, then one row per goal. D9:
 * "New goal" in the head row opens the goal sheet in place (no detour through Settings).
 */
export function GoalsReport() {
  const { site } = useSite()
  const goals = useGoals(site.id)
  const canEdit = useMayManage('goals:write')
  const [creating, setCreating] = useState(false)
  const active = (goals.data ?? []).filter((g) => !g.archived)
  const empty = goals.isSuccess && active.length === 0
  return (
    <>
      <SiteToolbar
        title={t('Goals')}
        // §2.3: no scope controls and no Share while there is nothing to report.
        scope={!empty}
        share={!empty}
        actions={
          canEdit && (
            <Button variant="primary" aria-haspopup="dialog" onClick={() => setCreating(true)}>
              <Plus aria-hidden="true" />
              {t('New goal')}
            </Button>
          )
        }
      />
      {/* M2: the goal sheet docks next to the report from 64rem, as New alert does. */}
      <SheetDock sheet={<GoalEditorSheet site={site} open={creating} onOpenChange={setCreating} />}>
        {goals.isPending ? (
          <Skeleton className="h-40 rounded-lg" />
        ) : goals.isError ? (
          <Card>
            <EmptyState
              error
              title={t("Goals couldn't load")}
              onRetry={() => goals.refetch()}
              details={goals.error.message}
            />
          </Card>
        ) : empty ? (
          <EmptyState size="page" title={t('No goals yet')}>
            {t(
              'A goal counts visits that reach a page or send an event. It covers your whole history right away.',
            )}
            {!canEdit && t(' Ask someone who can edit goals to add one.')}
          </EmptyState>
        ) : (
          <Stack>
            <MetricsPanel kpis={['conversions', 'conversion_rate', 'visits']} />
            <GoalsTable goals={active} />
          </Stack>
        )}
      </SheetDock>
    </>
  )
}

type GoalRow = { goal: Goal; conversions?: number; rate?: number; revenue?: number }

// 3 metrics per goal; the query API takes at most 20 metrics.
const PER_QUERY = 6

function GoalsTable({ goals }: { goals: Goal[] }) {
  const { site, base, period } = useSite()
  const navigate = useNavigate()
  const chunks: Goal[][] = []
  for (let i = 0; i < goals.length; i += PER_QUERY) chunks.push(goals.slice(i, i + PER_QUERY))
  const results = useQueries({
    queries: chunks.map((chunk) => {
      const body: Query = {
        ...base,
        ...period,
        metrics: chunk.flatMap((g) => [
          goalMetric(g.id, 'conversions'),
          goalMetric(g.id, 'conversion_rate'),
          goalMetric(g.id, 'revenue'),
        ]),
      }
      return {
        queryKey: keys.query(body),
        queryFn: () => unwrap(api.POST('/api/v1/query', { body })),
      }
    }),
  })
  const values: Record<string, unknown> = Object.assign(
    {},
    ...results.map((r) => (r.data ? toRecords(r.data)[0] : {})),
  )
  const num = (k: string) => (k in values ? Number(values[k] ?? 0) : undefined)
  const rows: GoalRow[] = goals.map((goal) => ({
    goal,
    conversions: num(goalMetric(goal.id, 'conversions')),
    rate: num(goalMetric(goal.id, 'conversion_rate')),
    revenue: goal.value ? num(goalMetric(goal.id, 'revenue')) : undefined,
  }))
  const hasRevenue = goals.some((g) => g.value)
  const columns: DataTableColumn<GoalRow>[] = [
    {
      id: 'name',
      header: t('Goal'),
      kind: 'dimension',
      value: (r) => r.goal.name,
      render: (r) => (
        <span className="flex min-w-0 items-baseline gap-2">
          <span className="truncate">{r.goal.name}</span>
          <span className="truncate text-callout text-fg-subtle max-md:hidden">
            {matchSummary(r.goal)}
          </span>
        </span>
      ),
      title: (r) => `${r.goal.name}: ${matchSummary(r.goal)}`,
    },
    {
      id: 'conversions',
      header: t('Conversions'),
      kind: 'metric',
      value: (r) => r.conversions ?? 0,
      render: (r) => formatCount(r.conversions),
    },
    {
      id: 'rate',
      // m6: fits the 96 px metric column on one line (§5.13.5), as on the goal page.
      header: t('Rate'),
      kind: 'metric',
      value: (r) => r.rate ?? 0,
      render: (r) => formatPercent(r.rate === undefined ? undefined : r.rate / 100),
      className: 'max-md:hidden',
    },
    ...(hasRevenue
      ? [
          {
            id: 'revenue',
            header: `Revenue (${site.currency})`,
            kind: 'metric' as const,
            value: (r: GoalRow) => r.revenue ?? -1,
            render: (r: GoalRow) => formatMoney(r.revenue, site.currency),
            className: 'max-md:hidden',
          },
        ]
      : []),
  ]
  const open = (r: GoalRow) =>
    navigate({
      to: '/sites/$siteId/goals/$goalId',
      params: { siteId: String(site.id), goalId: String(r.goal.id) },
      search: (s: Record<string, unknown>) => ({
        ...s,
        tab: undefined,
        sort: undefined,
        metric: undefined,
      }),
    } as never)
  const failed = results.find((r) => r.isError)
  return (
    // No card title: it would repeat the h1 (§2.5). clip keeps the sticky header in place.
    <Card className="overflow-clip">
      <div>
        <DataTable
          caption={t('Goals: conversions per goal')}
          rows={rows}
          rowId={(r) => String(r.goal.id)}
          columns={columns}
          loading={results.some((r) => r.isPending)}
          loadingRows={Math.min(goals.length, 10)}
          error={failed?.error?.message}
          onRetry={() => failed?.refetch()}
          onRowActivate={open}
          onRowDetail={open}
          rowActions={[{ label: t('Open goal'), icon: ChevronRight, onSelect: open }]}
          footnote={t(
            'A visit can reach several goals, so rows can add up to more than all conversions.',
          )}
        />
      </div>
    </Card>
  )
}

/** One goal: what converts, KPI strip + trend, and where conversions come from. */
export function GoalDetail({
  goalId,
  attribution = {
    settings: { model: DEFAULT_MODEL, lookback: 30, halfLife: DEFAULT_HALF_LIFE },
    onChange: () => {},
  },
}: {
  goalId: number
  /** The attribution model, lookback and half-life of the breakdowns (URL state of the route). */
  attribution?: AttributionState
}) {
  const { site, search } = useSite()
  const goals = useGoals(site.id)
  const canEdit = useMayManage('goals:write')
  const navigate = useNavigate()
  const [editing, setEditing] = useState(false)
  const goal = goals.data?.find((g) => g.id === goalId)
  if (goals.isPending) return <Skeleton className="h-40 rounded-lg" />
  if (!goal) {
    return (
      <>
        <SiteToolbar title={t('Goal not found')} scope={false} share={false} />
        <EmptyState
          size="page"
          title={t('Goal not found')}
          action={
            <Button asChild>
              <Link to="/sites/$siteId/goals" params={{ siteId: String(site.id) }}>
                {t('All goals')}
              </Link>
            </Button>
          }
        >
          {t('It was deleted or belongs to another website or app.')}
        </EmptyState>
      </>
    )
  }
  const metrics = [
    goalMetric(goal.id, 'conversions'),
    goalMetric(goal.id, 'conversion_rate'),
    ...(goal.value ? [goalMetric(goal.id, 'revenue')] : []),
  ]
  return (
    <>
      <SiteToolbar
        title={goal.name}
        crumbs={[
          {
            label: t('Goals'),
            link: {
              to: '/sites/$siteId/goals',
              params: { siteId: String(site.id) },
              search: { ...search, metric: undefined },
            },
          },
          { label: goal.name },
        ]}
      />
      <SheetDock
        sheet={
          <GoalEditorSheet
            site={site}
            goal={goal}
            open={editing}
            onOpenChange={setEditing}
            onDeleted={() =>
              navigate({
                to: '/sites/$siteId/goals',
                params: { siteId: String(site.id) },
                search: { ...search, metric: undefined } as never,
              })
            }
          />
        }
      >
        <Stack>
          <p className="-mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-callout text-fg-muted">
            <span>{matchSummary(goal)}</span>
            {goal.value ? (
              <span>
                {t('{value} per conversion', { value: formatMoney(goal.value, site.currency) })}
              </span>
            ) : null}
            {goal.archived && <Badge>{t('Archived')}</Badge>}
            {canEdit && (
              // D9: edited in place, like "New goal".
              <button
                type="button"
                aria-haspopup="dialog"
                onClick={() => setEditing(true)}
                className={editLink}
              >
                <Pencil aria-hidden="true" className="size-3.5" />
                {t('Edit goal')}
              </button>
            )}
          </p>
          <MetricsPanel kpis={[metrics[0] as string, metrics[1] as string, 'visits']} />
          <GoalSources goal={goal} metrics={metrics} attribution={attribution} />
        </Stack>
      </SheetDock>
    </>
  )
}

export interface AttributionState {
  settings: AttributionSettings
  onChange: (settings: AttributionSettings) => void
}

/**
 * Where conversions come from: the attribution bar, then Channels and Entry pages credited by the model, or
 * counted on the converting visit (model "visit", or while filters select single visits).
 */
function GoalSources({
  goal,
  metrics,
  attribution: { settings, onChange },
}: {
  goal: Goal
  metrics: string[]
  attribution: AttributionState
}) {
  const { site, base } = useSite()
  const filtered = Boolean(base.filters?.length)
  const across = !filtered && acrossVisits(settings.model)
  // Same query as the Channels card: shared through the query cache.
  const summary = useAttribution(goal.id, 'channel', settings, across)
  const titles = { channel: t('Channels'), entry_page: t('Entry pages') }
  return (
    <>
      <AttributionBar
        settings={settings}
        onChange={onChange}
        filtered={filtered}
        identified={summary.data?.identified}
        conversions={summary.data?.conversions}
      />
      <CardGrid layout="6-6">
        {(['channel', 'entry_page'] as const).map((d) =>
          across ? (
            <AttributedBreakdown
              key={d}
              goalId={goal.id}
              dimension={d}
              settings={settings}
              title={titles[d]}
              currency={site.currency}
              hasValue={Boolean(goal.value)}
            />
          ) : (
            <GoalBreakdown key={d} dimension={d} metrics={metrics} currency={site.currency} />
          ),
        )}
      </CardGrid>
    </>
  )
}

type Row = Record<string, unknown>

/** Top 10 values of a visit-level dimension by the goal's conversions. */
function GoalBreakdown({
  dimension,
  metrics,
  currency,
}: {
  dimension: string
  metrics: string[]
  currency: string
}) {
  const { base, period } = useSite()
  const [conversions, rate, revenue] = metrics as [string, string, string | undefined]
  const q = useStats({
    ...base,
    ...period,
    metrics,
    dimensions: [dimension],
    sort: [{ field: conversions, desc: true }],
    limit: 10,
  })
  const gestures = useRowGestures(dimension)
  const rows = q.data ? toRecords(q.data) : []
  const title = dimension === 'channel' ? t('Channels') : t('Entry pages')
  const columns: DataTableColumn<Row>[] = [
    ...dimensionColumns(dimension, []),
    {
      id: conversions,
      header: t('Conversions'),
      kind: 'metric',
      value: (r) => Number(r[conversions] ?? 0),
      render: (r) => formatCount(Number(r[conversions] ?? 0)),
    },
    {
      id: rate,
      header: t('Rate'),
      kind: 'metric',
      value: (r) => Number(r[rate] ?? 0),
      render: (r) => formatPercent(Number(r[rate] ?? 0) / 100),
    },
    ...(revenue
      ? [
          {
            id: revenue,
            header: t('Revenue'),
            kind: 'metric' as const,
            value: (r: Row) => Number(r[revenue] ?? 0),
            render: (r: Row) => formatMoney(Number(r[revenue] ?? 0), currency),
            className: 'max-xl:hidden',
          },
        ]
      : []),
  ]
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <div className="pt-3">
        <DataTable
          caption={t('Conversions by {dimensionName}', {
            dimensionName: lower(dimensionName(dimension)),
          })}
          rows={rows}
          rowId={(r) => String(r[dimension] ?? '')}
          columns={columns}
          loading={q.isPending}
          error={q.isError ? q.error.message : undefined}
          onRetry={() => q.refetch()}
          rowActions={gestures.actions}
          onRowActivate={gestures.onRowActivate}
          onRowDetail={gestures.onRowDetail}
          empty={<NoDataEmpty />}
        />
      </div>
    </Card>
  )
}
