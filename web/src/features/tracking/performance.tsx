import { Link, useRouterState } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { NavItem } from '@/components/ui/nav-item'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { toRecords, useStats } from '@/lib/api/client'
import { tokensFor } from '@/lib/chart-theme'
import { dayKey, eachDay } from '@/lib/dates'
import { hasFeature } from '@/lib/features'
import {
  formatCount,
  formatDay,
  formatMilliseconds,
  formatPercent,
  formatRatio,
} from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { useIsDark } from '@/lib/theme'
import { cn } from '@/lib/utils'

/** A Web Vital and its web.dev thresholds at the 75th percentile. */
interface Vital {
  key: 'lcp' | 'inp' | 'cls' | 'fcp' | 'ttfb'
  short: string
  name: string
  good: number
  poor: number
  core: boolean
}

export const VITALS: Vital[] = [
  {
    key: 'lcp',
    short: 'LCP',
    name: 'Largest Contentful Paint',
    good: 2500,
    poor: 4000,
    core: true,
  },
  { key: 'inp', short: 'INP', name: 'Interaction to Next Paint', good: 200, poor: 500, core: true },
  { key: 'cls', short: 'CLS', name: 'Cumulative Layout Shift', good: 0.1, poor: 0.25, core: true },
  { key: 'fcp', short: 'FCP', name: 'First Contentful Paint', good: 1800, poor: 3000, core: false },
  { key: 'ttfb', short: 'TTFB', name: 'Time to First Byte', good: 800, poor: 1800, core: false },
]

export type Rating = 'good' | 'needs_improvement' | 'poor'
export const rate = (v: Vital, value: number): Rating =>
  value <= v.good ? 'good' : value <= v.poor ? 'needs_improvement' : 'poor'

const RATING: Record<Rating, { label: string; tone: string }> = {
  good: { label: t('Good'), tone: 'bg-success text-success' },
  needs_improvement: { label: t('Needs improvement'), tone: 'bg-warning text-warning' },
  poor: { label: t('Poor'), tone: 'bg-danger text-danger' },
}

export const formatVital = (v: Vital, value: number) =>
  v.key === 'cls' ? formatRatio(value) : formatMilliseconds(value)

/**
 * The rating glyph: shape and colour both carry it (circle good, square needs improvement, triangle
 * poor, as in PageSpeed), so it never relies on colour alone; the label is in the accessible name.
 */
export function RatingMark({ rating, className }: { rating: Rating; className?: string }) {
  const { label, tone } = RATING[rating]
  return (
    <span
      role="img"
      aria-label={label}
      className={cn(
        'inline-block size-2 shrink-0 forced-colors:bg-[CanvasText]',
        rating === 'good' && 'rounded-full',
        rating === 'needs_improvement' && 'rounded-[1px]',
        rating === 'poor' && '[clip-path:polygon(50%_0,100%_100%,0_100%)]',
        tone.split(' ')[0],
        className,
      )}
    />
  )
}

const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
})

/** Behavior › Performance in the ledger (headline `none`). */
export function PerformanceNavItem({ siteId, page }: { siteId: number; page: boolean }) {
  const current = useRouterState({
    select: (s) => /^\/sites\/\d+\/performance/.test(s.location.pathname),
  })
  return (
    <NavItem
      label={t('Performance')}
      current={current}
      page={page}
      description={t('Web Vitals of real visits')}
      render={(p) => (
        <Link
          to="/sites/$siteId/performance"
          params={{ siteId: String(siteId) }}
          search={carry as never}
          {...p}
        />
      )}
    />
  )
}

const P75 = VITALS.map((v) => `${v.key}_p75`)

/**
 * Behavior › Performance: the Core Web Vitals at the 75th percentile with their
 * web.dev rating and the share of good / needs-improvement / poor page loads (4-4-4), p75 per day against the
 * thresholds (12), and the pages (12).
 */
