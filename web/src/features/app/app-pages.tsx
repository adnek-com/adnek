import { Link, useNavigate } from '@tanstack/react-router'
import { useMemo } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { CodeBlock } from '@/components/ui/code-block'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError, toRecords, useStats } from '@/lib/api/client'
import { showLineSymbols, tokensFor } from '@/lib/chart-theme'
import { eachDay, ymd } from '@/lib/dates'
import {
  dimensionValueLabel,
  formatDay,
  formatMetric,
  formatPercent,
  formatRelativeTime,
  MISSING,
} from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { toFraction, useMetricInfo } from '@/lib/metrics'
import { parseSort } from '@/lib/search-params'
import { useIsDark } from '@/lib/theme'
import { NoDataEmpty, TopRows } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import { useCrashGroup } from './app-api'
import { adoption, crashCounts } from './app-model'
import { AppSetup } from './app-setup'

type Row = Record<string, unknown>

/** Versions KPIs: is the app healthy and growing (mobile-apps-ui.md §2). */
const VERSION_KPIS = ['crash_free_visitors', 'installs', 'updates', 'visitors']
// Visitors, not crash-free visits: with app launches as visits the two rates are near-identical (catalog),
// while visitors put the crash count in scale.
const CRASH_KPIS = ['crash_free_visitors', 'crashes', 'exceptions', 'visitors']
/** UX-12: German KPI labels never truncate, also two to a row on a phone; the ⓘ keeps the name. */
const crashFreeLabels = () => ({ crash_free_visitors: t('Crash-free visitors|short') })

/** Before the first event: the setup in place of empty charts. */
function NoAppData() {
  const { site } = useSite()
  return (
    <Card className="w-full max-w-(--set-form)">
      <CardHeader>
        <CardTitle>{t('No app data yet')}</CardTitle>
      </CardHeader>
      <CardContent>
        <AppSetup site={site} />
      </CardContent>
    </Card>
  )
}

/** App › Versions: KPIs, version adoption, then versions and platforms side by side. */
export function VersionsPage() {
  const { site } = useSite()
  return (
    <>
      <SiteToolbar title={t('Versions')} />
      {site.first_event_at ? (
        <Stack>
          <MetricsPanel kpis={VERSION_KPIS} labels={crashFreeLabels()} />
          <AdoptionCard />
          <CardGrid layout="6-6">
            <TopCard
              title={t('Versions')}
              dimension="app_version"
              metrics={['visitors', 'crash_free_visitors']}
            />
            <TopCard
              title={t('Platforms')}
              dimension="platform"
              metrics={['visitors', 'installs']}
            />
          </CardGrid>
        </Stack>
      ) : (
        <NoAppData />
      )}
    </>
  )
}

/** App › Installs & updates: both over time (KPI strip + trend), then by version and platform. */
export function InstallsPage() {
  const { site } = useSite()
  return (
    <>
      <SiteToolbar title={t('Installs & updates')} />
      {site.first_event_at ? (
        <Stack>
          <MetricsPanel kpis={['installs', 'updates']} />
          <CardGrid layout="6-6">
            <TopCard
              title={t('By version')}
              dimension="app_version"
              metrics={['installs', 'updates']}
            />
            <TopCard
              title={t('By platform')}
              dimension="platform"
              metrics={['installs', 'updates']}
            />
          </CardGrid>
        </Stack>
      ) : (
        <NoAppData />
      )}
    </>
  )
}

function TopCard({
  title,
  dimension,
  metrics,
  filters = [],
}: {
  title: string
  dimension: string
  metrics: string[]
  filters?: { dimension: string; op: 'eq'; values: string[] }[]
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <div className="flex flex-1 flex-col pt-3">
        <TopRows dimension={dimension} metrics={metrics} extraFilters={filters} caption={title} />
      </div>
    </Card>
  )
}

const name = (v: string) => dimensionValueLabel('app_version', v)
const pct = (v: unknown) => (v == null ? MISSING : formatPercent(Number(v)))

