import { useMemo, useState } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { showLineSymbols, tokensFor } from '@/lib/chart-theme'
import { type Comparability, computeDelta, includesToday } from '@/lib/compare'
import { eachDay, ymd } from '@/lib/dates'
import { formatCount, formatDay, formatDayRange } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { useIsDark } from '@/lib/theme'
import { type AIKind, type AITrafficReport, aiSeries, useAITraffic } from './bots-api'

const KINDS: AIKind[] = ['referrals', 'agents', 'fetches', 'crawlers']

/** Name, unit and explanation of each kind of AI traffic. */
function kindText(k: AIKind) {
  switch (k) {
    case 'referrals':
      return {
        label: t('AI referrals'),
        unit: t('Visits'),
        description: t(
          'Visits that came from a link in ChatGPT, Claude, Perplexity, Gemini, Copilot and other AI assistants.',
        ),
      }
    case 'agents':
      return {
        label: t('AI agent visits'),
        unit: t('Visits'),
        description: t(
          'Visits of AI agents that browse for a person and sign their requests, such as ChatGPT agent.',
        ),
        details: t(
          'Agentic browsers that do not identify themselves look like a person and are counted as people.',
        ),
      }
    case 'fetches':
      return {
        label: t('AI fetches'),
        unit: t('Requests'),
        description: t(
          'Pages an AI assistant fetched because a person asked it, such as ChatGPT-User.',
        ),
        details: t(
          'These bots do not run JavaScript: without server logs or Cloudflare they are not measured.',
        ),
      }
    case 'crawlers':
      return {
        label: t('AI crawler requests'),
        unit: t('Requests'),
        description: t(
          'Requests of crawlers that collect pages for AI training and AI search, such as GPTBot.',
        ),
        details: t(
          'These bots do not run JavaScript: without server logs or Cloudflare they are not measured.',
        ),
      }
  }
}

/** AI traffic: four kinds side by side, one trend, then sources and pages per kind. */
export function AITrafficPage() {
  const { site, period, comparison, timezone, today } = useSite()
  const now = useAITraffic(site.id, period, timezone)
  const before = useAITraffic(site.id, comparison, timezone)
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const comparability: Comparability | undefined = comparison && {
    previousFrom: comparison.from,
    previousTo: comparison.to,
    firstEventDay: site.first_event_at ? ymd(new Date(site.first_event_at), timezone) : undefined,
  }
  const loading = now.isPending || (Boolean(comparison) && before.isPending)
  const total = (r: AITrafficReport | undefined, k: AIKind) => r?.[k].total
  return (
    <>
      <SiteToolbar title={t('AI traffic')} filters={false} />
      <Stack>
        {now.isError ? (
          <Card>
            <EmptyState
              error
              title={t("The AI traffic figures couldn't load.")}
              onRetry={() => now.refetch()}
              details={now.error.message}
            />
          </Card>
        ) : (
          <KpiStrip pressable={false} label={t('AI traffic')}>
            {KINDS.map((k) => {
              const text = kindText(k)
              return (
                <KpiItem
                  key={k}
                  label={text.label}
                  value={formatCount(total(now.data, k), 'kpi')}
                  delta={
                    comparability && before.isSuccess
                      ? computeDelta({
                          current: total(now.data, k),
                          previous: total(before.data, k),
                          unit: 'count',
                          goodDirection: 'up',
                          comparability,
                          inProgress: includesToday(period.to, today),
                        })
                      : undefined
                  }
                  comparisonLabel={comparisonLabel}
                  previousText={formatCount(total(before.data, k))}
                  description={text.description}
                  details={text.details}
                  loading={loading}
                />
              )
            })}
          </KpiStrip>
        )}
        <TrendCard
          report={now.data}
          loading={now.isPending}
          error={now.isError ? now.error.message : undefined}
          onRetry={() => now.refetch()}
        />
        <CardGrid layout="6-6">
          <KindCard kind="referrals" report={now.data} loading={now.isPending} />
          <KindCard kind="agents" report={now.data} loading={now.isPending} />
        </CardGrid>
        <CardGrid layout="6-6">
          <KindCard kind="fetches" report={now.data} loading={now.isPending} />
          <KindCard kind="crawlers" report={now.data} loading={now.isPending} />
        </CardGrid>
      </Stack>
    </>
  )
}

