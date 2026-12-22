import { useMemo } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { toRecords, useStats } from '@/lib/api/client'
import { showLineSymbols, tokensFor } from '@/lib/chart-theme'
import { eachDay } from '@/lib/dates'
import { dimensionValueLabel, formatDay, formatPercent, MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { useIsDark } from '@/lib/theme'
import { ErrorGroupPage, TopCard } from '../errors/error-group-page'
import { ErrorGroupsPage } from '../errors/error-groups-page'
import { NoDataEmpty } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import { adoption } from './app-model'
import { AppSetup } from './app-setup'

/** Versions KPIs: is the app healthy and growing (mobile-apps-ui.md §2). */
const VERSION_KPIS = ['crash_free_visitors', 'installs', 'updates', 'visitors']
/** UX-12: German KPI labels never truncate, also two to a row on a phone; the ⓘ keeps the name. */
const crashFreeLabels = () => ({ crash_free_visitors: t('Crash-free visitors|short') })
/** Active users: DAU, WAU, MAU and stickiness over the trailing windows (one query: they combine only with each other). */
const ACTIVE_KPIS = ['dau', 'wau', 'mau', 'stickiness']
const activeLabels = () => ({
  dau: t('Daily active users|short'),
  wau: t('Weekly active users|short'),
  mau: t('Monthly active users|short'),
})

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

/** App › Versions: KPIs, version adoption, then versions and platforms, networks and SDKs in two rows. */
export function VersionsPage() {
  const { site } = useSite()
  return (
    <>
      <SiteToolbar title={t('Versions')} />
      {site.first_event_at ? (
        <Stack>
          <MetricsPanel kpis={VERSION_KPIS} labels={crashFreeLabels()} />
          <MetricsPanel kpis={ACTIVE_KPIS} labels={activeLabels()} />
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
          <CardGrid layout="6-6">
            <TopCard
              title={t('Networks')}
              dimension="network_type"
              metrics={['visitors', 'crash_free_visitors']}
            />
            <TopCard
              title={t('SDKs')}
              dimension="sdk"
              metrics={['visitors', 'crash_free_visitors']}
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

/** App › Crashes: the shared error groups report in the app's words (errors.md D9). */
export function CrashesPage() {
  return <ErrorGroupsPage noData={<NoAppData />} />
}

/** App › Crashes › one group. */
export function CrashPage({ fingerprint }: { fingerprint: string }) {
  return <ErrorGroupPage fingerprint={fingerprint} />
}
