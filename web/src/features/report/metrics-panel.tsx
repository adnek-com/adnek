import { useCallback, useMemo } from 'react'
import { Card } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { type Query, toRecords, useStats } from '@/lib/api/client'
import { checkComparability, computeDelta, includesToday } from '@/lib/compare'
import { dayKey, eachDay } from '@/lib/dates'
import { errorMetricLabel, isAppSite, screenLabel } from '@/lib/features'
import { formatDayRange, formatMetric, formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMinWidth } from '@/lib/media'
import { toFraction, useMetricInfo } from '@/lib/metrics'
import { AnnotationsButton } from '../explore/annotations'
import { useAnnotations } from '../explore/explore-api'
import { useWithGoalKpis } from '../goals/goal-kpis'
import { kpiQuery } from './first-queries'
import { useSite } from './site-context'
import { TrendChart } from './trend-chart'
import { useComparability } from './use-comparability'

/**
 * KPI strip (metric selector) + trend chart of the selected metric with the comparison period
 * (§4.4–§4.7). `extraFilters` narrows the panel to one dimension value on detail pages.
 */
export function MetricsPanel({
  kpis,
  extraFilters = [],
  noFilters = false,
  defaultMetric,
  labels,
}: {
  kpis: string[]
  extraFilters?: NonNullable<Query['filters']>
  /** Ignore the page's filter chips (product reports: items carry no visit attributes). */
  noFilters?: boolean
  /** The KPI pressed on arrival (§3: the ledger headline, e.g. Pageviews on Pages); default the first. */
  defaultMetric?: string
  /** Short KPI labels (§2.5: never wrap), e.g. "Conversion rate" on Sales; the ⓘ keeps the name. */
  labels?: Record<string, string>
}) {
  const { base, period, comparison, search, setSearch, timezone, today, site } = useSite()
  const info = useMetricInfo()
  const filters = [...(noFilters ? [] : (base.filters ?? [])), ...extraFilters]
  const q = { site_ids: base.site_ids, timezone, ...(filters.length ? { filters } : {}) }
  const metrics = useWithGoalKpis(kpis, site.id)
  // Seven or more in one row: short labels, so none wraps at 1440 (§2.5); the ⓘ keeps the name.
  const shortLabels: Record<string, string> =
    metrics.length >= 7
      ? {
          views_per_visit: t('Views/visit'),
          avg_visit_duration: t('Avg. duration'),
          crash_free_visitors: t('Crash-free'),
          ...labels,
        }
      : (labels ?? {})
  const visitorsNote = useVisitorsNote(metrics.includes('visitors') ? q : undefined, period)
  const now = useStats(kpiQuery(q, period, metrics))
  const before = useStats(comparison ? { ...q, ...comparison, metrics } : undefined)
  const daily = useStats({ ...q, ...period, metrics, interval: 'day' })
  const dailyPrevious = useStats(
    comparison ? { ...q, ...comparison, metrics, interval: 'day' } : undefined,
  )
  // Container rule: shorter figures in a narrow column, sparklines only where the strip has room.
  const [fits, roomy] = useMinWidth<HTMLDivElement>(48)
  const [spacious, wide] = useMinWidth<HTMLDivElement>(64)
  const narrow = !roomy
  const measure = useCallback(
    (el: HTMLDivElement | null) => {
      fits(el)
      spacious(el)
    },
    [fits, spacious],
  )
  const initial = defaultMetric && metrics.includes(defaultMetric) ? defaultMetric : metrics[0]
  const selected = metrics.includes(search.metric ?? '') ? (search.metric as string) : initial
  const defs = metrics.map(info)

  const cur = now.data ? toRecords(now.data)[0] : undefined
  const prev = before.data ? toRecords(before.data)[0] : undefined
  const num = (r: Record<string, unknown> | undefined, id: string) =>
    r ? toFraction(info(id).unit, r[id]) : undefined
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''

  const comparability = useComparability(metrics, filters)
  const check = comparability ? checkComparability(comparability) : undefined

  const sparks = useMemo(() => {
    if (!daily.data) return {} as Record<string, number[]>
    const byDay = new Map(toRecords(daily.data).map((r) => [dayKey(r.date, timezone), r]))
    const days = eachDay(period)
    // A rate is null on a day without visits: left out, never drawn as 0 (counts arrive as 0).
    return Object.fromEntries(
      metrics.map((m) => [
        m,
        days.flatMap((d) => {
          const v = byDay.get(d)?.[m]
          return v == null ? [] : [Number(v)]
        }),
      ]),
    ) as Record<string, number[]>
  }, [daily.data, period, timezone, metrics])

  const inProgress = includesToday(period.to, today)
  const deltaFor = (id: string) => {
    const def = defs.find((d) => d.id === id)
    if (!def || !comparison || !before.isSuccess || !comparability) return undefined
    // A blocked comparison: the compare control names the reason, and the tiles show no delta row
    // (not one "–" per tile). Per-figure reasons (today in progress) keep their "–".
    if (check && !check.ok) return undefined
    return computeDelta({
      current: num(cur, id),
      previous: num(prev, id),
      unit: def.unit,
      goodDirection: def.good,
      comparability,
      inProgress,
    })
  }
  const sel = defs.find((d) => d.id === selected) ?? defs[0]
  // the period's notes on the trend (a group: and its members').
  const notes = useAnnotations(site.id, period).data ?? []
  if (!sel) return null

  return (
    <div ref={measure} className="flex flex-col gap-4">
      {now.isError ? (
        <Card>
          <EmptyState
            error
            title={t("Couldn't load key metrics")}
            onRetry={() => now.refetch()}
            details={now.error.message}
          />
        </Card>
      ) : (
        <KpiStrip>
          {defs.map((k) => {
            const value = num(cur, k.id)
            return (
              <KpiItem
                key={k.id}
                label={
                  shortLabels[k.id] ?? errorMetricLabel(k.id, site) ?? screenLabel(k.label, site)
                }
                description={k.description}
                details={
                  k.id === 'visitors' && visitorsNote.text && !visitorsNote.inline
                    ? [k.details, visitorsNote.text].filter(Boolean).join(' ')
                    : k.details
                }
                value={formatMetric(
                  value,
                  k.unit,
                  narrow ? 'kpi-narrow' : 'kpi',
                  undefined,
                  site.currency,
                )}
                exactValue={formatMetric(value, k.unit, 'table', undefined, site.currency)}
                delta={deltaFor(k.id)}
                comparisonLabel={check && !check.ok ? '' : comparisonLabel}
                previousText={formatMetric(
                  num(prev, k.id),
                  k.unit,
                  'table',
                  undefined,
                  site.currency,
                )}
                sparkline={wide ? sparks[k.id] : undefined}
                pressed={sel.id === k.id}
                onPress={() => setSearch({ metric: k.id === initial ? undefined : k.id })}
                loading={now.isPending || (Boolean(comparison) && before.isPending)}
              />
            )
          })}
        </KpiStrip>
      )}
      {visitorsNote.inline && (
        <p className="-mt-2 text-caption text-fg-muted">{visitorsNote.text}</p>
      )}
      <TrendChart
        timezone={timezone}
        today={today}
        period={period}
        previous={comparison ?? period}
        daily={daily}
        dailyPrevious={dailyPrevious}
        comparable={Boolean(check?.ok)}
        metric={sel.id}
        metricName={
          shortLabels[sel.id] ?? errorMetricLabel(sel.id, site) ?? screenLabel(sel.label, site)
        }
        unit={sel.unit}
        currency={site.currency}
        total={num(cur, sel.id)}
        delta={deltaFor(sel.id)}
        annotations={notes}
        controls={
          // A leading ghost is pulled out by its padding, so when the header wraps on a phone
          // "Notes" starts on the title's edge (right-aligned on one line, nothing moves).
          <span className="-ml-2.5 flex">
            <AnnotationsButton siteId={site.id} period={period} today={today} notes={notes} />
          </span>
        }
      />
    </div>
  )
}

