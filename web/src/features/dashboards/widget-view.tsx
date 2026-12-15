import { useQuery } from '@tanstack/react-query'
import { Component, type ReactNode, useCallback, useMemo } from 'react'
import { Chart, type ChartOption } from '@/components/ui/chart'
import { DataTable } from '@/components/ui/data-table'
import { Delta } from '@/components/ui/delta'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { Skeleton } from '@/components/ui/skeleton'
import { type QueryResult, toRecords } from '@/lib/api/client'
import { tokensFor } from '@/lib/chart-theme'
import { type Comparability, checkComparability, computeDelta, includesToday } from '@/lib/compare'
import { dayKey, eachDay, type Period } from '@/lib/dates'
import {
  countryName,
  dimensionValueLabel,
  formatDay,
  formatDayRange,
  formatMetric,
  formatPercent,
} from '@/lib/format'
import { escapeHtml, isCountryScope, joinRows, mapFile, parseGeo, rampFor } from '@/lib/geo'
import { lower, t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { type MetricInfo, toFraction } from '@/lib/metrics'
import { useIsDark } from '@/lib/theme'
import { dimensionColumns } from '../report/breakdown'
import { Legend, loadGeometry, useBoxRatio } from '../report/locations-map'
import type { Widget, WidgetData } from './dashboards-api'
import { Markdown } from './markdown'

/** What every widget needs besides its data: the dashboard's period and how to name metrics. */
export interface WidgetEnv {
  period: Period
  comparison?: Period
  timezone: string
  today: string
  info: (id: string) => MetricInfo
  /** The site's first event day: no comparison against days before tracking (T2a, D7). */
  firstEventDay?: string
  /** Row and region clicks add a filter (the app; the public page has none). */
  onFilter?: (dimension: string, value: string) => void
}

type Row = Record<string, unknown>

/** One failing widget (a chart library error) must not take the whole dashboard down. */
export class WidgetBoundary extends Component<{ children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {}
  static getDerivedStateFromError(error: Error) {
    return { error }
  }
  componentDidCatch(error: Error) {
    // Details for developers only; the card shows a sentence (design-system G7).
    console.error(error)
  }
  render() {
    return this.state.error ? (
      <EmptyState
        error
        title={t("This widget couldn't load.")}
        className="h-full px-0"
        onRetry={() => this.setState({ error: undefined })}
      />
    ) : (
      this.props.children
    )
  }
}
const records = (r: WidgetData['current']) => (r ? toRecords(r as unknown as QueryResult) : [])

/** The body of one widget card: loading, error, empty and the type's view (dashboards.md §4). */
export function WidgetBody({
  widget,
  data,
  loading,
  error,
  onRetry,
  env,
}: {
  widget: Widget
  data?: WidgetData
  loading?: boolean
  error?: string
  onRetry?: () => void
  env: WidgetEnv
}) {
  if (widget.type === 'text')
    return widget.text?.trim() ? (
      <div className="h-full overflow-auto">
        <Markdown text={widget.text} />
      </div>
    ) : (
      <p className="text-callout text-fg-subtle">{t('Empty note. Configure it to add text.')}</p>
    )
  if (loading) return <Skeleton className="h-full min-h-16 w-full rounded-md" />
  const failed = error ?? data?.error
  if (failed || !data)
    return (
      <EmptyState
        error
        title={t("This widget couldn't load.")}
        className="h-full px-0"
        onRetry={onRetry}
        details={failed}
      />
    )
  switch (widget.type) {
    case 'kpi':
      return <KpiView widget={widget} data={data} env={env} />
    case 'timeseries':
      return <SeriesView widget={widget} data={data} env={env} />
    case 'breakdown':
      return <BreakdownView widget={widget} data={data} env={env} />
    case 'map':
      return <MapView widget={widget} data={data} env={env} />
    case 'goals':
      return <GoalsView data={data} env={env} />
    case 'realtime':
      return <RealtimeView data={data} />
  }
  return null
}

function NoData() {
  return (
    <EmptyState title={t('No data for this period')} className="h-full px-0">
      {t('Try a longer date range.')}
    </EmptyState>
  )
}

/** T2a for widgets: the comparison period must not start before tracking did. */
function comparabilityOf(env: WidgetEnv): Comparability | undefined {
  return env.comparison
    ? {
        previousFrom: env.comparison.from,
        previousTo: env.comparison.to,
        firstEventDay: env.firstEventDay,
      }
    : undefined
}

function useDelta(env: WidgetEnv) {
  const comparisonLabel = env.comparison
    ? formatDayRange(env.comparison.from, env.comparison.to)
    : ''
  const inProgress = includesToday(env.period.to, env.today)
  return {
    comparisonLabel,
    delta: (def: MetricInfo, cur: number | undefined, prev: number | undefined) =>
      env.comparison
        ? computeDelta({
            current: cur,
            previous: prev,
            unit: def.unit,
            goodDirection: def.good,
            comparability: comparabilityOf(env),
            inProgress,
          })
        : undefined,
  }
}

function KpiView({ widget, data, env }: { widget: Widget; data: WidgetData; env: WidgetEnv }) {
  const cur = records(data.current)[0]
  const prev = records(data.previous)[0]
  const { delta, comparisonLabel } = useDelta(env)
  // D13: the report KPI strip, non-pressable; it is the card body (no second frame).
  return (
    <KpiStrip pressable={false} className="rounded-none border-0 border-t">
      {(widget.metrics ?? []).map((m) => {
        const def = env.info(m)
        const v = cur ? toFraction(def.unit, cur[m]) : undefined
        const p = prev ? toFraction(def.unit, prev[m]) : undefined
        const d = delta(def, v, p)
        return (
          <KpiItem
            key={m}
            label={def.label}
            description={def.description}
            value={formatMetric(v, def.unit, 'kpi')}
            exactValue={formatMetric(v, def.unit)}
            delta={d}
            comparisonLabel={comparisonLabel}
            previousText={formatMetric(p, def.unit, 'table')}
          />
        )
      })}
    </KpiStrip>
  )
}

const monthLabel = (day: string) =>
  new Date(`${day}T00:00:00Z`).toLocaleDateString(undefined, {
    month: 'short',
    year: '2-digit',
    timeZone: 'UTC',
  })

function SeriesView({ widget, data, env }: { widget: Widget; data: WidgetData; env: WidgetEnv }) {
  const metric = widget.metrics?.[0] ?? 'visitors'
  const def = env.info(metric)
  const interval = widget.interval ?? 'day'
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const tz = env.timezone
  const total = toFraction(def.unit, records(data.current)[0]?.[metric])
  const s = useMemo(() => {
    const scale = def.unit === 'percent' ? 0.01 : 1
    const rows = records(data.series)
    const prevRows = records(data.previous_series)
    const keys =
      interval === 'day' ? eachDay(env.period) : rows.map((r) => dayKey(r.date, tz)).sort()
    const by = new Map(rows.map((r) => [dayKey(r.date, tz), r]))
    const current = keys.map((k) => Number(by.get(k)?.[metric] ?? 0) * scale)
    const prevKeys =
      interval === 'day' && env.comparison
        ? eachDay(env.comparison)
        : prevRows.map((r) => dayKey(r.date, tz)).sort()
    const pby = new Map(prevRows.map((r) => [dayKey(r.date, tz), r]))
    const before = keys.map((_, i) => {
      const r = pby.get(prevKeys[i] ?? '')
      return r ? Number(r[metric] ?? 0) * scale : null
    })
    const c = comparabilityOf(env)
    // D7: the legend lists drawn series only; no previous line when it isn't comparable.
    const comparable = Boolean(c && checkComparability(c).ok)
    return {
      keys,
      prevKeys,
      current,
      before,
      hasBefore: comparable && before.some((v) => v !== null),
    }
  }, [data.series, data.previous_series, env, interval, metric, tz, def.unit])
  const label = useCallback(
    (k: string) => (interval === 'month' ? monthLabel(k) : formatDay(k)),
    [interval],
  )
  const option = useMemo<ChartOption>(() => {
    const entry = tokensFor(dark, contrast)
    const fmt = (v: number) => formatMetric(v, def.unit, 'table')
    return {
      grid: { left: 8, right: 8, top: s.hasBefore ? 28 : 12, bottom: 8 },
      legend: {
        show: s.hasBefore,
        data: [
          { name: def.label, icon: 'roundRect' },
          ...(s.hasBefore ? [{ name: t('Previous period'), icon: 'path://M0,4h8v1H0z' }] : []),
        ],
      },
      tooltip: {
        trigger: 'axis',
        formatter: (params) => {
          const i = (Array.isArray(params) ? params[0] : params)?.dataIndex ?? 0
          const row = (name: string, v: string) =>
            `<div style="display:flex;gap:16px;justify-content:space-between"><span style="color:${entry.fgMuted}">${escapeHtml(name)}</span><span style="font-weight:500;font-variant-numeric:tabular-nums">${v}</span></div>`
          return [
            `<div style="color:${entry.fgMuted};margin-bottom:4px">${escapeHtml(label(s.keys[i] ?? ''))}</div>`,
            row(def.label, fmt(s.current[i] ?? 0)),
            s.hasBefore
              ? row(
                  t('Previous ({day})', { day: label(s.prevKeys[i] ?? '') }),
                  s.before[i] == null ? '–' : fmt(s.before[i] as number),
                )
              : '',
          ].join('')
        },
      },
      xAxis: { type: 'category', boundaryGap: false, data: s.keys.map(label) },
      yAxis: {
        type: 'value',
        minInterval: def.unit === 'count' ? 1 : undefined,
        axisLabel: { formatter: (v: number) => formatMetric(v, def.unit, 'axis') },
      },
      series: [
        ...(s.hasBefore
          ? [
              {
                name: 'Previous period',
                type: 'line' as const,
                data: s.before,
                symbol: 'none',
                z: 1,
                color: entry.compare,
                lineStyle: { color: entry.compare, width: 1.5, type: [4, 4] },
              },
            ]
          : []),
        {
          name: def.label,
          type: 'line' as const,
          data: s.current,
          z: 2,
          color: entry.series[0],
          showSymbol: s.keys.length <= 2,
          symbolSize: 8,
          lineStyle: { width: 2 },
          areaStyle: { color: entry.series[0], opacity: entry.areaOpacity },
        },
      ],
    }
  }, [s, dark, contrast, def, label])
  if (!records(data.series).length) return <NoData />
  const per = { day: 'day', week: 'week', month: 'month' }[interval]
  return (
    <div className="flex h-full min-h-0 flex-col gap-2">
      <p className="flex items-baseline gap-2">
        <span className="text-title2 text-fg tabular-nums">{formatMetric(total, def.unit)}</span>
        <span className="text-caption text-fg-muted">{t('in total')}</span>
      </p>
      <Chart
        option={option}
        className="min-h-0 flex-1"
        label={t('{label} per {per}, {from}: {total} in total.', {
          label: def.label,
          per,
          from: formatDayRange(env.period.from, env.period.to),
          total: formatMetric(total, def.unit),
        })}
        pointCount={s.keys.length}
        describePoint={(i) =>
          s.hasBefore
            ? t('{key}: {value} {metric}, previous {before}', {
                key: label(s.keys[i] ?? ''),
                value: formatMetric(s.current[i], def.unit),
                metric: lower(def.label),
                before: formatMetric(s.before[i] ?? undefined, def.unit),
              })
            : t('{key}: {value} {metric}', {
                key: label(s.keys[i] ?? ''),
                value: formatMetric(s.current[i], def.unit),
                metric: lower(def.label),
              })
        }
      />
    </div>
  )
}

function BreakdownView({
  widget,
  data,
  env,
}: {
  widget: Widget
  data: WidgetData
  env: WidgetEnv
}) {
  const dimension = widget.dimension ?? 'channel'
  const metrics = widget.metrics?.length ? widget.metrics : ['visitors']
  const first = metrics[0] as string
  const rows = records(data.current)
  const total = Number(data.current?.totals?.[first] ?? 0)
  return (
    <div className="-mx-(--card-p) flex h-full min-h-0 flex-col overflow-auto">
      <DataTable<Row>
        caption={`Top ${dimension}`}
        stickyClassName="top-0"
        rows={rows}
        rowId={(r) => String(r[dimension] ?? '')}
        share={{ value: (r) => Number(r[first] ?? 0), total: Math.max(1, total) }}
        shareBase={lower(env.info(first).label)}
        columns={dimensionColumns(dimension, metrics, true)}
        onRowActivate={
          env.onFilter ? (r) => env.onFilter?.(dimension, String(r[dimension] ?? '')) : undefined
        }
        empty={<NoData />}
      />
    </div>
  )
}

function MapView({ widget, data, env }: { widget: Widget; data: WidgetData; env: WidgetEnv }) {
  const scope = parseGeo(widget.geo)
  const file = mapFile(scope)
  const dimension = isCountryScope(scope) ? 'region' : 'country'
  const metric = widget.metrics?.[0] ?? 'visitors'
  const def = env.info(metric)
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const geometry = useQuery({
    queryKey: ['geo', file],
    queryFn: () => loadGeometry(file),
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: Number.POSITIVE_INFINITY,
  })
  const rows = records(data.current)
  const total = Number(data.current?.totals?.[metric] ?? 0)
  const join = useMemo(
    () =>
      geometry.data
        ? joinRows(geometry.data.keys, rows, dimension, metric, scope === 'europe')
        : undefined,
    [geometry.data, rows, dimension, metric, scope],
  )
  const [boxRef, ratio] = useBoxRatio()
  const colors = useMemo(() => rampFor(join?.breaks.length ?? 0, dark), [join, dark])
  const land = tokensFor(dark, contrast).noData
  const name = useCallback(
    (code: string) =>
      dimension === 'region' ? dimensionValueLabel('region', code) : countryName(code),
    [dimension],
  )
  const value = useCallback(
    (v: number) => formatMetric(toFraction(def.unit, v), def.unit, 'table'),
    [def.unit],
  )
  const option = useMemo(() => {
    if (!join) return undefined
    const entry = tokensFor(dark, contrast)
    const fill = (cls: number) => (cls < 0 ? land : (colors[cls] as string))
    return {
      tooltip: {
        trigger: 'item',
        formatter: (p: { name: string; value?: number }) =>
          `<div style="font-weight:600">${escapeHtml(name(p.name))}</div><div style="color:${entry.fgMuted}">${
            Number(p.value ?? 0) > 0
              ? `${escapeHtml(def.label)}: ${escapeHtml(value(Number(p.value)))}`
              : t('No data')
          }</div>`,
      },
      series: [
        {
          type: 'map',
          map: file,
          nameProperty: 'iso',
          aspectScale: 1,
          left: 'center',
          top: 'middle',
          ...((geometry.data?.aspect ?? 2) > ratio ? { width: '98%' } : { height: '98%' }),
          roam: false,
          selectedMode: false,
          label: { show: false },
          itemStyle: { areaColor: land, borderColor: entry.surface, borderWidth: 0.5 },
          emphasis: {
            label: { show: false },
            itemStyle: { borderColor: entry.fg, borderWidth: 1.5 },
          },
          data: join.data.map((d) => ({
            name: d.name,
            value: d.value,
            itemStyle: { areaColor: fill(d.cls) },
            emphasis: { itemStyle: { areaColor: fill(d.cls) } },
          })),
        },
      ],
    } as unknown as ChartOption
  }, [join, colors, land, dark, contrast, file, def, ratio, geometry.data, name, value])
  if (geometry.isPending) return <Skeleton className="h-full w-full rounded-md" />
  if (geometry.isError)
    return (
      <EmptyState
        error
        title={t("This map couldn't load.")}
        className="h-full px-0"
        onRetry={() => geometry.refetch()}
      />
    )
  if (total === 0 || !join || !option) return <NoData />
  const top = join.data.filter((d) => d.value > 0).slice(0, 3)
  return (
    <div className="flex h-full min-h-0 flex-col gap-2">
      {/* ECharts' geo view throws on a 0-high view rect: the box keeps the outline's aspect
          ratio (never 0 high while it has width), capped by the card, as LocationsMap does. */}
      <div className="flex min-h-0 flex-1 items-start justify-center">
        <div
          ref={boxRef}
          className="max-h-full w-full"
          style={{ aspectRatio: geometry.data?.aspect ?? 2 }}
        >
          {ratio > 0 && (
            <Chart
              option={option}
              className="h-full"
              label={t('Map of {label} by {dimension}. Top: {map}.', {
                label: lower(def.label),
                dimension,
                map: top.map((d) => `${name(d.name)} ${value(d.value)}`).join(', '),
              })}
              pointCount={join.withValue}
              describePoint={(i) => {
                const d = join.data[i]
                return d ? `${name(d.name)}: ${value(d.value)}` : ''
              }}
              onPointActivate={(i) => {
                const d = join.data[i]
                if (d && d.value > 0) env.onFilter?.(dimension, d.name)
              }}
            />
          )}
        </div>
      </div>
      <Legend breaks={join.breaks} colors={colors} land={land} format={value} />
    </div>
  )
}

function GoalsView({ data, env }: { data: WidgetData; env: WidgetEnv }) {
  const goals = data.goals ?? []
  const cur = records(data.current)[0] ?? {}
  const prev = records(data.previous)[0]
  const { delta, comparisonLabel } = useDelta(env)
  if (!goals.length)
    return (
      <EmptyState title={t('No goals yet')} className="h-full px-0">
        {t('Add goals in Settings › Goals.')}
      </EmptyState>
    )
  const conv = env.info('conversions')
  const rows = goals.map((g) => {
    const c = `goal:${g.id}:conversions`
    const r = `goal:${g.id}:conversion_rate`
    return {
      id: String(g.id),
      name: g.name,
      conversions: Number(cur[c] ?? 0),
      prevConversions: prev ? Number(prev[c] ?? 0) : undefined,
      rate: Number(cur[r] ?? 0) / 100,
    }
  })
  return (
    <div className="-mx-(--card-p) flex h-full min-h-0 flex-col overflow-auto">
      <DataTable
        caption={t('Goals')}
        stickyClassName="top-0"
        rows={rows}
        rowId={(r) => r.id}
        columns={[
          { id: 'name', header: t('Goal'), kind: 'dimension', value: (r) => r.name },
          {
            id: 'conversions',
            header: t('Conversions'),
            kind: 'metric',
            value: (r) => r.conversions,
            render: (r) => {
              const d = delta(conv, r.conversions, r.prevConversions)
              return (
                <span className="inline-flex items-baseline gap-2">
                  {formatMetric(r.conversions, 'count', 'table')}
                  {d && d.kind === 'change' && (
                    <Delta delta={d} comparisonLabel={comparisonLabel} />
                  )}
                </span>
              )
            },
          },
          {
            id: 'rate',
            header: t('Conversion rate'),
            kind: 'metric',
            value: (r) => r.rate,
            render: (r) => formatPercent(r.rate),
            className: 'max-md:hidden',
          },
        ]}
      />
    </div>
  )
}

function RealtimeView({ data }: { data: WidgetData }) {
  const n = data.visitors_now ?? 0
  return (
    <div className="flex h-full flex-col gap-1">
      <p className="flex items-center gap-2">
        <span
          aria-hidden="true"
          className="size-2 rounded-full bg-success motion-safe:animate-pulse-soft"
        />
        <span className="text-kpi-display text-fg tabular-nums">
          {formatMetric(n, 'count', 'table')}
        </span>
      </p>
      <p className="text-callout text-fg-muted">
        {n === 1 ? t('visitor') : t('visitors')} {t('in the last 5 minutes')}
      </p>
    </div>
  )
}
