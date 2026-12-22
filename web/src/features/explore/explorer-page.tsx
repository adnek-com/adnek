import { X } from 'lucide-react'
import { useMemo, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { Combobox } from '@/components/ui/combobox'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import { Delta } from '@/components/ui/delta'
import { Dialog } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { errorText, useCan } from '@/features/iam/api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { useComparability } from '@/features/report/use-comparability'
import { toRecords, useCatalog, useStats } from '@/lib/api/client'
import { tokensFor } from '@/lib/chart-theme'
import { checkComparability, computeDelta, includesToday } from '@/lib/compare'
import { formatDay, formatDayRange, formatMetric, MISSING } from '@/lib/format'
import { joinAnd, lower, t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { toFraction, useCalculatedMetrics, useMetricInfo } from '@/lib/metrics'
import { useIsDark } from '@/lib/theme'
import { cn } from '@/lib/utils'
import { fileStem } from '../export/export'
import { usePropKeys } from '../tracking/tracking-api'
import { CalcMetricsDialog } from './calc-metrics'
import {
  type CustomReport,
  definitionQuery,
  type ReportDefinition,
  useCustomReports,
} from './explore-api'
import { Heatmap } from './heatmap'
import { useDimensions, valueLabel } from './labels'
import { ReportActions } from './report-actions'

/** URL state of the Explorer; defaults are omitted. */
export interface ExploreSearch {
  report?: number
  m?: string
  d?: string
  i?: string
  chart?: string
  n?: number
}

export function validateExploreSearch(s: Record<string, unknown>): ExploreSearch {
  const str = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined)
  const num = (v: unknown) => {
    const n = Number(v)
    return Number.isInteger(n) && n > 0 ? n : undefined
  }
  const out: ExploreSearch = {}
  const report = num(s.report)
  if (report) out.report = report
  const m = str(s.m)
  if (m) out.m = m
  const d = str(s.d)
  if (d) out.d = d
  if (['day', 'week', 'month'].includes(String(s.i))) out.i = String(s.i)
  if (['bar', 'line', 'heatmap', 'table'].includes(String(s.chart))) out.chart = String(s.chart)
  const n = num(s.n)
  if (n) out.n = n
  return out
}

const DEFAULT: ReportDefinition = { metrics: ['visitors'], dimensions: ['channel'] }
const split = (v: string | undefined) => (v ? v.split(',').filter(Boolean) : undefined)
const LIMITS = [10, 25, 50, 100, 500, 1000]
type Row = Record<string, unknown>
/** One empty list for every render, so the chart memo does not see a new `prevRows` each time. */
const NO_ROWS: Row[] = []
const keyOf = (r: Row, dims: string[]) => dims.map((d) => String(r[d] ?? '')).join('\u0001')

/** The definition the URL describes ("-" = no dimension). */
export function definitionOf(s: ExploreSearch): ReportDefinition {
  return {
    metrics: split(s.m) ?? DEFAULT.metrics,
    dimensions: s.d === '-' ? [] : (split(s.d) ?? DEFAULT.dimensions),
    ...(s.i ? { interval: s.i as ReportDefinition['interval'] } : {}),
    ...(s.chart ? { chart: s.chart as ReportDefinition['chart'] } : {}),
    ...(s.n ? { limit: s.n } : {}),
  }
}

/** The URL state of a definition (inverse of definitionOf). */
function searchOf(d: ReportDefinition): Partial<ExploreSearch> {
  return {
    m: d.metrics.join(','),
    d: d.dimensions?.length ? d.dimensions.join(',') : '-',
    i: d.interval || undefined,
    chart: d.chart && d.chart !== 'auto' ? d.chart : undefined,
    n: d.limit && d.limit !== 50 ? d.limit : undefined,
  }
}

/**
 * The chart `auto` resolves to. Bars and lines plot one row per value, so they take one dimension at
 * most: with a second one they would have to add its rows up, which overcounts visitors (one visitor
 * in two countries) and makes no sense for rates. Two dimensions show as a heatmap or the table.
 */
export function chartOf(d: ReportDefinition, bucketed: (id: string) => boolean): string {
  if (d.chart && d.chart !== 'auto') return d.chart
  const dims = d.dimensions ?? []
  if (d.interval) return dims.length <= 1 ? 'line' : 'table'
  if (dims.length === 2 && dims.every(bucketed)) return 'heatmap'
  if (dims.length === 1) return 'bar'
  return 'table'
}

export function ExplorerPage({
  search,
  setExplore,
}: {
  search: ExploreSearch
  setExplore: (patch: Partial<ExploreSearch>) => void
}) {
  const ctx = useSite()
  const { site, base, period, comparison } = ctx
  const info = useMetricInfo(site.org_id)
  const catalog = useCatalog()
  const calcs = useCalculatedMetrics(site.org_id).data ?? []
  const propKeys = usePropKeys(site.id).data ?? []
  const canEditCalcs = useCan('goals:write')
  const [calcOpen, setCalcOpen] = useState(false)
  const dims = useDimensions()
  const reports = useCustomReports(site.id)
  const report = reports.data?.find((r) => r.id === search.report)
  const def = definitionOf(search)
  const dimIds = def.dimensions ?? []
  const chart = chartOf(def, (id) => Boolean(dims.get(id)?.values?.length))
  // A heatmap needs every cell (7 × 24 = 168 for weekday × hour), not the top rows.
  const limit = chart === 'heatmap' ? 1000 : def.limit || 50
  // The server's order (sort field, date ascending) until a header is clicked.
  const [sort, setSort] = useState<SortState>({ id: '', desc: false })

  const q = useStats(definitionQuery({ ...def, limit }, base, period))
  const comparability = useComparability()
  const comparable = comparability && checkComparability(comparability).ok ? comparison : undefined
  const qPrev = useStats(
    comparable ? definitionQuery({ ...def, limit }, base, comparable) : undefined,
  )
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const siteNames = useMemo(
    () => new Map(ctx.sites.map((s) => [String(s.id), s.name] as const)),
    [ctx.sites],
  )

  // Stable per result, so the chart redraws only when the data changes.
  const rows = useMemo(() => (q.data ? toRecords(q.data) : []), [q.data])
  const prevRows = useMemo(() => (qPrev.data ? toRecords(qPrev.data) : []), [qPrev.data])
  const prevByKey = new Map(prevRows.map((r) => [keyOf(r, dimIds), r]))

  // Built-in metrics, then numeric reads of the custom properties seen lately (U-03): what a formula can use.
  const baseOptions = [
    ...(catalog.data?.metrics ?? []).map((m) => ({
      value: m.id,
      label: m.name,
      hint: m.description,
    })),
    ...propKeys.flatMap((k) =>
      (['sum', 'avg'] as const).map((agg) => ({
        value: `${agg}:props.${k}`,
        label: info(`${agg}:props.${k}`).label,
        hint: t('Reads the property as a number.'),
        group: t('Custom properties'),
      })),
    ),
  ]
  const metricOptions = [
    ...baseOptions,
    ...calcs.map((c) => ({
      value: c.metric,
      label: c.name,
      hint: t('Calculated metric'),
      group: t('Calculated metrics'),
    })),
  ]
  const catalogDims = (catalog.data?.dimensions ?? []).filter((d) => !d.id.includes('<'))
  const dimOptions = [
    ...catalogDims.map((d) => ({ value: d.id, label: d.name, hint: d.description })),
    ...propKeys
      .filter((k) => !catalogDims.some((d) => d.id === `props.${k}`))
      .map((k) => ({
        value: `props.${k}`,
        label: k,
        hint: t('Custom property'),
        group: t('Custom properties'),
      })),
  ]

  const set = (patch: Partial<ReportDefinition>) => setExplore(searchOf({ ...def, ...patch }))

  function open(r: CustomReport) {
    setExplore({ report: r.id, ...searchOf(r.definition) })
    // The saved filter and pinned period become the page's (still editable in the bar).
    ctx.setSearch({
      f: r.definition.filter || undefined,
      ...(r.definition.period
        ? { range: r.definition.period, from: undefined, to: undefined }
        : {}),
    })
  }

  const fmt = (m: string, v: unknown) => {
    const mi = info(m)
    return formatMetric(toFraction(mi.unit, v), mi.unit, 'table', undefined, site.currency)
  }
  const columns: DataTableColumn<Row>[] = [
    ...(def.interval
      ? [
          {
            id: 'date',
            header: t('Date'),
            kind: 'dimension' as const,
            value: (r: Row) => String(r.date ?? ''),
            render: (r: Row) => formatDay(String(r.date ?? ''), 'tooltip'),
          },
        ]
      : []),
    ...dimIds.map<DataTableColumn<Row>>((d) => ({
      id: d,
      header: dims.get(d)?.name ?? d,
      kind: 'dimension',
      value: (r) => valueLabel(d, r[d], siteNames),
      muted: (r) => !r[d],
    })),
    ...def.metrics.flatMap<DataTableColumn<Row>>((m) => {
      const cur: DataTableColumn<Row> = {
        id: m,
        header: info(m).label,
        kind: 'metric',
        value: (r) => Number(r[m] ?? 0),
        render: (r) => fmt(m, r[m]),
      }
      if (!qPrev.data || def.interval) return [cur]
      const change = (r: Row) => {
        const { unit, good } = info(m)
        const p = prevByKey.get(keyOf(r, dimIds))?.[m]
        return computeDelta({
          current: toFraction(unit, Number(r[m] ?? 0)),
          previous: p === undefined ? undefined : toFraction(unit, Number(p)),
          unit,
          goodDirection: good,
          comparability,
          inProgress: includesToday(period.to, ctx.today),
        })
      }
      return [
        cur,
        {
          id: `${m}:change`,
          header: t('Change'),
          kind: 'metric',
          value: (r) => {
            const d = change(r)
            return d.kind === 'change' ? d.value : Number.NEGATIVE_INFINITY
          },
          render: (r) => <Delta delta={change(r)} comparisonLabel={comparisonLabel} />,
        },
      ]
    }),
  ]

  const first = def.metrics[0] as string
  const totals = q.data?.totals
  const title = `${def.metrics.map((m) => info(m).label).join(', ')}${
    dimIds.length
      ? ` ${t('by {dimensions}', { dimensions: joinAnd(dimIds.map((d) => dims.get(d)?.name ?? d)) })}`
      : ''
  }`
  const chartOptions = [
    { value: 'bar', label: t('Bars'), ok: !def.interval && dimIds.length === 1 },
    { value: 'line', label: t('Line'), ok: Boolean(def.interval) && dimIds.length <= 1 },
    { value: 'heatmap', label: t('Heatmap'), ok: !def.interval && dimIds.length === 2 },
    { value: 'table', label: t('Table'), ok: true },
  ].filter((o) => o.ok)
  const chartForms = chartOptions.filter((o) => o.value !== 'table')
  return (
    <>
      <SiteToolbar
        title={report?.name ?? t('Explorer')}
        // distribution.md §2: the server export of the same query, every row.
        exports={{
          name: fileStem('adnek', site.domain || site.name, 'explorer', period.from, period.to),
          query: definitionQuery({ ...def, limit }, base, period),
        }}
        actions={
          <ReportActions
            siteId={site.id}
            reports={reports.data ?? []}
            current={report}
            def={{ ...def, filter: ctx.search.f || undefined }}
            onOpen={open}
            onSaved={(r) => setExplore({ report: r.id })}
            onDeleted={() => setExplore({ report: undefined })}
          />
        }
      />
      <Stack>
        <Card>
          <CardContent className="grid grid-cols-1 gap-4 pt-(--card-p) @min-[64rem]/page:grid-cols-12">
            <PickList
              className="@min-[64rem]/page:col-span-4"
              label={t('Metrics')}
              max={10}
              values={def.metrics}
              names={(id) => info(id).label}
              options={metricOptions}
              onChange={(metrics) => set({ metrics: metrics.length ? metrics : ['visitors'] })}
              action={
                <Button variant="ghost" size="sm" onClick={() => setCalcOpen(true)}>
                  {t('Calculated…')}
                </Button>
              }
            />
            <PickList
              className="@min-[64rem]/page:col-span-4"
              label={t('Group by')}
              max={2}
              values={dimIds}
              names={(id) => dims.get(id)?.name ?? id}
              options={dimOptions}
              onChange={(dimensions) => set({ dimensions })}
            />
            <Field label={t('Over time')} className="@min-[64rem]/page:col-span-2">
              <Select
                value={def.interval ?? 'none'}
                onValueChange={(v) =>
                  set({ interval: v === 'none' ? undefined : (v as ReportDefinition['interval']) })
                }
                options={[
                  { value: 'none', label: t('Total') },
                  { value: 'day', label: t('Per day') },
                  { value: 'week', label: t('Per week') },
                  { value: 'month', label: t('Per month') },
                ]}
              />
            </Field>
            <Field label={t('Rows')} className="@min-[64rem]/page:col-span-2">
              <Select
                value={String(def.limit || 50)}
                onValueChange={(v) => set({ limit: Number(v) })}
                options={LIMITS.map((n) => ({ value: String(n), label: String(n) }))}
              />
            </Field>
          </CardContent>
        </Card>
        <Dialog open={calcOpen} onOpenChange={setCalcOpen}>
          {calcOpen && (
            <CalcMetricsDialog
              orgId={site.org_id}
              options={baseOptions}
              canEdit={canEditCalcs}
              onCreated={(id) => def.metrics.length < 10 && set({ metrics: [...def.metrics, id] })}
            />
          )}
        </Dialog>
        {q.isError && <Banner tone="danger">{errorText(q.error)}</Banner>}
        {!q.isError && chart !== 'table' && (
          <ResultChart
            chart={chart}
            def={def}
            rows={rows}
            prevRows={def.interval ? prevRows : NO_ROWS}
            loading={q.isPending}
            siteNames={siteNames}
            // UX-17: the table always follows the chart, so the control picks only the chart
            // form ("Table" here only repeated the card below); a single form needs no control.
            controls={
              chartForms.length > 1 && (
                <SegmentedControl
                  label={t('Chart')}
                  value={chart}
                  onValueChange={(v) => set({ chart: v as ReportDefinition['chart'] })}
                  options={chartForms}
                />
              )
            }
          />
        )}
        {!q.isError && (
          <Card>
            <CardHeader>
              <CardTitle>{title}</CardTitle>
              {chart === 'table' && chartOptions.length > 1 && (
                <Button variant="ghost" size="sm" onClick={() => set({ chart: 'auto' })}>
                  {t('Show chart')}
                </Button>
              )}
            </CardHeader>
            <CardContent className="px-0 pb-0">
              <DataTable
                caption={title}
                rows={rows.slice(0, def.limit || 50)}
                rowId={(r) => `${String(r.date ?? '')}\u0001${keyOf(r, dimIds)}`}
                loading={q.isPending}
                columns={columns}
                sort={sort}
                onSortChange={setSort}
                share={
                  dimIds.length && totals && !def.interval
                    ? {
                        value: (r) => Number(r[first] ?? 0),
                        total: Math.max(1, Number(totals[first] ?? 0)),
                      }
                    : undefined
                }
                shareBase={lower(info(first).label)}
                totals={
                  totals && (dimIds.length || def.interval)
                    ? Object.fromEntries(def.metrics.map((m) => [m, fmt(m, totals[m])]))
                    : undefined
                }
                empty={
                  <EmptyState title={t('No data for this selection')}>
                    {t('Try a longer range or fewer filters.')}
                  </EmptyState>
                }
              />
            </CardContent>
          </Card>
        )}
      </Stack>
    </>
  )
}

/** Chosen ids as removable chips plus a searchable "Add …" picker. */
function PickList({
  label,
  values,
  names,
  options,
  max,
  onChange,
  className,
  action,
}: {
  label: string
  values: string[]
  names: (id: string) => string
  options: { value: string; label: string; hint?: string; group?: string }[]
  max: number
  onChange: (v: string[]) => void
  className?: string
  /** A quiet action after the picker, in the chip row (label rows of all columns stay aligned). */
  action?: React.ReactNode
}) {
  return (
    <div className={cn('flex flex-col gap-1.5', className)}>
      <span className="text-headline text-fg">{label}</span>
      <div className="flex min-h-(--control-h) flex-wrap items-center gap-1.5">
        {values.map((v) => (
          <span
            key={v}
            className="inline-flex min-h-(--control-h-sm) items-center gap-1 rounded-md border bg-card pr-1 pl-2 text-callout"
          >
            {names(v)}
            <button
              type="button"
              aria-label={t('Remove {name}', { name: names(v) })}
              onClick={() => onChange(values.filter((x) => x !== v))}
              className="hit-area rounded-sm text-fg-subtle hover:text-fg"
            >
              <X aria-hidden="true" className="size-3.5" />
            </button>
          </span>
        ))}
        {values.length < max && (
          <Combobox
            label={t('Add to {label}', { label: lower(label) })}
            placeholder={values.length ? t('Add…') : t('Choose…')}
            options={options.filter((o) => !values.includes(o.value))}
            onValueChange={(v) => onChange([...values, v])}
            className="w-auto min-w-28"
          />
        )}
        {action}
      </div>
    </div>
  )
}

interface Plot {
  option: ChartOption
  /** Keyboard crosshair: number of points and what each one says. */
  count: number
  describe: (index: number) => string
}

export function ResultChart({
  chart,
  def,
  rows,
  prevRows,
  loading,
  siteNames,
  controls,
}: {
  chart: string
  def: ReportDefinition
  rows: Row[]
  prevRows: Row[]
  loading: boolean
  siteNames: Map<string, string>
  controls: React.ReactNode
}) {
  const { site } = useSite()
  const info = useMetricInfo(site.org_id)
  const dims = useDimensions()

  const dark = useIsDark()
  const contrast = useMoreContrast()
  const dimIds = def.dimensions ?? []
  const m = def.metrics[0] as string
  const mi = info(m)
  const fmt = (v: number) =>
    formatMetric(toFraction(mi.unit, v), mi.unit, 'table', undefined, site.currency)
  const title = `${mi.label}${
    dimIds.length
      ? ` ${t('by {dimensions}', { dimensions: joinAnd(dimIds.map((d) => dims.get(d)?.name ?? d)) })}`
      : ''
  }${def.interval ? ` ${t('per {interval}', { interval: def.interval === 'week' ? t('week') : def.interval === 'month' ? t('month') : t('day') })}` : ''}`

  // biome-ignore lint/correctness/useExhaustiveDependencies: fmt derives from mi and the currency.
  const plot = useMemo<Plot | undefined>(() => {
    const item = tokensFor(dark, contrast)
    const axisFmt = (v: number) =>
      formatMetric(toFraction(mi.unit, v), mi.unit, 'axis', undefined, site.currency)
    const sum = (d: string) => {
      const agg = new Map<string, number>()
      for (const r of rows) {
        const k = String(r[d] ?? '')
        agg.set(k, (agg.get(k) ?? 0) + Number(r[m] ?? 0))
      }
      return agg
    }
    if (chart === 'line' && dimIds.length <= 1) {
      const buckets = [...new Set(rows.map((r) => String(r.date)))].sort()
      // With a dimension: its top 5 values as series in the fixed categorical order, never more.
      const d = dimIds[0]
      const top = d
        ? [...sum(d).entries()]
            .sort((a, b) => b[1] - a[1])
            .slice(0, 5)
            .map(([k]) => k)
        : ['']
      const series = top.map((k, i) => {
        const byDate = new Map(
          rows
            .filter((r) => !d || String(r[d] ?? '') === k)
            .map((r) => [String(r.date), Number(r[m] ?? 0)]),
        )
        return {
          name: d ? valueLabel(d, k, siteNames) : mi.label,
          type: 'line' as const,
          data: buckets.map((b) => byDate.get(b) ?? 0),
          color: item.series[i],
          showSymbol: buckets.length <= 2,
          symbolSize: 8,
          lineStyle: { width: 2 },
          z: 2,
        }
      })
      const prevBuckets = [...new Set(prevRows.map((r) => String(r.date)))].sort()
      const prevByDate = new Map(prevRows.map((r) => [String(r.date), Number(r[m] ?? 0)]))
      const prev =
        !d && prevRows.length
          ? [
              {
                name: t('Previous period'),
                type: 'line' as const,
                data: buckets.map((_, i) => prevByDate.get(prevBuckets[i] ?? '') ?? null),
                color: item.compare,
                symbol: 'none',
                z: 1,
                lineStyle: { color: item.compare, width: 1.5, type: [4, 4] as number[] },
              },
            ]
          : []
      const many = series.length + prev.length > 1
      const all = [...prev, ...series]
      const option: ChartOption = {
        grid: { left: 8, right: 8, top: many ? 28 : 12, bottom: 8 },
        legend: { show: many },
        tooltip: { trigger: 'axis', valueFormatter: (v) => (v == null ? '–' : fmt(Number(v))) },
        xAxis: { type: 'category', boundaryGap: false, data: buckets.map((b) => formatDay(b)) },
        yAxis: { type: 'value', axisLabel: { formatter: axisFmt } },
        series: all,
      }
      return {
        option,
        count: buckets.length,
        describe: (i) =>
          `${formatDay(buckets[i] ?? '', 'tooltip')}: ${all
            .map((s) => {
              const v = s.data[i]
              return `${s.name} ${v == null ? MISSING : fmt(v)}`
            })
            .join(', ')}`,
      }
    }
    if (chart === 'bar' && dimIds.length === 1 && dimIds[0]) {
      const d = dimIds[0]
      const agg = sum(d)
      const values = dims.get(d)?.values
      // Bucketed dimensions keep their natural order; others show the top 12, largest on top.
      const list = values?.length
        ? values.map((v) => [v, agg.get(v) ?? 0] as const)
        : [...agg.entries()].sort((a, b) => b[1] - a[1]).slice(0, 12)
      const ordered = [...list].reverse()
      const option: ChartOption = {
        grid: { left: 8, right: 24, top: 8, bottom: 8 },
        tooltip: {
          trigger: 'axis',
          axisPointer: { type: 'shadow' },
          valueFormatter: (v) => fmt(Number(v)),
        },
        xAxis: { type: 'value', axisLabel: { formatter: axisFmt } },
        yAxis: {
          type: 'category',
          data: ordered.map(([k]) => valueLabel(d, k, siteNames)),
          axisLabel: { width: 160, overflow: 'truncate' },
        },
        series: [
          {
            name: mi.label,
            type: 'bar',
            data: ordered.map(([, v]) => v),
            color: item.series[0],
            barMaxWidth: 18,
            itemStyle: { borderRadius: [0, 4, 4, 0] },
          },
        ],
      }
      return {
        option,
        count: ordered.length,
        // Largest first, as the eye reads the bars.
        describe: (i) => {
          const [k, v] = ordered[ordered.length - 1 - i] ?? ['', 0]
          return `${valueLabel(d, k, siteNames)}: ${fmt(v)} ${lower(mi.label)}`
        },
      }
    }
    return undefined
  }, [
    chart,
    rows,
    prevRows,
    dimIds.join(),
    m,
    mi.unit,
    mi.label,
    dark,
    contrast,
    siteNames,
    dims,
    site.currency,
  ])

  if (chart === 'heatmap' && dimIds.length === 2) {
    const [r, c] = dimIds as [string, string]
    const byKey = new Map(rows.map((x) => [`${x[r]}\u0001${x[c]}`, Number(x[m] ?? 0)]))
    const vals = (d: string) => {
      const fixed = dims.get(d)?.values
      return fixed?.length ? fixed : [...new Set(rows.map((x) => String(x[d] ?? '')))].slice(0, 30)
    }
    return (
      <Card>
        <CardHeader>
          <CardTitle>{title}</CardTitle>
          {controls}
        </CardHeader>
        <CardContent>
          <Heatmap
            caption={title}
            rows={vals(r)}
            cols={vals(c)}
            rowLabel={(v) => valueLabel(r, v, siteNames)}
            colLabel={(v) => valueLabel(c, v, siteNames)}
            value={(a, b) => byKey.get(`${a}\u0001${b}`)}
            format={fmt}
          />
        </CardContent>
      </Card>
    )
  }
  return (
    <ChartCard
      title={title}
      controls={controls}
      loading={loading}
      height={chart === 'bar' ? 'h-80' : undefined}
      empty={
        rows.length === 0 && !loading ? (
          <EmptyState title={t('No data for this selection')} className="h-full" />
        ) : undefined
      }
      chart={
        plot && (
          <Chart
            option={plot.option}
            label={title}
            pointCount={plot.count}
            describePoint={plot.describe}
            className="h-full"
          />
        )
      }
    />
  )
}
