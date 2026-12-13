import { useMemo } from 'react'
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { toRecords, useStats } from '@/lib/api/client'
import { isAppSite } from '@/lib/features'
import { formatCount, weekdayName } from '@/lib/format'
import { t } from '@/lib/i18n'
import { MetricsPanel } from '../report/metrics-panel'
import { Heatmap } from './heatmap'
import { useDimensions, valueLabel } from './labels'

const KPIS = ['visits', 'bounce_rate', 'avg_visit_duration', 'views_per_visit']

/**
 * Behavior › Engagement: KPIs + trend, the weekday × hour heatmap, then
 * the visit buckets in catalog order (zero rows kept), scroll depth among them.
 */
export function EngagementPage() {
  const { site } = useSite()
  const app = isAppSite(site) // apps report no scroll depth
  return (
    <>
      <SiteToolbar title={t('Engagement')} />
      <Stack>
        <MetricsPanel kpis={KPIS} />
        <TimeOfDayCard />
        <CardGrid layout={app ? '6-6' : '4-4-4'}>
          <BucketCard
            dimension="visitor_type"
            title={t('New vs returning')}
            column={t('Visitor')}
          />
          <BucketCard dimension="engagement" title={t('Engaged vs bounced')} column={t('Visit')} />
          {/* The deepest scroll per visit; visits without a report (no heartbeat) are left out. */}
          {!app && (
            <BucketCard
              dimension="scroll_depth"
              title={t('Scroll depth')}
              column={t('Deepest scroll')}
            />
          )}
        </CardGrid>
        <CardGrid layout="4-4-4">
          <BucketCard
            dimension="visit_duration"
            title={t('Visit duration')}
            column={t('Duration')}
          />
          <BucketCard
            dimension="visit_actions"
            title={t('Actions per visit')}
            column={t('Actions')}
          />
          <BucketCard dimension="visit_number" title={t('Visit number')} column={t('Visit')} />
        </CardGrid>
      </Stack>
    </>
  )
}

const DAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday']

function TimeOfDayCard() {
  const { base, period, site } = useSite()
  const dims = useDimensions()
  const q = useStats({
    ...base,
    ...period,
    metrics: ['visits'],
    dimensions: ['visit_weekday', 'visit_hour'],
    limit: 200,
  })
  const days = dims.get('visit_weekday')?.values ?? DAYS
  const hours = dims.get('visit_hour')?.values ?? []
  const byKey = useMemo(
    () =>
      new Map(
        (q.data ? toRecords(q.data) : []).map((r) => [
          `${r.visit_weekday}\u0001${r.visit_hour}`,
          Number(r.visits ?? 0),
        ]),
      ),
    [q.data],
  )
  const busiest = [...byKey.entries()].sort((a, b) => b[1] - a[1])[0]
  const title = t('Visits by weekday and hour')
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent>
        {q.isPending ? (
          <Skeleton className="h-50 w-full rounded-lg" />
        ) : byKey.size === 0 ? (
          <EmptyState title={t('No visits in this period')} />
        ) : (
          <Heatmap
            caption={`${title}, ${site.timezone || 'UTC'}`}
            rows={days}
            cols={hours}
            rowLabel={(d) => weekdayName(d, 'short') ?? d}
            colLabel={(h) => valueLabel('visit_hour', h)}
            value={(d, h) => byKey.get(`${d}\u0001${h}`)}
            format={(v) => formatCount(v)}
          />
        )}
      </CardContent>
      {busiest && (
        <CardFooter className="text-caption font-normal text-fg-muted">
          {/* UX-06/07: the weekday in the UI language, one sentence with the time zone. */}
          {t('Busiest: {day} {hour} · times in {timezone}', {
            day: valueLabel('visit_weekday', busiest[0].split('\u0001')[0]),
            hour: valueLabel('visit_hour', busiest[0].split('\u0001')[1]),
            timezone: (site.timezone || 'UTC').replaceAll('_', ' '),
          })}
        </CardFooter>
      )}
    </Card>
  )
}

type Row = { value: string; visits: number }

/** One visit bucket dimension as a table in catalog order, with share bars and zero rows. */
function BucketCard({
  dimension,
  title,
  column,
}: {
  dimension: string
  title: string
  /** The value column's header (the card title already names the dimension). */
  column: string
}) {
  const { base, period } = useSite()
  const dims = useDimensions()
  const q = useStats({
    ...base,
    ...period,
    metrics: ['visits'],
    dimensions: [dimension],
    limit: 100,
  })
  const rows = useMemo<Row[]>(() => {
    const got = new Map(
      (q.data ? toRecords(q.data) : []).map((r) => [String(r[dimension]), Number(r.visits ?? 0)]),
    )
    const order = dims.get(dimension)?.values ?? [...got.keys()]
    return order.map((value) => ({ value, visits: got.get(value) ?? 0 }))
  }, [q.data, dims, dimension])
  // Share of the visits in the buckets: all visits, except for scroll depth (only visits that reported one).
  const total = Math.max(
    1,
    rows.reduce((s, r) => s + r.visits, 0),
  )
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent className="px-0 pb-0">
        <DataTable
          caption={title}
          rows={rows}
          rowId={(r) => r.value}
          loading={q.isPending}
          error={q.isError ? q.error.message : undefined}
          onRetry={() => q.refetch()}
          columns={[
            {
              id: 'value',
              header: column,
              kind: 'dimension',
              sortable: false,
              value: (r) => valueLabel(dimension, r.value),
              muted: (r) => r.visits === 0,
            },
            {
              id: 'visits',
              header: t('Visits'),
              kind: 'metric',
              sortable: false,
              value: (r) => r.visits,
              render: (r) => formatCount(r.visits),
            },
          ]}
          // Catalog order, never by size: the buckets form a distribution.
          sort={{ id: '', desc: false }}
          share={{ value: (r) => r.visits, total }}
          shareBase="visits"
        />
      </CardContent>
    </Card>
  )
}
