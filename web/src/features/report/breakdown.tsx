import { Link } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { Card, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { SetupTrackingLink } from '@/features/settings/setup-tracking-link'
import { type Query, type Site, toRecords, useStats } from '@/lib/api/client'
import { areaById, dimensionName, METRICS } from '@/lib/areas'
import { firstRunPreset } from '@/lib/calendar'
import { addDays, ymd } from '@/lib/dates'
import { errorMetricLabel, screenArea, screenLabel } from '@/lib/features'
import { dimensionValueLabel, formatDay, formatMetric, middleTruncate } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { toFraction } from '@/lib/metrics'
import { useRowGestures } from './row-actions'
import { useSite } from './site-context'

type Row = Record<string, unknown>

/** Tracking extensions whose report stays empty until the site sends their calls. */
const EXTENSION_METRIC: Record<string, string> = {
  content: 'content_impressions',
  search: 'searches',
}

/**
 * §5.10 "No data in the range". When tracking started after the range ends (a fresh site viewing
 * complete days), a longer range cannot help: offer the range that includes today instead. For a
 * tracking extension (`area`) that never received a call in a year, a longer range cannot help
 * either: say it is not tracked yet and link to the tracking code.
 */
export function NoDataEmpty({ area }: { area?: string }) {
  const { site, timezone, today, period, setPeriod } = useSite()
  const metric = area ? EXTENSION_METRIC[area] : undefined
  const ever = useStats(
    metric
      ? { site_ids: [site.id], timezone, from: addDays(today, -365), to: today, metrics: [metric] }
      : undefined,
  )
  // Wait for the answer instead of showing the generic state first and swapping it.
  if (metric && ever.isPending) return null
  if (metric && ever.data && !Number(toRecords(ever.data)[0]?.[metric] ?? 0)) {
    return (
      <EmptyState
        title={
          area === 'content' ? t('No content tracked yet') : t('No internal searches tracked yet')
        }
        link={<SetupTrackingLink />}
      />
    )
  }
  const first = site.first_event_at ? ymd(new Date(site.first_event_at), timezone) : undefined
  if (period.to < today && (!first || first > period.to)) {
    const p = firstRunPreset(today)
    return (
      <EmptyState
        title={t('No data for this period')}
        link={
          <button
            type="button"
            onClick={() => setPeriod(p, p.key)}
            className="link hit-area text-fg"
          >
            {t('Include today')}
          </button>
        }
      >
        {first
          ? t('Tracking started {first}, after this range.', { first: formatDay(first) })
          : t('Data so far is from today.')}
      </EmptyState>
    )
  }
  return (
    <EmptyState title={t('No data for this period')}>{t('Try a longer date range.')}</EmptyState>
  )
}

/** Release numbers read in one typeface wherever they show (the Errors and Crashes reports, App › Versions). */
const RELEASE_DIMENSIONS = new Set(['exception_release', 'app_version', 'app_build'])

/** Columns for one dimension + metrics (dimension label from the catalog, URLs middle-truncated). */
export function dimensionColumns(
  dimension: string,
  metrics: string[],
  /** Cards: extra metrics hide only below a 28rem table (a full-width table: 48rem); the dimension keeps room. */
  narrowCard = false,
  /** Headers in the site's nouns (screens on app sites). */
  site?: { kind?: Site['kind'] },
): DataTableColumn<Row>[] {
  return [
    {
      id: dimension,
      header: screenLabel(dimensionName(dimension), site),
      kind: 'dimension',
      value: (r) => dimensionValueLabel(dimension, r[dimension]),
      render: (r) => {
        const text = dimensionValueLabel(dimension, r[dimension])
        if (RELEASE_DIMENSIONS.has(dimension) && r[dimension])
          return <span className="font-mono text-callout">{text}</span>
        return ['page', 'entry_page', 'exit_page', 'url'].includes(dimension)
          ? middleTruncate(text)
          : text
      },
      title: (r) => dimensionValueLabel(dimension, r[dimension]),
      muted: (r) => !r[dimension],
    },
    ...metrics.map<DataTableColumn<Row>>((m, i) => ({
      id: m,
      header: errorMetricLabel(m, site) ?? screenLabel(METRICS[m]?.label ?? m, site),
      kind: 'metric',
      value: (r) => Number(r[m] ?? 0),
      // Percent metrics (bounce rate, interaction rate) arrive as 0–100.
      render: (r) => {
        const unit = METRICS[m]?.unit ?? 'count'
        const v = toFraction(unit, r[m])
        // UX-01: null is "not measured" (§5.13.7: "–" with an sr-only reason), never 0.
        return v === undefined ? <NotMeasured /> : formatMetric(v, unit, 'table')
      },
      // Phones: dimension + 1 metric + share (§5.12).
      className:
        i > 0 ? (narrowCard ? '@max-md/table:hidden' : '@max-3xl/table:hidden') : undefined,
    })),
  ]
}

/** "–" for a value nobody measured (time on page without reports), with the reason for screen readers. */
export function NotMeasured() {
  return (
    <span title={t('Not measured in this period.')}>
      <span aria-hidden="true">–</span>
      <span className="sr-only">{t('Not measured in this period.')}</span>
    </span>
  )
}

/**
 * Overview breakdown card (§5.6): dimension tabs, top 10, share of the period total, row click =
 * filter in place, "Show all" → the area report on that tab. Sized to its rows: the CardGrid row
 * stretches both cards to the taller one, never a fixed 10-row block of empty card.
 */
export function BreakdownCard({
  area: areaId,
  title: cardTitle,
  tabs,
  extraFilters = [],
}: {
  area: string
  title: string
  tabs: string[]
  extraFilters?: NonNullable<Query['filters']>
}) {
  const { site } = useSite()
  const def = areaById(areaId)
  const area = def && screenArea(def, site)
  const title = screenLabel(cardTitle, site)
  const [tab, setTab] = useState(tabs[0] ?? '')
  const metrics = area?.metrics ?? ['visitors']
  return (
    <Card className="@container">
      <Tabs
        value={tab}
        onValueChange={setTab}
        activationMode="automatic"
        className="flex flex-1 flex-col"
      >
        <CardHeader className="flex-wrap gap-y-2">
          <CardTitle>{title}</CardTitle>
          <TabsList
            aria-label={t('{label} breakdown', { label: title })}
            className="md:@max-[34rem]:basis-full"
          >
            {tabs.map((item) => (
              <TabsTrigger key={item} value={item}>
                {area?.tabs.find((x) => x.id === item)?.label ?? dimensionName(item)}
              </TabsTrigger>
            ))}
          </TabsList>
        </CardHeader>
        {tabs.map((item) => (
          // Every trigger's aria-controls needs its panel; only the active one queries.
          <TabsContent
            key={item}
            value={item}
            forceMount
            className="flex flex-1 flex-col data-[state=inactive]:hidden"
          >
            {item === tab && (
              <TopRows
                dimension={item}
                metrics={metrics}
                extraFilters={extraFilters}
                caption={title}
              />
            )}
          </TabsContent>
        ))}
      </Tabs>
      <CardFooter>
        <Link
          to="/sites/$siteId/$area"
          params={(p) => ({ siteId: String(p.siteId), area: areaId })}
          search={(s) => ({
            ...s,
            tab: tab === area?.tabs[0]?.id ? undefined : tab,
            sort: undefined,
          })}
          className="link hit-area inline-flex items-center gap-1 text-body text-fg"
        >
          {t('Show all {label}', {
            label: lower(area?.tabs.find((x) => x.id === tab)?.label ?? ''),
          })}
          <ChevronRight aria-hidden="true" className="size-3.5" />
        </Link>
      </CardFooter>
    </Card>
  )
}

/**
 * UX-16: dimensions with one value per visit (channel, country, device…). Their share is the share of
 * visits, which sums to 100 %; a visitor share counts a visitor in every row they appear in.
 */
const VISIT_DIMENSIONS = new Set([
  'channel',
  'referrer_host',
  'utm_source',
  'utm_medium',
  'utm_campaign',
  'entry_page',
  'country',
  'region',
  'city',
  'device_type',
  'browser',
  'os',
  'language',
  'app_version',
  'app_build',
  'platform',
])

/** A card's top 10 rows of one dimension, row click filters in place (also the App reports). */
export function TopRows({
  dimension,
  metrics,
  extraFilters,
  caption,
  shareOf: shareOfProp,
  labels,
}: {
  dimension: string
  metrics: string[]
  extraFilters: NonNullable<Query['filters']>
  caption: string
  /** The share's base; default visits for visit dimensions, else the first metric. */
  shareOf?: string
  /** Column headers by metric id, e.g. "Affected visitors" on an error group. */
  labels?: Record<string, string>
}) {
  const { base, period, site } = useSite()
  const filters = [...(base.filters ?? []), ...extraFilters]
  const scope = {
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    ...(filters.length ? { filters } : {}),
  }
  const shareOf =
    shareOfProp ?? (VISIT_DIMENSIONS.has(dimension) ? 'visits' : (metrics[0] as string))
  const q = useStats({
    ...scope,
    metrics: metrics.includes(shareOf) ? metrics : [...metrics, shareOf],
    dimensions: [dimension],
    sort: [{ field: metrics[0] as string, desc: true }],
    limit: 10,
    // B8: the period aggregate for share-of-total comes with the rows (no second query).
    totals: true,
  })
  const totalValue = Number(q.data?.totals?.[shareOf] ?? 0)
  const rows = q.data ? toRecords(q.data) : []
  const gestures = useRowGestures(dimension)
  return (
    <DataTable
      caption={`${caption}: ${dimensionName(dimension)}`}
      rows={rows}
      rowId={(r) => String(r[dimension] ?? '')}
      loading={q.isPending}
      error={q.isError ? q.error.message : undefined}
      onRetry={() => q.refetch()}
      share={{ value: (r) => Number(r[shareOf] ?? 0), total: Math.max(1, totalValue) }}
      columns={dimensionColumns(dimension, metrics, true, site).map((c) =>
        labels?.[c.id] ? { ...c, header: labels[c.id] as string } : c,
      )}
      rowActions={gestures.actions}
      onRowActivate={gestures.onRowActivate}
      onRowDetail={gestures.onRowDetail}
      // D14: the header names the base; the overlap footnote is automatic.
      shareBase={lower(errorMetricLabel(shareOf, site) ?? METRICS[shareOf]?.label ?? 'visitors')}
      empty={<NoDataEmpty />}
    />
  )
}
