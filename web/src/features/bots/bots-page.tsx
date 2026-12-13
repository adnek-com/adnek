import { useMemo } from 'react'
import { Banner } from '@/components/ui/banner'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { tokensFor } from '@/lib/chart-theme'
import { type Comparability, computeDelta, includesToday } from '@/lib/compare'
import { eachDay, ymd } from '@/lib/dates'
import { formatCount, formatDay, formatDayRange, MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { useIsDark } from '@/lib/theme'
import {
  BOT_CATEGORIES,
  type BotFigures,
  type BotPage,
  categoryLabel,
  SERVER_SOURCES,
  sourceLabel,
  trendSeries,
  useBots,
} from './bots-api'

/** Bots: three headline figures, requests per day by category, then the top bots and pages. */
export function BotsPage() {
  const { site, period, comparison, timezone, today } = useSite()
  const now = useBots(site.id, period, timezone)
  const before = useBots(site.id, comparison, timezone)
  const r = now.data
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const comparability: Comparability | undefined = comparison && {
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay: site.first_event_at ? ymd(new Date(site.first_event_at), timezone) : undefined,
  }
  const delta = (current: number | undefined, previous: number | undefined) =>
    comparability && before.isSuccess
      ? computeDelta({
          current,
          previous,
          unit: 'count',
          goodDirection: 'up',
          comparability,
          inProgress: includesToday(period.to, today),
        })
      : undefined
  const loading = now.isPending || (Boolean(comparison) && before.isPending)
  const serverSide = r?.sources.some((s) => SERVER_SOURCES.includes(s.name)) ?? false
  const kpi = (
    label: string,
    key: 'hits' | 'bots' | 'pages',
    description: string,
    details?: string,
  ) => (
    <KpiItem
      label={label}
      value={formatCount(r?.[key], 'kpi')}
      delta={delta(r?.[key], before.data?.[key])}
      comparisonLabel={comparisonLabel}
      previousText={formatCount(before.data?.[key])}
      description={description}
      details={details}
      loading={loading}
    />
  )

  return (
    <>
      <SiteToolbar title={t('Bots')} filters={false} />
      <Stack>
        {r && !serverSide && (
          <Banner>
            {t(
              'Only bots that run JavaScript reach the tracker. Import your server logs or connect Cloudflare to see every crawler and AI bot.',
            )}
          </Banner>
        )}
        {now.isError ? (
          <Card>
            <EmptyState
              error
              title={t("The bot figures couldn't load.")}
              onRetry={() => now.refetch()}
              details={now.error.message}
            />
          </Card>
        ) : (
          <KpiStrip pressable={false} label={t('Bots')}>
            {kpi(
              t('Bot requests'),
              'hits',
              t('Requests of crawlers, AI bots, link previews, monitors and scripts.'),
              r?.sources.length
                ? t('Sources: {sources}.', {
                    sources: r.sources
                      .map((s) => `${sourceLabel(s.name)} ${formatCount(s.hits)}`)
                      .join(', '),
                  })
                : undefined,
            )}
            {kpi(t('Bots'), 'bots', t('Distinct bots, by the name in their user agent.'))}
            {kpi(t('Pages requested'), 'pages', t('Distinct paths that bots requested.'))}
          </KpiStrip>
        )}
        <TrendCard />
        <CardGrid layout="6-6">
          <Card>
            <CardHeader>
              <CardTitle>{t('Top bots')}</CardTitle>
            </CardHeader>
            <CardContent className="px-0 pb-0">
              <DataTable
                caption={t('Bots by requests, {range}', {
                  range: formatDayRange(period.from, period.to),
                })}
                rows={r?.top_bots ?? []}
                rowId={(b) => `${b.bot}|${b.category}`}
                loading={now.isPending}
                error={now.isError ? now.error.message : undefined}
                onRetry={() => now.refetch()}
                columns={botColumns(timezone)}
              />
            </CardContent>
          </Card>
          <Card>
            <CardHeader>
              <CardTitle>{t('Top pages')}</CardTitle>
            </CardHeader>
            <CardContent className="px-0 pb-0">
              <DataTable
                caption={t('Pages requested by bots, {range}', {
                  range: formatDayRange(period.from, period.to),
                })}
                rows={r?.top_pages ?? []}
                rowId={(p) => p.path}
                loading={now.isPending}
                error={now.isError ? now.error.message : undefined}
                onRetry={() => now.refetch()}
                columns={pageColumns()}
                footnote={t(
                  'Errors are responses with status 400 or higher, known from server logs.',
                )}
              />
            </CardContent>
          </Card>
        </CardGrid>
      </Stack>
    </>
  )
}

/** Requests per day, stacked by category. */
function TrendCard() {
  const { site, period, timezone } = useSite()
  const q = useBots(site.id, period, timezone)
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const days = useMemo(() => eachDay(period), [period])
  const series = useMemo(() => trendSeries(q.data?.trend ?? [], days), [q.data, days])
  const title = t('Requests by category')
  const option = useMemo<ChartOption>(() => {
    const tok = tokensFor(dark, contrast)
    return {
      grid: { left: 8, right: 8, top: 28, bottom: 8 },
      // One line with paging on narrow cards; a wrapped legend would run into the plot.
      legend: { show: true, type: 'scroll' },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        valueFormatter: (v) => formatCount(Number(v)),
      },
      xAxis: { type: 'category', data: days.map((d) => formatDay(d)) },
      yAxis: {
        type: 'value',
        minInterval: 1,
        axisLabel: { formatter: (v: number) => formatCount(v, 'axis') },
      },
      series: series.map((s) => ({
        name: categoryLabel(s.category),
        type: 'bar' as const,
        stack: 'bots',
        data: s.values,
        color:
          tok.series[
            Math.max(0, BOT_CATEGORIES.indexOf(s.category as (typeof BOT_CATEGORIES)[number]))
          ],
      })),
    }
  }, [series, days, dark, contrast])
  return (
    <ChartCard
      title={title}
      loading={q.isPending}
      error={q.isError ? q.error.message : undefined}
      onRetry={() => q.refetch()}
      empty={series.length === 0 ? <EmptyState title={t('No bots in this period')} /> : undefined}
      chart={
        <Chart
          option={option}
          label={t('{title}: bot requests per day by category', { title })}
          pointCount={days.length}
          describePoint={(i) =>
            `${formatDay(days[i] ?? '', 'tooltip')}: ${series
              .map((s) => `${categoryLabel(s.category)} ${formatCount(s.values[i] ?? 0)}`)
              .join(', ')}`
          }
          className="h-full"
        />
      }
    />
  )
}

