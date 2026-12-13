import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { Card, CardFooter, CardHeader } from '@/components/ui/card'
import { Combobox } from '@/components/ui/combobox'
import { DataTable, type SortState } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError, api, toRecords, unwrap, useStats } from '@/lib/api/client'
import { screenLabel } from '@/lib/features'
import { formatCount, formatPercent, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { NoDataEmpty } from '../report/breakdown'
import { DEFAULT_STEPS, type PathsQuery, pathRows, STEP_OPTIONS } from './paths-model'
import { PathsSankey } from './sankey'

export interface PathsSearch {
  start?: string
  end?: string
  steps?: number
}

type Mode = 'entry' | 'start' | 'end'

/**
 * Behavior › Paths: the page (screen) sequences of the period's visits as a Sankey, from the entry
 * page, from a chosen page (`start=`) or backwards to one (`end=`); `steps=` sets the depth. The
 * top five pages per step are kept, the rest is one "Others" node.
 */
export function PathsPage() {
  const { site, base, period, setSearch, filterError } = useSite()
  const s = useSearch({ strict: false }) as PathsSearch
  const mode: Mode = s.start ? 'start' : s.end ? 'end' : 'entry'
  const page = s.start ?? s.end
  const steps = s.steps ?? DEFAULT_STEPS
  const [view, setView] = useState<'chart' | 'table'>('chart')
  const filters = base.filters?.length ? { filters: base.filters } : {}

  const top = useStats({
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    ...filters,
    metrics: ['pageviews'],
    dimensions: ['page'],
    sort: [{ field: 'pageviews', desc: true }],
    limit: 100,
  })
  const options = useMemo(() => {
    const list = (top.data ? toRecords(top.data) : []).map((r) => ({
      value: String(r.page ?? ''),
      label: String(r.page ?? ''),
      hint: formatCount(Number(r.pageviews ?? 0)),
    }))
    if (page && !list.some((o) => o.value === page))
      list.unshift({ value: page, label: page, hint: '' })
    return list
  }, [top.data, page])

  const body: PathsQuery = {
    ...period,
    timezone: base.timezone,
    steps,
    ...filters,
    ...(mode === 'start' ? { start_page: page } : mode === 'end' ? { end_page: page } : {}),
  }
  const q = useQuery({
    queryKey: ['paths', site.id, body],
    queryFn: () =>
      unwrap(api.POST('/api/v1/sites/{id}/paths', { params: { path: { id: site.id } }, body })),
    enabled: !filterError,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })

  const backward = mode === 'end'
  const noun = (label: string) => screenLabel(label, site)
  const stepLabel = (n: number) =>
    !backward
      ? t('Step {n}', { n })
      : n === 1
        ? noun(t('End page'))
        : t('{count} steps before', { count: n - 1 })
  const pageLabel = (n: { page: string; other: boolean }) => (n.other ? t('Others') : n.page)
  const setMode = (m: Mode) => {
    const p = page ?? options[0]?.value
    setSearch({
      start: m === 'start' ? p : undefined,
      end: m === 'end' ? p : undefined,
    } as never)
  }
  const setPage = (p: string) =>
    setSearch((mode === 'end' ? { end: p } : { start: p, end: undefined }) as never)

  const data = q.data
  const busy = q.isPlaceholderData || (q.isFetching && !q.isPending)
  let content: React.ReactNode
  if (q.isPending) {
    content = <Skeleton className="h-80" />
  } else if (q.isError) {
    content = (
      <EmptyState
        error
        title={t("Paths couldn't load.")}
        className="px-0"
        onRetry={() => q.refetch()}
        details={q.error.message}
      >
        {q.error instanceof ApiError && q.error.status === 429
          ? t('Too many queries right now; try again in a few seconds.')
          : undefined}
      </EmptyState>
    )
  } else if (!data || data.visits === 0) {
    content =
      mode === 'entry' || !page ? (
        // The body already has the card inset.
        <div className="*:px-0">
          <NoDataEmpty />
        </div>
      ) : (
        <EmptyState
          title={t('No visits with {page} in this period', { page: middleTruncate(page, 40) })}
          className="px-0"
        >
          {t('Pick another page or a longer date range.')}
        </EmptyState>
      )
  } else {
    content = (
      <div
        aria-busy={busy || undefined}
        className={cn('transition-opacity duration-150', busy && 'opacity-60')}
      >
        {view === 'chart' ? (
          <PathsSankey
            steps={data.steps}
            backward={backward}
            stepLabel={stepLabel}
            pageLabel={pageLabel}
          />
        ) : (
          <PathsTable
            steps={data.steps}
            total={data.visits}
            backward={backward}
            stepLabel={stepLabel}
            pageLabel={pageLabel}
          />
        )}
      </div>
    )
  }

  return (
    <>
      <SiteToolbar title={t('Paths')} compare={false} />
      <Card>
        <CardHeader className="flex-wrap gap-y-2">
          {/* basis-96: on a narrow card the view switch wraps below instead of squeezing these controls. */}
          <div className="flex min-w-0 flex-1 basis-96 flex-wrap items-center gap-2">
            <SegmentedControl<Mode>
              className="max-w-full overflow-x-auto"
              label={t('Paths start')}
              value={mode}
              onValueChange={setMode}
              options={[
                { value: 'entry', label: noun(t('From the entry page')) },
                { value: 'start', label: noun(t('From a page')) },
                { value: 'end', label: noun(t('To a page')) },
              ]}
            />
            {mode !== 'entry' && (
              <Combobox
                label={noun(t('Page'))}
                value={page}
                onValueChange={setPage}
                options={options}
                placeholder={top.isPending ? t('Loading pages…') : t('Choose a page')}
                searchPlaceholder={noun(t('Search pages…'))}
                emptyText={t('No page matches')}
                className="min-w-0 max-w-80 flex-1 basis-48"
              />
            )}
            <Select
              aria-label={t('Steps')}
              className="w-auto min-w-28"
              value={String(steps)}
              onValueChange={(v) =>
                setSearch({ steps: Number(v) === DEFAULT_STEPS ? undefined : Number(v) } as never)
              }
              options={STEP_OPTIONS.map((n) => ({
                value: String(n),
                label: t('{count} steps', { count: n }),
              }))}
            />
          </div>
          <SegmentedControl
            label={t('View')}
            value={view}
            onValueChange={setView}
            options={[
              { value: 'chart', label: t('Chart') },
              { value: 'table', label: t('Table') },
            ]}
          />
        </CardHeader>
        <div className="flex-1 px-(--card-p) pt-4 pb-(--card-p)">{content}</div>
        <CardFooter className="text-callout font-normal text-fg-muted">
          {t(
            'One path per visit that started in the period; the same page twice in a row counts once and custom events are skipped. The top five pages per step are shown, the rest is Others. Filters select visits.',
          )}
        </CardFooter>
      </Card>
    </>
  )
}

function PathsTable({
  steps,
  total,
  backward,
  stepLabel,
  pageLabel,
}: {
  steps: Parameters<typeof pathRows>[0]
  total: number
  backward: boolean
  stepLabel: (n: number) => string
  pageLabel: (n: { page: string; other: boolean }) => string
}) {
  const rows = pathRows(steps)
  type Row = (typeof rows)[number]
  // Step order first (the sort is stable, so pages stay ranked within a step), not the table's default by visits.
  const [sort, setSort] = useState<SortState>({ id: 'step', desc: false })
  return (
    <DataTable<Row>
      // Full bleed like every card table: the cells bring their own inset.
      className="-mx-(--card-p) w-auto"
      caption={t('Visits per page and step')}
      rows={rows}
      sort={sort}
      onSortChange={setSort}
      rowId={(r) => r.id}
      stickyClassName="top-(--toolbar-h)"
      share={{ value: (r) => r.visits, total: Math.max(1, total) }}
      columns={[
        {
          id: 'step',
          header: t('Step'),
          kind: 'dimension',
          value: (r) => r.step,
          render: (r) => stepLabel(r.step),
        },
        {
          id: 'page',
          header: t('Page'),
          kind: 'dimension',
          value: (r) => pageLabel(r),
          render: (r) => middleTruncate(pageLabel(r), 48),
          title: (r) => pageLabel(r),
        },
        {
          id: 'visits',
          header: t('Visits'),
          kind: 'metric',
          value: (r) => r.visits,
          render: (r) => formatCount(r.visits),
        },
        {
          id: 'drop',
          header: backward ? t('Entered here') : t('Left here'),
          kind: 'metric',
          value: (r) => r.dropOff,
          render: (r) => `${formatCount(r.dropOff)} (${formatPercent(r.rate)})`,
        },
      ]}
    />
  )
}
