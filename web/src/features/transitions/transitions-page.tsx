import { useNavigate, useSearch } from '@tanstack/react-router'
import { ChevronRight, Split } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Card, CardFooter, CardHeader } from '@/components/ui/card'
import { Combobox } from '@/components/ui/combobox'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError, toRecords, useStats } from '@/lib/api/client'
import { screenLabel } from '@/lib/features'
import { formatCount, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useReducedMotion } from '@/lib/media'
import { cn } from '@/lib/utils'
import { NoDataEmpty } from '../report/breakdown'
import { Flow } from './flow'
import { buildSide, nextTrail, type Side, tableRows } from './transitions-model'
import { useTransitions } from './use-transitions'

/** Below this many pageviews the shares get a caution banner (§6). */
const LOW_DATA = 30

/**
 * Behavior › Transitions: the focus page in the centre, where its
 * pageviews came from on the left, where they went next on the right. `page=` is the URL state.
 */
export function TransitionsPage() {
  const { base, period, setSearch, site } = useSite()
  const navigate = useNavigate()
  const page = (useSearch({ strict: false }) as { page?: string }).page
  const reducedMotion = useReducedMotion()
  const [view, setView] = useState<'chart' | 'table'>('chart')
  const [trail, setTrail] = useState<string[]>(() => (page ? [page] : []))
  const direction = useRef<Side | null>(null)
  const stage = useRef<HTMLDivElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)

  const top = useStats({
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    ...(base.filters?.length ? { filters: base.filters } : {}),
    metrics: ['pageviews'],
    dimensions: ['page'],
    sort: [{ field: 'pageviews', desc: true }],
    limit: 100,
  })
  const topPages = useMemo(
    () =>
      (top.data ? toRecords(top.data) : []).map((r) => ({
        page: String(r.page ?? ''),
        pageviews: Number(r.pageviews ?? 0),
      })),
    [top.data],
  )

  // No page in the URL: open on the most viewed page without a history entry (§4).
  useEffect(() => {
    const first = topPages[0]?.page
    if (!page && first)
      navigate({
        to: '.',
        search: ((s: object) => ({ ...s, page: first })) as never,
        replace: true,
      })
  }, [page, topPages, navigate])
  // The trail follows the history: Back to a crumb cuts it, a new page appends (§4 Trail).
  useEffect(() => {
    if (page) setTrail((item) => nextTrail(item, page))
  }, [page])

  const q = useTransitions(page)
  const data = q.data
  const shown = data?.page
  // Focus change: the new content enters from the side the user walked to (§5).
  useEffect(() => {
    const el = stage.current
    if (!el || !shown || typeof el.animate !== 'function') return
    const from = direction.current
    direction.current = null
    if (!from) return
    el.animate(
      reducedMotion
        ? [{ opacity: 0 }, { opacity: 1 }]
        : [
            { opacity: 0, transform: `translateX(${from === 'next' ? 16 : -16}px)` },
            { opacity: 1, transform: 'none' },
          ],
      { duration: reducedMotion ? 100 : 200, easing: 'cubic-bezier(0.2, 0, 0, 1)' },
    )
    heading.current?.focus({ preventScroll: true })
  }, [shown, reducedMotion])

  const focusPage = (p: string, from: Side | null = null) => {
    if (p === page) return
    direction.current = from
    setSearch({ page: p } as never)
  }

  const sides = useMemo(
    () =>
      data
        ? {
            previous: buildSide('previous', data.previous, data.page),
            next: buildSide('next', data.next, data.page),
          }
        : undefined,
    [data],
  )
  const options = useMemo(() => {
    const list = topPages.map((p) => ({
      value: p.page,
      label: p.page,
      hint: `${formatCount(p.pageviews)} pageviews`,
    }))
    if (page && !list.some((o) => o.value === page))
      list.unshift({ value: page, label: page, hint: '' })
    return list
  }, [topPages, page])

  const busy = q.isPlaceholderData || (q.isFetching && !q.isPending)
  const error =
    q.error instanceof ApiError && q.error.status === 429
      ? t('Too many queries right now; try again in a few seconds.')
      : q.error?.message

  let body: React.ReactNode
  if (!page) {
    body = top.isPending ? <FlowSkeleton /> : <NoDataEmpty />
  } else if (q.isPending) {
    body = <FlowSkeleton />
  } else if (error) {
    body = (
      <EmptyState
        error
        title={t("Transitions couldn't load.")}
        className="px-0"
        onRetry={() => q.refetch()}
        details={error}
      />
    )
  } else if (data && sides && data.pageviews === 0) {
    const best = topPages[0]?.page
    body = best ? (
      <EmptyState
        title={t('No pageviews of {middleTruncate} in this period', {
          middleTruncate: middleTruncate(data.page, 40),
        })}
        className="px-0"
        link={
          best !== data.page && (
            <button
              type="button"
              onClick={() => focusPage(best)}
              className="hit-area rounded-sm font-medium text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('Show {middleTruncate}', { middleTruncate: middleTruncate(best, 24) })}
            </button>
          )
        }
      >
        {t('Pick another page or a longer date range.')}
      </EmptyState>
    ) : (
      <NoDataEmpty />
    )
  } else if (data && sides) {
    body = (
      <div
        aria-busy={busy || undefined}
        className={cn('transition-opacity duration-150', busy && 'opacity-60')}
      >
        {data.pageviews < LOW_DATA && (
          <Banner className="mb-3">
            {t('Only {count} pageviews: shares can change a lot with a few visits.', {
              count: data.pageviews,
            })}
          </Banner>
        )}
        <div ref={stage}>
          {view === 'chart' ? (
            <Flow
              ref={heading}
              focus={data.page}
              total={data.pageviews}
              previous={sides.previous}
              next={sides.next}
              onFocusPage={focusPage}
            />
          ) : (
            <>
              <h2 ref={heading} tabIndex={-1} className="sr-only">
                {t('Transitions of {page}, {pageviews} pageviews', {
                  page: data.page,
                  pageviews: formatCount(data.pageviews),
                })}
              </h2>
              <div className="grid gap-6 lg:grid-cols-2">
                <StepTable
                  title={t('Came from')}
                  side="previous"
                  total={data.pageviews}
                  sections={sides.previous}
                  onFocusPage={focusPage}
                />
                <StepTable
                  title={t('Went to')}
                  side="next"
                  total={data.pageviews}
                  sections={sides.next}
                  onFocusPage={focusPage}
                />
              </div>
            </>
          )}
        </div>
      </div>
    )
  }

  return (
    <>
      <SiteToolbar title={t('Transitions')} compare={false} />
      <Card>
        <CardHeader>
          <div className="flex min-w-0 flex-1 basis-[min(18rem,100%)] items-center gap-2">
            <span id="transitions-page-label" className="text-headline text-fg-muted">
              {t('Page')}
            </span>
            <Combobox
              label={t('Focus page')}
              value={page}
              onValueChange={(v) => focusPage(v)}
              options={options}
              placeholder={top.isPending ? t('Loading pages…') : t('Choose a page')}
              searchPlaceholder={screenLabel(t('Search pages…'), site)}
              emptyText={t('No page matches')}
              className="min-w-0 max-w-96 flex-1 shrink"
              aria-describedby="transitions-page-label"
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
        {trail.length > 1 && (
          <nav aria-label={t('Walked path')} className="px-(--card-p) pt-2">
            <ol className="flex flex-wrap items-center gap-1 text-callout text-fg-muted">
              {trail.map((p, i) => (
                <li key={p} className="flex items-center gap-1">
                  {i > 0 && <ChevronRight aria-hidden="true" className="size-3.5 text-fg-subtle" />}
                  {p === page ? (
                    <span aria-current="page" className="font-medium text-fg">
                      {middleTruncate(p, 32)}
                    </span>
                  ) : (
                    <button
                      type="button"
                      onClick={() => focusPage(p, 'previous')}
                      className="hit-area rounded-sm underline decoration-border-input underline-offset-[3px] hover:text-fg hover:decoration-fg"
                      title={p}
                    >
                      {middleTruncate(p, 32)}
                    </button>
                  )}
                </li>
              ))}
            </ol>
          </nav>
        )}
        <div className="flex-1 px-(--card-p) pt-4 pb-(--card-p)">{body}</div>
        <CardFooter className="text-callout font-normal text-fg-muted">
          {t(
            "Each side adds up to the page's pageviews. The next step is the first page, outlink or download after it; custom events are skipped. Filters select visits.",
          )}
        </CardFooter>
      </Card>
    </>
  )
}