export function PerformancePage() {
  const { base, period, site } = useSite()
  const scope = { ...base, ...period }
  const totals = useStats({ ...scope, metrics: [...P75, 'vitals_samples'] })
  const entry = totals.data ? toRecords(totals.data)[0] : undefined
  const samples = Number(entry?.vitals_samples ?? 0)
  return (
    <>
      <SiteToolbar title={t('Performance')} />
      {totals.isSuccess && samples === 0 ? (
        <EmptyState size="page" title={t('No Web Vitals in this period')}>
          {/* UX-08: Performance is on (the snippet asks for Web Vitals), so no data means the site still
              runs an older snippet without data-vitals. Off: Settings › Features turns it on. */}
          {tr(
            hasFeature(site, 'performance')
              ? "Performance is on, but the snippet on {domain} doesn't send Web Vitals yet. Copy the current snippet from {link} and replace the old one: each page load then reports its loading, responsiveness and layout stability."
              : 'Turn on Performance in {link} and update the snippet on {domain}. Each page load then reports its loading, responsiveness and layout stability.',
            {
              link: (
                <Link
                  to="/settings/$pane"
                  params={{ pane: hasFeature(site, 'performance') ? 'tracking' : 'features' }}
                  className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
                >
                  {hasFeature(site, 'performance')
                    ? t('Settings › Tracking & snippets')
                    : t('Settings › Features')}
                </Link>
              ),
              domain: site.domain,
            },
          )}
        </EmptyState>
      ) : (
        <Stack>
          <CardGrid layout="4-4-4">
            {VITALS.filter((v) => v.core).map((v) => (
              <VitalCard
                key={v.key}
                vital={v}
                p75={entry ? Number(entry[`${v.key}_p75`] ?? 0) : undefined}
              />
            ))}
          </CardGrid>
          <DailyChart />
          <PagesTable />
          <p className="text-callout text-fg-muted">
            {t(
              '{samples} page loads measured. Ratings follow web.dev at the 75th percentile: three in four page loads were at least this fast.',
              { samples: formatCount(samples) },
            )}
          </p>
        </Stack>
      )}
    </>
  )
}

/** One Core Web Vital: p75, its rating, and the good / needs improvement / poor split (segmented bar). */
function VitalCard({ vital, p75 }: { vital: Vital; p75: number | undefined }) {
  const { base, period } = useSite()
  const split = useStats({
    ...base,
    ...period,
    metrics: ['vitals_samples'],
    dimensions: [`${vital.key}_rating`],
  })
  const counts: Record<Rating, number> = { good: 0, needs_improvement: 0, poor: 0 }
  for (const r of split.data ? toRecords(split.data) : [])
    counts[r[`${vital.key}_rating`] as Rating] = Number(r.vitals_samples ?? 0)
  const total = counts.good + counts.needs_improvement + counts.poor
  const rating = p75 !== undefined && total > 0 ? rate(vital, p75) : undefined
  const unit = (n: number) => (vital.key === 'cls' ? formatRatio(n) : formatMilliseconds(n))
  return (
    <Card>
      <CardHeader>
        <CardTitle>{vital.name}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col gap-3">
        {p75 === undefined || split.isPending ? (
          <Skeleton className="h-16 w-full" />
        ) : total === 0 ? (
          <p className="text-callout text-fg-muted">
            {vital.key === 'inp'
              ? t('No interactions measured yet: INP needs a click, tap or key press.')
              : t('Not measured in this period.')}
          </p>
        ) : (
          <>
            <p className="flex items-baseline gap-3">
              <span className="text-title1 font-semibold tabular-nums">
                {formatVital(vital, p75)}
              </span>
              {rating && (
                <span className="inline-flex items-center gap-1.5 text-callout text-fg">
                  <RatingMark rating={rating} />
                  {RATING[rating].label}
                </span>
              )}
            </p>
            <Distribution counts={counts} total={total} />
            <p className="mt-auto text-caption text-fg-muted">
              {t('{short} p75 · good up to {unit}, poor above {unit2}', {
                short: vital.short,
                unit: unit(vital.good),
                unit2: unit(vital.poor),
              })}
            </p>
          </>
        )}
      </CardContent>
    </Card>
  )
}

