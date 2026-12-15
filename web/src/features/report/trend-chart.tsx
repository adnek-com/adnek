import type { UseQueryResult } from '@tanstack/react-query'
import { type ReactNode, useMemo } from 'react'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import type { Annotation } from '@/features/explore/explore-api'
import { type QueryResult, toRecords } from '@/lib/api/client'
import { showLineSymbols, tokensFor } from '@/lib/chart-theme'
import { chartSummary, type Delta } from '@/lib/compare'
import { dayKey, eachDay, type Period } from '@/lib/dates'
import { formatDay, formatDayRange, formatMetric, type MetricUnit } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { useIsDark } from '@/lib/theme'

/**
 * Daily values of the selected metric with the previous period as a dashed neutral line (§4.4).
 * The accessible summary uses the period aggregate (T6), never summed daily values.
 */
export function TrendChart({
  timezone: tz,
  today,
  period,
  previous,
  daily,
  dailyPrevious,
  comparable = true,
  metric,
  metricName,
  unit,
  currency,
  total,
  delta,
  annotations,
  controls,
}: {
  timezone: string
  /** Today in the site time zone: a period ending today draws its last bucket as partial (§4.4). */
  today?: string
  period: Period
  previous: Period
  /** Daily query of the current period (all KPI metrics; shared with the sparklines). */
  daily: UseQueryResult<QueryResult, Error>
  dailyPrevious: UseQueryResult<QueryResult, Error>
  /** D7: false when the comparison fails the trust rules; the previous line and legend entry go. */
  comparable?: boolean
  metric: string
  metricName: string
  unit: MetricUnit
  /** The site currency, for `currency` metrics. */
  currency?: string
  /** Period aggregate from the KPI query (T6). */
  total: number | undefined
  delta?: Delta
  /** Notes drawn as quiet markers and listed in the day's tooltip. */
  annotations?: Annotation[]
  /** Card header controls (the Notes button). */
  controls?: ReactNode
}) {
  const q = daily
  const p = dailyPrevious
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const comparisonLabel = formatDayRange(previous.from, previous.to)

  const data = useMemo(() => {
    if (!q.data) return undefined
    const byDayOf = (records: Record<string, unknown>[]) =>
      new Map(records.map((r) => [dayKey(r.date, tz), r]))
    // Percent metrics arrive as 0–100; the formatters expect fractions.
    const scale = unit === 'percent' ? 0.01 : 1
    // Days without a value are gaps, not zeros (T2: drawn only where data exist): a rate such as
    // crash-free visitors is null on a day without visitors; counts arrive as 0.
    const gaps = (records: Record<string, unknown>[], days: string[]) => {
      const byDay = byDayOf(records)
      return days.map((d) => {
        const v = byDay.get(d)?.[metric]
        return v === undefined || v === null ? null : Number(v) * scale
      })
    }
    const days = eachDay(period)
    const prevDays = eachDay(previous)
    const records = toRecords(q.data)
    const current = gaps(records, days)
    // A comparison of another length lines up by position (day 1 with day 1); extra days are left out.
    const before =
      p.data && comparable ? gaps(toRecords(p.data), prevDays.slice(0, days.length)) : []
    const last = days.length - 1
    return {
      days,
      prevDays,
      current,
      partial: days[last] === today ? last : -1,
      before,
      hasBefore: before.some((v) => v !== null),
      // Legend, series and column name; says so when the periods differ in length.
      beforeName:
        prevDays.length === days.length ? t('Previous period') : t('Comparison, by day position'),
      empty: current.every((v) => v === null),
      // A count that stayed 0 every day: a flat line on a 0–1 axis says nothing (rates may be 0).
      // …and the comparison had none either, or a drop to 0 would hide behind the empty state.
      zero:
        (unit === 'count' || unit === 'currency') &&
        current.every((v) => !v) &&
        before.every((v) => !v),
    }
  }, [q.data, p.data, comparable, period, previous, metric, tz, unit, today])

  const option = useMemo<ChartOption | undefined>(() => {
    if (!data) return undefined
    const item = tokensFor(dark, contrast)
    const fmt = (v: number) => formatMetric(v, unit, 'table', undefined, currency)
    // §4.4 partial bucket: solid line up to the last complete day, then a dashed segment in the
    // series color to today's hollow point.
    const pi = data.partial
    const solid = pi < 0 ? data.current : data.current.map((v, i) => (i < pi ? v : null))
    const partial =
      pi < 0
        ? []
        : data.current.map((v, i) =>
            i === pi ? { value: v, symbol: 'emptyCircle', symbolSize: 8 } : i === pi - 1 ? v : null,
          )
    return {
      // A single series needs no legend: the card title already names it (dataviz rule).
      grid: { left: 8, right: 8, top: data.hasBefore ? 28 : 12, bottom: 8 },
      legend: {
        show: data.hasBefore,
        data: [
          { name: metricName, icon: 'roundRect' },
          ...(data.hasBefore ? [{ name: data.beforeName, icon: 'path://M0,4h8v1H0z' }] : []),
        ],
      },
      tooltip: {
        trigger: 'axis',
        formatter: (params) => {
          const list = Array.isArray(params) ? params : [params]
          const i = list[0]?.dataIndex ?? 0
          const day = data.days[i] ?? ''
          const prevDay = data.prevDays[i]
          const row = (color: string, dashed: boolean, name: string, value: string) =>
            `<div style="display:flex;align-items:center;gap:8px;min-width:200px"><span style="width:8px;height:${dashed ? 0 : 2}px;border-top:${dashed ? `2px dashed ${color}` : 'none'};background:${dashed ? 'none' : color}"></span><span style="color:${item.fgMuted};flex:1">${escapeHtml(name)}</span><span style="font-weight:500;font-variant-numeric:tabular-nums">${value}</span></div>`
          const notes = (annotations ?? []).filter(
            (a) => a.day <= day && (a.end_day || a.day) >= day,
          )
          return [
            `<div style="color:${item.fgMuted};margin-bottom:4px">${i === data.partial ? t('Today (so far)') : formatDay(day, 'tooltip')}</div>`,
            row(
              item.series[0] as string,
              false,
              metricName,
              data.current[i] == null ? '–' : fmt(data.current[i] as number),
            ),
            prevDay && data.hasBefore
              ? row(
                  item.compare,
                  true,
                  t('Previous ({day})', { day: formatDay(prevDay) }),
                  data.before[i] == null ? '–' : fmt(data.before[i] as number),
                )
              : '',
            ...notes.map(
              (a) =>
                `<div style="margin-top:6px;max-width:260px;white-space:normal;color:${item.fg}">${escapeHtml(a.note)}</div>`,
            ),
          ].join('')
        },
      },
      xAxis: {
        type: 'category',
        boundaryGap: false,
        data: data.days.map((d) => formatDay(d)),
      },
      yAxis: {
        type: 'value',
        minInterval: unit === 'count' ? 1 : undefined,
        axisLabel: { formatter: (v: number) => formatMetric(v, unit, 'axis', undefined, currency) },
      },
      series: [
        ...(data.hasBefore
          ? [
              {
                name: data.beforeName,
                type: 'line' as const,
                data: data.before,
                symbol: 'none',
                z: 1,
                color: item.compare,
                lineStyle: { color: item.compare, width: 1.5, type: [4, 4] },
              },
            ]
          : []),
        {
          name: metricName,
          type: 'line' as const,
          data: solid,
          z: 2,
          color: item.series[0],
          // A one- or two-day range, or a lone day between gaps, has no line to draw: show the points.
          showSymbol: showLineSymbols(solid),
          symbolSize: 8,
          lineStyle: { width: 2 },
          areaStyle: { color: item.series[0], opacity: item.areaOpacity },
          // Notes, one mark each (so "Notes · 3" draws three): a day note is a thin dashed line, a
          // range note a faint band over its days. No labels; the day's tooltip lists them.
          markLine: {
            silent: true,
            symbol: 'none',
            label: { show: false },
            lineStyle: { color: item.fgSubtle, width: 1, type: [3, 3] },
            data: [
              ...new Set(
                (annotations ?? [])
                  .filter((a) => !a.end_day || a.end_day === a.day)
                  .map((a) => a.day),
              ),
            ]
              .filter((d) => data.days.includes(d))
              .map((d) => ({ xAxis: formatDay(d) })),
          },
          markArea: {
            silent: true,
            label: { show: false },
            itemStyle: { color: item.fg, opacity: 0.04 },
            data: (annotations ?? []).flatMap((a) => {
              const end = a.end_day
              if (!end || end === a.day) return []
              // The band covers the note's days inside the period.
              const inside = data.days.filter((d) => d >= a.day && d <= end)
              const from = inside[0]
              const to = inside[inside.length - 1]
              return from && to ? [[{ xAxis: formatDay(from) }, { xAxis: formatDay(to) }]] : []
            }),
          },
        },
        ...(pi < 0
          ? []
          : [
              {
                name: metricName,
                type: 'line' as const,
                data: partial,
                z: 2,
                color: item.series[0],
                showSymbol: true,
                symbol: 'none',
                lineStyle: { width: 2, type: [4, 4] },
                tooltip: { show: false },
              },
            ]),
      ],
    }
  }, [data, dark, contrast, metricName, unit, currency, annotations])

  const label = data
    ? chartSummary({
        metricName,
        unit,
        currency,
        from: period.from,
        to: period.to,
        total,
        points: data.days.flatMap((day, i) => {
          const value = data.current[i]
          return value == null ? [] : [{ day, value }]
        }),
        delta,
        comparisonLabel,
      })
    : ''

  return (
    <ChartCard
      // §3: the card names the series and the grain.
      title={t('{metricName} per day', { metricName })}
      controls={controls}
      loading={q.isPending}
      error={q.isError ? q.error.message : undefined}
      onRetry={() => q.refetch()}
      empty={
        data?.empty ? (
          <EmptyState title={t('No traffic in this period yet')} className="h-full">
            {t('Data appears a few seconds after the tracker sends its first pageview.')}
          </EmptyState>
        ) : data?.zero ? (
          <EmptyState
            title={t('No {metric} in this period', { metric: lower(metricName) })}
            className="h-full"
          />
        ) : undefined
      }
      chart={
        option && (
          <Chart
            option={option}
            label={label}
            className="h-full"
            pointCount={data?.days.length ?? 0}
            describePoint={(i) =>
              `${i === data?.partial ? t('Today (so far)') : formatDay(data?.days[i] ?? '', 'tooltip')}: ${formatMetric(data?.current[i], unit, 'table', undefined, currency)} ${lower(metricName)}${data?.hasBefore ? `, ${t('previous period {value}', { value: formatMetric(data.before[i] ?? undefined, unit, 'table', undefined, currency) })}` : ''}`
            }
          />
        )
      }
      // While loading, a placeholder keeps the Chart/Table control in the header (no shift when it lands).
      table={
        (data && (
          <DataTable
            caption={t('{metricName} per day', { metricName })}
            rows={data.days.map((day, i) => ({
              day,
              value: data.current[i] ?? undefined,
              before: data.before[i] ?? undefined,
            }))}
            rowId={(r) => r.day}
            columns={[
              {
                id: 'day',
                header: t('Day'),
                kind: 'dimension',
                sortable: false,
                value: (r) => r.day,
                render: (r) => formatDay(r.day, 'tooltip'),
              },
              {
                id: 'value',
                header: metricName,
                kind: 'metric',
                sortable: false,
                value: (r) => r.value ?? 0,
                render: (r) => formatMetric(r.value, unit, 'table', undefined, currency),
              },
              ...(data.hasBefore
                ? [
                    {
                      id: 'before',
                      header: data.beforeName,
                      kind: 'metric' as const,
                      sortable: false,
                      value: (r: { before?: number }) => r.before ?? 0,
                      render: (r: { before?: number }) =>
                        formatMetric(r.before, unit, 'table', undefined, currency),
                    },
                  ]
                : []),
            ]}
            sort={{ id: 'day', desc: false }}
          />
        )) ?? <Skeleton className="h-60" />
      }
    />
  )
}

const escapeHtml = (s: string) =>
  s.replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c] as string,
  )