/** Each top version's share of the day's visitors: how fast a release reaches people. */
function AdoptionCard() {
  const { base, period, timezone } = useSite()
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const q = useStats({
    ...base,
    ...period,
    metrics: ['visitors'],
    dimensions: ['app_version'],
    interval: 'day',
    limit: 10_000,
  })
  const days = useMemo(() => eachDay(period), [period])
  const series = useMemo(
    () => (q.data ? adoption(toRecords(q.data), days, timezone) : []),
    [q.data, days, timezone],
  )
  const title = t('Version adoption')
  const option = useMemo<ChartOption>(() => {
    const tok = tokensFor(dark, contrast)
    return {
      grid: { left: 8, right: 8, top: 28, bottom: 8 },
      legend: { show: true },
      tooltip: { trigger: 'axis', valueFormatter: pct },
      xAxis: { type: 'category', boundaryGap: false, data: days.map((d) => formatDay(d)) },
      yAxis: {
        type: 'value',
        min: 0,
        max: 1,
        // The trend charts' 20-point steps; the automatic ones (0, 30, 60, 90, 100) crowd the top.
        interval: 0.2,
        axisLabel: { formatter: (v: number) => formatPercent(v) },
      },
      series: series.map((s, i) => ({
        name: name(s.version),
        type: 'line' as const,
        data: s.shares,
        color: tok.series[i],
        lineStyle: { width: 2 },
        showSymbol: showLineSymbols(s.shares),
        symbolSize: 8,
        connectNulls: false,
      })),
    }
  }, [series, days, dark, contrast])
  return (
    <ChartCard
      title={title}
      loading={q.isPending}
      error={q.isError ? q.error.message : undefined}
      onRetry={() => q.refetch()}
      empty={series.length === 0 ? <NoDataEmpty /> : undefined}
      chart={
        <Chart
          option={option}
          label={t('{title}: share of visitors per day, top {count} versions', {
            title,
            count: series.length,
          })}
          pointCount={days.length}
          describePoint={(i) =>
            `${formatDay(days[i] ?? '', 'tooltip')}: ${series.map((s) => `${name(s.version)} ${pct(s.shares[i])}`).join(', ')}`
          }
          className="h-full"
        />
      }
    />
  )
}

/** App › Crashes: crash-free KPIs, then every error group (crashes and handled exceptions) of the period. */
export function CrashesPage() {
  const { site, base, period, search, setSearch } = useSite()
  const navigate = useNavigate()
  const info = useMetricInfo()
  const sort = parseSort(search.sort) ?? { id: 'crashes', desc: true }
  const metrics = ['crashes', 'exceptions', 'visitors']
  const q = useStats(
    site.first_event_at
      ? {
          ...base,
          ...period,
          metrics,
          dimensions: ['exception_fingerprint', 'exception_type'],
          sort: [{ field: metrics.includes(sort.id) ? sort.id : 'crashes', desc: sort.desc }],
          limit: 200,
        }
      : undefined,
  )
  const columns: DataTableColumn<Row>[] = [
    {
      id: 'exception_type',
      header: t('Error group'),
      kind: 'dimension',
      value: (r) => String(r.exception_type ?? ''),
      render: (r) => (
        <>
          <span>{dimensionValueLabel('exception_type', r.exception_type)}</span>
          <span className="font-mono text-callout text-fg-subtle">
            {String(r.exception_fingerprint ?? '')}
          </span>
        </>
      ),
      title: (r) => String(r.exception_type ?? ''),
    },
    ...metrics.map<DataTableColumn<Row>>((m, i) => ({
      id: m,
      header: info(m).label,
      kind: 'metric',
      value: (r) => Number(r[m] ?? 0),
      render: (r) => formatMetric(toFraction(info(m).unit, r[m]), info(m).unit, 'table'),
      className: i > 0 ? 'max-md:hidden' : undefined,
    })),
  ]
  return (
    <>
      <SiteToolbar title={t('Crashes')} />
      {site.first_event_at ? (
        <Stack>
          <MetricsPanel kpis={CRASH_KPIS} labels={crashFreeLabels()} />
          <Card>
            <CardHeader>
              <CardTitle>{t('Error groups')}</CardTitle>
            </CardHeader>
            <CardContent className="px-0 pb-0">
              <DataTable
                caption={t('Error groups by crashes')}
                // Events that are no exception form the row without a fingerprint.
                rows={q.data ? toRecords(q.data).filter((r) => r.exception_fingerprint) : []}
                rowId={(r) => String(r.exception_fingerprint ?? '')}
                rowHeight="double"
                loading={q.isPending}
                error={q.isError ? q.error.message : undefined}
                onRetry={() => q.refetch()}
                columns={columns}
                sort={sort}
                onSortChange={(s) =>
                  setSearch({
                    sort:
                      s.id === 'crashes' && s.desc
                        ? undefined
                        : `${s.id}.${s.desc ? 'desc' : 'asc'}`,
                  })
                }
                chevron
                onRowActivate={(r) =>
                  navigate({
                    to: '/sites/$siteId/app/crashes/$fingerprint',
                    params: {
                      siteId: String(site.id),
                      fingerprint: String(r.exception_fingerprint ?? ''),
                    },
                    search: ((s: Record<string, unknown>) => ({ ...s, sort: undefined })) as never,
                  })
                }
                stickyClassName="top-(--toolbar-h)"
                empty={
                  <EmptyState title={t('No crashes in this period')}>
                    {t('Errors the app reports show up here, grouped by cause.')}
                  </EmptyState>
                }
              />
            </CardContent>
          </Card>
        </Stack>
      ) : (
        <NoAppData />
      )}
    </>
  )
}