/** Shares of good / needs improvement / poor page loads: one bar, 2 px gaps, labels below (text inks). */
function Distribution({ counts, total }: { counts: Record<Rating, number>; total: number }) {
  const order: Rating[] = ['good', 'needs_improvement', 'poor']
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex h-2 gap-0.5" aria-hidden="true">
        {order.map(
          (r) =>
            counts[r] > 0 && (
              <span
                key={r}
                className={cn(
                  'rounded-[2px] forced-colors:bg-[CanvasText]',
                  RATING[r].tone.split(' ')[0],
                )}
                style={{ flexGrow: counts[r] }}
              />
            ),
        )}
      </div>
      <ul className="flex flex-wrap gap-x-3 gap-y-0.5 text-caption text-fg-muted">
        {order.map((r) => (
          <li key={r} className="inline-flex items-center gap-1.5 tabular-nums">
            <RatingMark rating={r} />
            {RATING[r].label} {formatPercent(counts[r] / total)}
          </li>
        ))}
      </ul>
    </div>
  )
}

/** p75 per day of one vital, with its two thresholds as reference lines (one axis, one series). */
function DailyChart() {
  const { base, period } = useSite()
  const [key, setKey] = useState<Vital['key']>('lcp')
  const vital = VITALS.find((v) => v.key === key) as Vital
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const tz = base.timezone || 'UTC'
  const q = useStats({ ...base, ...period, metrics: P75, interval: 'day' })
  const data = useMemo(() => {
    if (!q.data) return undefined
    const byDay = new Map(toRecords(q.data).map((r) => [dayKey(r.date, tz), r]))
    const days = eachDay(period)
    // Days without a measurement are gaps, not zeros.
    const values = days.map((d) => {
      const v = Number(byDay.get(d)?.[`${key}_p75`] ?? 0)
      return v > 0 ? v : null
    })
    return { days, values }
  }, [q.data, key, period, tz])
  const option = useMemo<ChartOption | undefined>(() => {
    if (!data) return undefined
    const entry = tokensFor(dark, contrast)
    const fmt = (v: number) => formatVital(vital, v)
    const line = (value: number, label: string) => ({
      yAxis: value,
      label: { formatter: label, position: 'insideEndTop' as const, color: entry.fgMuted },
      lineStyle: { color: entry.compare, type: [4, 4] as number[], width: 1 },
    })
    const max = Math.max(vital.poor * 1.15, ...data.values.map((v) => v ?? 0))
    return {
      grid: { left: 8, right: 8, top: 12, bottom: 8 },
      tooltip: {
        trigger: 'axis',
        formatter: (params) => {
          const p = (Array.isArray(params) ? params : [params])[0]
          const i = p?.dataIndex ?? 0
          const v = data.values[i]
          return `<div style="color:${entry.fgMuted};margin-bottom:4px">${formatDay(data.days[i] ?? '', 'tooltip')}</div><div style="font-variant-numeric:tabular-nums">${vital.short} p75 <b>${v == null ? '–' : fmt(v)}</b>${v == null ? '' : ` · ${RATING[rate(vital, v)].label}`}</div>`
        },
      },
      xAxis: { type: 'category', boundaryGap: false, data: data.days.map((d) => formatDay(d)) },
      yAxis: { type: 'value', min: 0, max, axisLabel: { formatter: (v: number) => fmt(v) } },
      series: [
        {
          name: `${vital.short} p75`,
          type: 'line',
          data: data.values,
          color: entry.series[0],
          lineStyle: { width: 2 },
          showSymbol: data.days.length <= 2,
          symbolSize: 8,
          connectNulls: false,
          markLine: {
            silent: true,
            symbol: 'none',
            data: [
              line(vital.good, t('Good ≤ {fmt}', { fmt: fmt(vital.good) })),
              line(vital.poor, `Poor > ${fmt(vital.poor)}`),
            ],
          },
        },
      ],
    }
  }, [data, dark, contrast, vital])
  const measured = data?.values.filter((v): v is number => v !== null) ?? []
  return (
    <ChartCard
      title={t('{short} at the 75th percentile per day', { short: vital.short })}
      controls={
        <SegmentedControl<Vital['key']>
          label={t('Web Vital')}
          value={key}
          onValueChange={setKey}
          options={VITALS.map((v) => ({ value: v.key, label: v.short }))}
        />
      }
      loading={q.isPending}
      error={q.isError ? q.error.message : undefined}
      onRetry={() => q.refetch()}
      empty={
        data && measured.length === 0 ? (
          <EmptyState
            title={t('No {short} measured in this period', { short: vital.short })}
            className="h-full"
          />
        ) : undefined
      }
      chart={
        option && (
          <Chart
            option={option}
            className="h-full"
            label={t(
              '{name} at the 75th percentile per day, {length} days measured. Good up to {vital}, poor above {vital2}.',
              {
                name: vital.name,
                length: measured.length,
                vital: formatVital(vital, vital.good),
                vital2: formatVital(vital, vital.poor),
              },
            )}
            pointCount={data?.days.length ?? 0}
            describePoint={(i) => {
              const v = data?.values[i]
              return `${formatDay(data?.days[i] ?? '', 'tooltip')}: ${v == null ? t('not measured') : `${formatVital(vital, v)}, ${RATING[rate(vital, v)].label}`}`
            }}
          />
        )
      }
      table={
        data && (
          <DataTable
            caption={t('{short} p75 per day', { short: vital.short })}
            rows={data.days.map((day, i) => ({ day, value: data.values[i] }))}
            rowId={(r) => r.day}
            sort={{ id: 'day', desc: false }}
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
                header: `${vital.short} p75`,
                kind: 'metric',
                sortable: false,
                value: (r) => r.value ?? 0,
                render: (r) => (r.value == null ? '–' : formatVital(vital, r.value)),
              },
            ]}
          />
        )
      }
    />
  )
}