/**
 * U-07: what "Visitors" means without consent (terminology.md §5.5, never a badge): an app counts
 * every launch, a website a visitor once per day over several days. It goes in the Visitors ⓘ; only
 * a mix of consented and anonymous visits (1–99 %) changes how to read the figure, and then it is one
 * muted line under the strip (`inline`). All consented, or a single day: no note.
 */
export function useVisitorsNote(
  query: Pick<Query, 'site_ids' | 'timezone' | 'filters'> | undefined,
  period: { from: string; to: string },
): { text?: string; inline: boolean } {
  const { site } = useSite()
  const app = isAppSite(site)
  const multiDay = period.from !== period.to
  const visits = useStats(
    query && !app && multiDay
      ? { ...query, ...period, metrics: ['visits'], dimensions: ['consent'] }
      : undefined,
  )
  if (!query || (!app && !multiDay)) return { inline: false }
  if (app)
    return { text: t('Without consent, every app launch counts as a new visitor.'), inline: false }
  const rows = visits.data ? toRecords(visits.data) : []
  const total = rows.reduce((n, r) => n + Number(r.visits ?? 0), 0)
  const consented = Number(rows.find((r) => r.consent === 'consented')?.visits ?? 0)
  const share = total > 0 ? consented / total : undefined
  if (share === 1) return { inline: false }
  if (share === undefined)
    return { text: t('Without consent, a visitor is counted once per day.'), inline: false }
  return {
    text: t(
      'Without consent, a visitor is counted once per day. {share} of visits in this period had consent.',
      { share: formatPercent(share) },
    ),
    inline: share >= 0.01 && share <= 0.99,
  }
}