function StepTable({
  title,
  side,
  total,
  sections,
  onFocusPage,
}: {
  title: string
  side: Side
  total: number
  sections: ReturnType<typeof buildSide>
  onFocusPage: (page: string, side: Side) => void
}) {
  const rows = tableRows(sections)
  type Row = (typeof rows)[number]
  return (
    <section aria-label={title} className="min-w-0">
      <h3 className="pb-2 text-headline text-fg">{title}</h3>
      <DataTable<Row>
        caption={t('{title}: steps by pageviews', { title })}
        rows={rows}
        rowId={(r) => r.id}
        stickyClassName="top-(--toolbar-h)"
        sort={{ id: 'count', desc: true }}
        share={{ value: (r) => r.count, total: Math.max(1, total) }}
        columns={[
          {
            id: 'step',
            header: t('Step'),
            kind: 'dimension',
            value: (r) => r.step,
            render: (r) => middleTruncate(r.step, 40),
            title: (r) => r.step,
          },
          {
            id: 'type',
            header: t('Type'),
            kind: 'dimension',
            value: (r) => r.type,
            className: 'max-md:hidden',
          },
          {
            id: 'count',
            header: t('Pageviews'),
            kind: 'metric',
            value: (r) => r.count,
            render: (r) => formatCount(r.count),
          },
        ]}
        onRowActivate={(r) => r.page && onFocusPage(r.page, side)}
        rowActions={[
          {
            label: t('Make focus'),
            icon: Split,
            hidden: (r) => !r.page,
            onSelect: (r) => r.page && onFocusPage(r.page, side),
          },
        ]}
        empty={
          <EmptyState title={t('No steps')}>{t('Nothing recorded for this side.')}</EmptyState>
        }
      />
    </section>
  )
}

function FlowSkeleton() {
  return (
    <div aria-busy="true" className="grid grid-cols-[1fr_0.9fr_1fr] gap-6 py-6 max-md:grid-cols-1">
      {[0, 1, 2].map((c) =>
        c === 1 ? (
          <div key={c} className="flex items-center justify-center max-md:hidden">
            <Skeleton className="h-60 w-1.5" />
          </div>
        ) : (
          <div key={c} className="flex flex-col gap-2">
            {[0, 1, 2, 3, 4].map((r) => (
              <Skeleton key={r} className="h-7 w-full" />
            ))}
          </div>
        ),
      )}
    </div>
  )
}