type PageRow = Record<string, unknown>

/** The pages with the most measured page loads and their Core Web Vitals. */
function PagesTable() {
  const { base, period } = useSite()
  const core = VITALS.filter((v) => v.core)
  const q = useStats({
    ...base,
    ...period,
    metrics: ['vitals_samples', ...core.map((v) => `${v.key}_p75`)],
    dimensions: ['page'],
    sort: [{ field: 'vitals_samples', desc: true }],
    limit: 50,
  })
  const rows = (q.data ? toRecords(q.data) : []).filter((r) => Number(r.vitals_samples) > 0)
  const cell = (v: Vital) => (r: PageRow) => {
    const n = Number(r[`${v.key}_p75`] ?? 0)
    if (!n && v.key !== 'cls') return '–'
    return (
      <span className="inline-flex items-center justify-end gap-2">
        {formatVital(v, n)}
        <RatingMark rating={rate(v, n)} />
      </span>
    )
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Pages')}</CardTitle>
      </CardHeader>
      <CardContent className="px-0 pb-0">
        <DataTable
          caption={t('Core Web Vitals per page')}
          rows={rows}
          rowId={(r) => String(r.page ?? '')}
          loading={q.isPending}
          error={q.isError ? q.error.message : undefined}
          onRetry={() => q.refetch()}
          sort={{ id: 'vitals_samples', desc: true }}
          columns={[
            {
              id: 'page',
              header: t('Page'),
              kind: 'dimension',
              sortable: false,
              value: (r) => String(r.page ?? ''),
              title: (r) => String(r.page ?? ''),
            },
            {
              id: 'vitals_samples',
              header: t('Page loads'),
              kind: 'metric',
              sortable: false,
              value: (r) => Number(r.vitals_samples ?? 0),
              render: (r) => formatCount(Number(r.vitals_samples ?? 0)),
            },
            ...core.map((v) => ({
              id: `${v.key}_p75`,
              header: `${v.short} p75`,
              kind: 'metric' as const,
              sortable: false,
              value: (r: PageRow) => Number(r[`${v.key}_p75`] ?? 0),
              render: cell(v),
            })),
          ]}
          empty={<EmptyState title={t('No page loads measured')} />}
          // Phones: the page, then its three vitals on one line; page loads trailing.
          listRow={{
            secondary: (r) =>
              core
                .map((v) => {
                  const n = Number(r[`${v.key}_p75`] ?? 0)
                  return `${v.short} ${n || v.key === 'cls' ? `${formatVital(v, n)} ${RATING[rate(v, n)].label.toLowerCase()}` : '–'}`
                })
                .join(' · '),
            trailing: (r) => formatCount(Number(r.vitals_samples ?? 0)),
          }}
        />
      </CardContent>
    </Card>
  )
}