/** One line per kind; visits and requests share the axis but are never added up. */
function TrendCard({
  report,
  loading,
  error,
  onRetry,
}: {
  report?: AITrafficReport
  loading: boolean
  error?: string
  onRetry: () => void
}) {
  const { period } = useSite()
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const days = useMemo(() => eachDay(period), [period])
  const series = useMemo(
    () => KINDS.map((k) => ({ kind: k, values: aiSeries(report?.trend ?? [], days, k) })),
    [report, days],
  )
  const title = t('AI traffic per day')
  const option = useMemo<ChartOption>(() => {
    const tok = tokensFor(dark, contrast)
    return {
      grid: { left: 8, right: 8, top: 28, bottom: 8 },
      // One line with paging on narrow cards; a wrapped legend would run into the plot.
      legend: { show: true, type: 'scroll' },
      tooltip: { trigger: 'axis', valueFormatter: (v) => formatCount(Number(v)) },
      xAxis: { type: 'category', boundaryGap: false, data: days.map((d) => formatDay(d)) },
      yAxis: {
        type: 'value',
        minInterval: 1,
        axisLabel: { formatter: (v: number) => formatCount(v, 'axis') },
      },
      series: series.map((s, i) => {
        const text = kindText(s.kind)
        return {
          name: `${text.label} (${text.unit})`,
          type: 'line' as const,
          data: s.values,
          color: tok.series[i],
          lineStyle: { width: 2 },
          showSymbol: showLineSymbols(s.values),
          symbolSize: 8,
        }
      }),
    }
  }, [series, days, dark, contrast])
  const empty = (report?.trend.length ?? 0) === 0
  return (
    <ChartCard
      title={title}
      loading={loading}
      error={error}
      onRetry={onRetry}
      empty={empty ? <EmptyState title={t('No AI traffic in this period')} /> : undefined}
      chart={
        <Chart
          option={option}
          label={t(
            '{title}: AI referrals, agent visits, AI fetches and AI crawler requests per day',
            { title },
          )}
          pointCount={days.length}
          describePoint={(i) =>
            `${formatDay(days[i] ?? '', 'tooltip')}: ${series
              .map((s) => `${kindText(s.kind).label} ${formatCount(s.values[i] ?? 0)}`)
              .join(', ')}`
          }
          className="h-full"
        />
      }
    />
  )
}

/** Top sources or top pages of one kind. */
function KindCard({
  kind,
  report,
  loading,
}: {
  kind: AIKind
  report?: AITrafficReport
  loading: boolean
}) {
  const { period } = useSite()
  const [view, setView] = useState<'sources' | 'pages'>('sources')
  const text = kindText(kind)
  const g = report?.[kind]
  const range = formatDayRange(period.from, period.to)
  const visits = kind === 'referrals' || kind === 'agents'
  const rows =
    view === 'sources'
      ? (g?.sources ?? []).map((s) => ({ id: s.name, label: s.name, count: s.count }))
      : (g?.pages ?? []).map((p) => ({ id: p.path, label: p.path, count: p.count }))
  const header =
    view === 'pages'
      ? visits
        ? t('Entry page')
        : t('Page')
      : kind === 'referrals'
        ? t('Source')
        : kind === 'agents'
          ? t('Agent')
          : t('Bot')
  return (
    <Card>
      <CardHeader>
        <CardTitle>{text.label}</CardTitle>
        <SegmentedControl
          label={t('View')}
          value={view}
          onValueChange={setView}
          options={[
            { value: 'sources', label: t('Sources') },
            { value: 'pages', label: t('Pages') },
          ]}
        />
      </CardHeader>
      <CardContent className="px-0 pb-0">
        <DataTable
          caption={t('{kind} by {dimension}, {range}', {
            kind: text.label,
            dimension: header,
            range,
          })}
          rows={rows}
          rowId={(r) => r.id}
          loading={loading}
          columns={[
            {
              id: 'label',
              header,
              kind: 'dimension',
              value: (r) => r.label,
              title: (r) => r.label,
            },
            {
              id: 'count',
              header: text.unit,
              kind: 'metric',
              value: (r) => r.count,
              render: (r) => formatCount(r.count),
              emphasis: true,
            },
          ]}
          share={g && g.total > 0 ? { value: (r) => r.count, total: g.total } : undefined}
          shareBase={visits ? t('visits') : t('requests')}
          footnote={g && g.total === 0 ? text.details : undefined}
        />
      </CardContent>
    </Card>
  )
}
