import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { addDays, eachDay, ymd } from '@/lib/dates'
import { formatDay, formatDayRange, formatMetric, formatRelativeDelta } from '@/lib/format'
import { lower, t, tr } from '@/lib/i18n'
import { useMetricInfo } from '@/lib/metrics'
import { type Insights, useInsights } from './explore-api'
import { useDimensionName, valueLabel } from './labels'

type Movers = Insights['dimensions'][number]
type Mover = Movers['risers'][number]

/**
 * Explore › Insights: the period against the comparison period and, per
 * dimension, the biggest rises and falls above the volume floor.
 */
export function InsightsPage() {
  const ctx = useSite()
  const { site, base, period, comparison, search, setSearch } = ctx
  const info = useMetricInfo()
  const metrics = [
    'visitors',
    'visits',
    'pageviews',
    'events',
    ...(site.features.includes('ecommerce') ? ['revenue'] : []),
  ]
  const metric = metrics.includes(search.metric ?? '') ? (search.metric as string) : 'visitors'
  const firstDay = site.first_event_at
    ? ymd(new Date(site.first_event_at), ctx.timezone)
    : undefined
  const partial = incomplete(period, comparison, firstDay)
  const q = useInsights(
    site.id,
    partial
      ? undefined
      : {
          from: period.from,
          to: period.to,
          ...(comparison ? { compare_from: comparison.from, compare_to: comparison.to } : {}),
          timezone: base.timezone,
          metric,
          ...(base.filters?.length ? { filters: base.filters } : {}),
        },
  )
  const mi = info(metric)
  const fmt = (v: number) => formatMetric(v, mi.unit, 'table', undefined, site.currency)
  const d = q.data
  const pairs: Movers[][] = []
  for (let i = 0; i < (d?.dimensions.length ?? 0); i += 2) {
    pairs.push((d?.dimensions ?? []).slice(i, i + 2))
  }
  return (
    <>
      <SiteToolbar title={t('Insights')} />
      <Stack>
        {!partial && (
          <Card>
            <CardContent className="flex flex-wrap items-center justify-between gap-4 pt-(--card-p)">
              <p className="text-body text-fg-muted">
                {d
                  ? // UX-07: one sentence per string, so word order and spaces survive translation.
                    tr(
                      d.change_pct != null
                        ? '{current} ({delta}) vs {range} ({previous}). Values below {min} in both periods are left out.'
                        : '{current} vs {range} ({previous}). Values below {min} in both periods are left out.',
                      {
                        current: (
                          <span className="font-medium text-fg tabular-nums">
                            {fmt(d.current)} {lower(mi.label)}
                          </span>
                        ),
                        delta: (
                          <span className="tabular-nums">
                            {formatRelativeDelta((d.change_pct ?? 0) / 100)}
                          </span>
                        ),
                        range: formatDayRange(d.compare_from, d.compare_to),
                        previous: fmt(d.previous),
                        min: fmt(d.min_volume),
                      },
                    )
                  : t('Comparing the period with the one before…')}
              </p>
              <SegmentedControl
                label={t('Metric')}
                value={metric}
                onValueChange={(m) => setSearch({ metric: m === 'visitors' ? undefined : m })}
                options={metrics.map((m) => ({ value: m, label: info(m).label }))}
              />
            </CardContent>
          </Card>
        )}
        {/* D24 (UX-03): below 90 % coverage of the comparison period every change is noise (">999%"),
            so one note replaces the cards until a full previous period exists. */}
        {partial ? (
          <EmptyState
            size="note"
            title={t(
              'Insights need a full comparison period. Tracking started {firstDay}; with this range they are available from {date}.',
              {
                firstDay: formatDay(firstDay as string, 'medium'),
                date: formatDay(partial.availableFrom, 'medium'),
              },
            )}
          />
        ) : q.isPending ? (
          <Skeleton className="h-72 rounded-lg" />
        ) : q.isError ? (
          <Card>
            <EmptyState
              error
              title={t("Couldn't compare the periods")}
              onRetry={() => q.refetch()}
              details={q.error.message}
            />
          </Card>
        ) : (
          pairs.map((pair) =>
            pair.length === 2 ? (
              <CardGrid key={pair[0]?.dimension} layout="6-6">
                {pair.map((m) => (
                  <MoversCard key={m.dimension} movers={m} fmt={fmt} />
                ))}
              </CardGrid>
            ) : (
              <MoversCard key={pair[0]?.dimension} movers={pair[0] as Movers} fmt={fmt} />
            ),
          )
        )}
      </Stack>
    </>
  )
}

/** The comparison period covers less than 90 % tracked days: when this range length will be comparable. */
function incomplete(
  period: { from: string; to: string },
  comparison: { from: string; to: string } | undefined,
  firstDay: string | undefined,
) {
  if (!firstDay) return undefined
  // Without a chosen comparison the API compares with the previous period of the same length.
  const len = eachDay(period).length
  comparison ??= { from: addDays(period.from, -len), to: addDays(period.from, -1) }
  if (comparison.from >= firstDay) return undefined
  const days = eachDay(comparison).length
  const tracked =
    comparison.to < firstDay ? 0 : eachDay({ from: firstDay, to: comparison.to }).length
  if (tracked / days >= 0.9) return undefined
  // The first range of this length whose comparison starts on the first tracked day ends here.
  const shift = eachDay({ from: comparison.from, to: period.from }).length - 1
  return { availableFrom: addDays(firstDay, shift + eachDay(period).length - 1) }
}

function MoversCard({ movers, fmt }: { movers: Movers; fmt: (v: number) => string }) {
  const name = useDimensionName()
  const { sites } = useSite()
  const siteNames = new Map(sites.map((s) => [String(s.id), s.name] as const))
  const none = movers.risers.length === 0 && movers.fallers.length === 0
  return (
    <Card>
      <CardHeader>
        <CardTitle>{name(movers.dimension)}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {none ? (
          <p className="text-callout text-fg-muted">{t('No notable changes.')}</p>
        ) : (
          <>
            <MoverList
              label={t('Rising')}
              list={movers.risers}
              dimension={movers.dimension}
              fmt={fmt}
              names={siteNames}
            />
            <MoverList
              label={t('Falling')}
              list={movers.fallers}
              dimension={movers.dimension}
              fmt={fmt}
              names={siteNames}
            />
          </>
        )}
      </CardContent>
    </Card>
  )
}

function MoverList({
  label,
  list,
  dimension,
  fmt,
  names,
}: {
  label: string
  list: Mover[]
  dimension: string
  fmt: (v: number) => string
  names: Map<string, string>
}) {
  if (list.length === 0) return null
  return (
    <section aria-label={label} className="flex flex-col gap-1">
      <h3 className="text-headline text-fg-subtle">{label}</h3>
      <ul className="flex flex-col">
        {list.map((m) => {
          const text = valueLabel(dimension, m.value, names)
          return (
            <li
              key={m.value}
              className="grid grid-cols-[minmax(0,1fr)_auto_4.5rem] items-baseline gap-3 border-b py-1.5 text-body last:border-b-0"
            >
              <span className="truncate" title={text}>
                {text}
              </span>
              <span className="text-callout text-fg-muted tabular-nums">
                {fmt(m.previous)} → <span className="text-fg">{fmt(m.current)}</span>
              </span>
              <span
                className={`text-right tabular-nums ${m.change_pct == null ? 'text-fg-muted' : m.change > 0 ? 'text-success' : 'text-danger'}`}
              >
                {m.change_pct == null ? t('New') : formatRelativeDelta(m.change_pct / 100)}
              </span>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