/** "Dec 12, 2026 · 3 hr. ago" in the site's time zone. */
function seen(iso: string, timezone: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return MISSING
  return `${formatDay(ymd(d, timezone), 'medium')} · ${formatRelativeTime((Date.now() - d.getTime()) / 1000)}`
}

/** App › Crashes › one group: when, how often, which versions, and the latest stack trace. */
export function CrashPage({ fingerprint }: { fingerprint: string }) {
  const { site, base, period, timezone, search } = useSite()
  const info = useMetricInfo()
  const q = useCrashGroup(site.id, fingerprint)
  const g = q.data
  const filter = [{ dimension: 'exception_fingerprint', op: 'eq' as const, values: [fingerprint] }]
  // The group's crashes and handled exceptions in the period (the latest event's fatal flag says only what it was).
  const totals = useStats({
    ...base,
    ...period,
    filters: [...(base.filters ?? []), ...filter],
    metrics: ['crashes', 'exceptions'],
  })
  const counts = totals.data ? crashCounts(toRecords(totals.data)[0]) : undefined
  const count = (n: number | undefined) =>
    n === undefined ? MISSING : formatMetric(n, info('crashes').unit, 'table')
  const back = {
    label: t('Crashes'),
    link: {
      to: '/sites/$siteId/app/crashes',
      params: { siteId: String(site.id) },
      search: { ...search, sort: undefined },
    },
  }
  const title = g?.type || t('Crash group')
  if (q.isError && q.error instanceof ApiError && q.error.status === 404) {
    return (
      <>
        <SiteToolbar title={t('Crash group')} crumbs={[back, { label: fingerprint }]} />
        <EmptyState
          size="page"
          title={t('Crash group not found')}
          action={
            <Link
              to="/sites/$siteId/app/crashes"
              params={{ siteId: String(site.id) }}
              className="font-medium text-fg underline underline-offset-[3px]"
            >
              {t('All crash groups')}
            </Link>
          }
        >
          {t('No error with this fingerprint reached {name}.', { name: site.name })}
        </EmptyState>
      </>
    )
  }
  const facts: [string, React.ReactNode][] = g
    ? [
        [t('Crashes'), count(counts?.crashes)],
        [t('Handled exceptions'), count(counts?.handled)],
        [t('First seen'), seen(g.first_seen, timezone)],
        [t('Last seen'), seen(g.last_seen, timezone)],
        [
          t('Fingerprint'),
          <code key="fp" className="font-mono">
            {g.fingerprint}
          </code>,
        ],
      ]
    : []
  return (
    <>
      <SiteToolbar title={title} crumbs={[back, { label: title }]} />
      <Stack>
        <MetricsPanel kpis={['crashes', 'exceptions', 'visitors']} extraFilters={filter} />
        <CardGrid layout="6-6">
          <Card>
            <CardHeader>
              <CardTitle>{t('Details')}</CardTitle>
            </CardHeader>
            <CardContent>
              {q.isPending ? (
                <Skeleton className="h-40 w-full" />
              ) : q.isError ? (
                <EmptyState
                  error
                  title={t("This crash group couldn't load.")}
                  className="px-0"
                  onRetry={() => q.refetch()}
                  details={q.error.message}
                />
              ) : (
                <dl className="flex flex-col">
                  {g?.message && (
                    <div className="flex flex-col gap-0.5 border-b py-2">
                      <dt className="text-callout text-fg-muted">{t('Message')}</dt>
                      <dd className="text-body break-words text-fg">{g.message}</dd>
                    </div>
                  )}
                  {facts.map(([k, v]) => (
                    <div
                      key={k}
                      className="flex items-baseline justify-between gap-3 border-b py-2 last:border-0"
                    >
                      <dt className="text-callout text-fg-muted">{k}</dt>
                      <dd className="text-body text-fg tabular-nums">{v}</dd>
                    </div>
                  ))}
                </dl>
              )}
            </CardContent>
          </Card>
          <TopCard
            title={t('Versions affected')}
            dimension="app_version"
            metrics={['exceptions', 'crashes', 'visitors']}
            filters={filter}
          />
        </CardGrid>
        {/* A failed load already says so in Details. */}
        {!q.isError && (
          <Card>
            <CardHeader>
              <CardTitle>{t('Stack trace')}</CardTitle>
              {g?.app_version && (
                <span className="text-callout text-fg-muted">
                  {t('Latest sample, version {version}', { version: g.app_version })}
                </span>
              )}
            </CardHeader>
            <CardContent>
              {q.isPending ? (
                <Skeleton className="h-60 w-full" />
              ) : g?.stack ? (
                <CodeBlock
                  code={g.stack}
                  label={t('Copy stack trace')}
                  scrollLabel={t('Stack trace')}
                />
              ) : (
                <EmptyState title={t('No stack trace sent')} className="px-0">
                  {t('Handled exceptions without a stack show only their type and message.')}
                </EmptyState>
              )}
            </CardContent>
          </Card>
        )}
      </Stack>
    </>
  )
}