function botColumns(timezone: string): DataTableColumn<BotFigures>[] {
  return [
    {
      id: 'bot',
      header: t('Bot'),
      kind: 'dimension',
      value: (b) => b.bot,
      render: (b) => b.bot || t('Unnamed bot'),
      title: (b) => b.bot,
      muted: (b) => !b.bot,
    },
    {
      id: 'category',
      header: t('Category'),
      kind: 'dimension',
      value: (b) => categoryLabel(b.category),
      className: 'max-md:hidden',
    },
    {
      id: 'hits',
      header: t('Requests'),
      kind: 'metric',
      value: (b) => b.hits,
      render: (b) => formatCount(b.hits),
      emphasis: true,
    },
    {
      id: 'last_seen',
      header: t('Last seen'),
      kind: 'metric',
      value: (b) => b.last_seen,
      render: (b) =>
        b.last_seen ? formatDay(ymd(new Date(b.last_seen), timezone), 'medium') : MISSING,
      className: 'max-md:hidden',
    },
  ]
}

function pageColumns(): DataTableColumn<BotPage>[] {
  return [
    {
      id: 'path',
      header: t('Page'),
      kind: 'dimension',
      value: (p) => p.path,
      title: (p) => p.path,
    },
    {
      id: 'hits',
      header: t('Requests'),
      kind: 'metric',
      value: (p) => p.hits,
      render: (p) => formatCount(p.hits),
      emphasis: true,
    },
    {
      id: 'bots',
      header: t('Bots'),
      kind: 'metric',
      value: (p) => p.bots,
      render: (p) => formatCount(p.bots),
      className: 'max-md:hidden',
    },
    {
      id: 'errors',
      header: t('Errors'),
      kind: 'metric',
      value: (p) => p.errors,
      render: (p) => formatCount(p.errors),
    },
  ]
}
