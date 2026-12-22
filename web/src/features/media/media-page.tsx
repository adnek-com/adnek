import type { Crumb } from '@/components/layout/toolbar'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { KpiItem, KpiStrip } from '@/components/ui/kpi-strip'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { formatCount, formatDayRange, formatDuration, formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { toFraction } from '@/lib/metrics'
import { type MediaRow, mediaLabel, progressSteps, useMedia } from './media-api'

const fraction = (p: unknown) => toFraction('percent', p)

export interface MediaSearch {
  media?: string
}

/** Behavior › Media: every video and audio with its plays and completion; `media` opens one with its drop-off. */
export function MediaPage({ media }: MediaSearch) {
  return media ? <MediaDetail key={media} media={media} /> : <MediaList />
}

function MediaList() {
  const { site, period, timezone, setSearch } = useSite()
  const q = useMedia(site.id, period, timezone)
  const count = (
    id: 'impressions' | 'plays',
    header: string,
    hide: boolean,
  ): DataTableColumn<MediaRow> => ({
    id,
    header,
    kind: 'metric',
    value: (r) => r[id],
    render: (r) => formatCount(r[id]),
    className: hide ? '@max-3xl/table:hidden' : undefined,
  })
  const columns: DataTableColumn<MediaRow>[] = [
    {
      id: 'media',
      header: t('Media'),
      kind: 'dimension',
      value: (r) => mediaLabel(r),
      render: (r) => (
        <>
          <span>{mediaLabel(r)}</span>
          <span className="text-callout text-fg-subtle">{r.media}</span>
        </>
      ),
      title: (r) => r.media,
    },
    { ...count('impressions', t('Impressions'), false), emphasis: true },
    count('plays', t('Plays'), true),
    {
      id: 'play_rate',
      header: t('Play rate'),
      kind: 'metric',
      value: (r) => r.play_rate ?? -1,
      render: (r) => formatPercent(fraction(r.play_rate)),
      className: '@max-3xl/table:hidden',
    },
    {
      id: 'completion_rate',
      header: t('Completion rate'),
      kind: 'metric',
      value: (r) => r.completion_rate ?? -1,
      render: (r) => formatPercent(fraction(r.completion_rate)),
      className: '@max-3xl/table:hidden',
    },
    {
      id: 'avg_watch_seconds',
      header: t('Avg. time watched'),
      kind: 'metric',
      value: (r) => r.avg_watch_seconds ?? -1,
      render: (r) => formatDuration(r.avg_watch_seconds),
      className: '@max-3xl/table:hidden',
    },
    {
      id: 'watch_seconds',
      header: t('Watch time'),
      kind: 'metric',
      value: (r) => r.watch_seconds,
      render: (r) => formatDuration(r.watch_seconds),
      className: '@max-3xl/table:hidden',
    },
  ]
  return (
    <>
      <SiteToolbar title={t('Media')} compare={false} filters={false} />
      <Card>
        <CardHeader>
          <CardTitle>{t('Videos and audio')}</CardTitle>
        </CardHeader>
        <CardContent className="px-0 pb-0">
          <DataTable
            caption={t('Media by impressions, {range}', {
              range: formatDayRange(period.from, period.to),
            })}
            rows={q.data?.media ?? []}
            rowId={(r) => r.media}
            rowHeight="double"
            loading={q.isPending}
            error={q.isError ? q.error.message : undefined}
            onRetry={() => q.refetch()}
            columns={columns}
            chevron
            onRowActivate={(r) => setSearch({ media: r.media })}
            empty={
              <EmptyState title={t('No media in this period')}>
                {t(
                  'Videos, audio and YouTube or Vimeo embeds count once seen on a page with the snippet’s data-media attribute.',
                )}
              </EmptyState>
            }
          />
        </CardContent>
      </Card>
    </>
  )
}

function MediaDetail({ media }: { media: string }) {
  const { site, period, timezone, search } = useSite()
  const q = useMedia(site.id, period, timezone, media)
  const row = q.data?.media[0]
  const loading = q.isPending
  const name = row ? mediaLabel(row) : mediaLabel({ title: '', media })
  const back: Crumb = {
    label: t('Media'),
    link: {
      to: '/sites/$siteId/media',
      params: { siteId: String(site.id) },
      search: { ...search, media: undefined },
    },
  }
  const steps = row ? progressSteps(row) : []
  return (
    <>
      <SiteToolbar title={name} crumbs={[back, { label: name }]} compare={false} filters={false} />
      {!row && !loading && !q.isError ? (
        <EmptyState size="page" title={t('This media had no impressions in this period')}>
          {t('Pick another range, or go back to all media.')}
        </EmptyState>
      ) : (
        <Stack>
          <KpiStrip pressable={false} label={t('Media')}>
            <KpiItem
              label={t('Impressions')}
              value={formatCount(row?.impressions, 'kpi')}
              comparisonLabel=""
              description={t('Page loads on which it was at least half in view or played.')}
              loading={loading}
            />
            <KpiItem
              label={t('Play rate')}
              value={formatPercent(fraction(row?.play_rate))}
              comparisonLabel=""
              description={t('Impressions that led to a play.')}
              loading={loading}
            />
            <KpiItem
              label={t('Completion rate')}
              value={formatPercent(fraction(row?.completion_rate))}
              comparisonLabel=""
              description={t('Plays that reached the end.')}
              loading={loading}
            />
            <KpiItem
              label={t('Avg. time watched')}
              value={formatDuration(row?.avg_watch_seconds)}
              comparisonLabel=""
              description={t('Time watched or listened per play; skipped parts do not count.')}
              loading={loading}
            />
          </KpiStrip>
          <Card>
            <CardHeader>
              <CardTitle>{t('Drop-off by progress')}</CardTitle>
            </CardHeader>
            <CardContent className="px-0 pb-0">
              <DataTable
                caption={t('Plays of {media} by progress', { media: name })}
                rows={steps}
                rowId={(r) => r.id}
                share={{ value: (r) => r.count, total: row?.plays ?? 0 }}
                shareBase={t('plays')}
                steps
                loading={loading}
                error={q.isError ? q.error.message : undefined}
                onRetry={() => q.refetch()}
                columns={[
                  {
                    id: 'label',
                    header: t('Progress'),
                    kind: 'dimension',
                    value: (r) => r.label,
                    sortable: false,
                  },
                  {
                    id: 'count',
                    header: t('Plays'),
                    kind: 'metric',
                    value: (r) => r.count,
                    render: (r) => formatCount(r.count),
                    emphasis: true,
                    sortable: false,
                  },
                ]}
                footnote={t('Length {length} · total time watched {total}', {
                  length: formatDuration(row?.length_seconds || undefined),
                  total: formatDuration(row?.watch_seconds),
                })}
              />
            </CardContent>
          </Card>
        </Stack>
      )}
    </>
  )
}
