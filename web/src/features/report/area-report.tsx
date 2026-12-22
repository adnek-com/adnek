import { lazy, Suspense, useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, TableSearch } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toRecords, useStats } from '@/lib/api/client'
import type { Area } from '@/lib/areas'
import { dimensionName, METRICS, SCOPED_TOTAL } from '@/lib/areas'
import { hasFeature, isAppSite, screenArea, screenLabel } from '@/lib/features'
import { formatMetric } from '@/lib/format'
import { lower, t } from '@/lib/i18n'
import { toFraction } from '@/lib/metrics'
import { parseSort } from '@/lib/search-params'
import { fileStem, type PageExport } from '../export/export'
import { UserIdsEmpty } from '../tracking/drops'
import { dimensionColumns, NoDataEmpty } from './breakdown'
import { MetricsPanel } from './metrics-panel'
import { useRowGestures } from './row-actions'
import { useSite } from './site-context'
import { SiteToolbar } from './site-toolbar'

const PAGE = 50
// Lazy chunk: the ECharts map series and geometry load only on the Locations report.
const LocationsMap = lazy(() => import('./locations-map'))

/** §5.6 area report: toolbar → filters → KPI strip → chart → one full-width table with tabs. */
export function AreaReport({ area: areaDef }: { area: Area }) {
  const { base, period, comparison, search, setSearch, site } = useSite()
  const area = screenArea(areaDef, site)
  const f = search.f
  const tab = area.tabs.some((item) => item.id === search.tab)
    ? (search.tab as string)
    : (area.tabs[0]?.id ?? '')
  const tabDef = area.tabs.find((item) => item.id === tab)
  // Scroll depth is reported only by websites with the Behavior feature (the snippet's heartbeat).
  const metrics = (tabDef?.metrics ?? area.metrics).filter(
    (m) => m !== 'avg_scroll_depth' || (hasFeature(site, 'behavior') && !isAppSite(site)),
  )
  // The dimension the tab queries (Exit pages: page rows with exits).
  const dim = tabDef?.dimension ?? tab
  // m15: the table sorts by the pressed KPI's metric when it is a column (Pages: pageviews).
  const kpiDefault =
    area.headline.kind === 'count' && area.kpis.includes(area.headline.metric)
      ? area.headline.metric
      : area.kpis[0]
  const pressed = area.kpis.includes(search.metric ?? '') ? search.metric : kpiDefault
  const defaultSort = pressed && metrics.includes(pressed) ? pressed : (metrics[0] as string)
  const sort = parseSort(search.sort) ?? { id: defaultSort, desc: true }
  const [text, setText] = useState('')
  const [term, setTerm] = useState('')
  useEffect(() => {
    const item = setTimeout(() => setTerm(text.trim()), 250)
    return () => clearTimeout(item)
  }, [text])
  // "Show more" holds for one query: another tab, search or filter starts at the first page at once.
  const paging = `${tab}|${term}|${f}`
  const [more, setMore] = useState({ paging, limit: PAGE })
  const limit = more.paging === paging ? more.limit : PAGE

  const filters = [
    ...(base.filters ?? []),
    ...(term ? [{ dimension: dim, op: 'contains' as const, values: [term] }] : []),
  ]
  const scope = { site_ids: base.site_ids, timezone: base.timezone, ...period }
  const table = {
    ...scope,
    ...(filters.length ? { filters } : {}),
    metrics,
    dimensions: [dim],
    sort: [{ field: sort.id === dim ? (metrics[0] as string) : sort.id, desc: sort.desc }],
  }
  const q = useStats({
    ...table,
    limit: limit + 1,
    // B8: totals row and share-of-total come with the rows (no second aggregate query). While the
    // table search is active they cover the matching rows only, so the totals row hides then.
    totals: true,
  })
  const totalRow = q.data?.totals
  const all = q.data ? toRecords(q.data) : []
  const rows = all.slice(0, limit)
  const gestures = useRowGestures(dim)
  const tabLabel = tabDef?.label ?? screenLabel(dimensionName(tab), site)

  // distribution.md §2: the table's own query, every row; the PDF prints KPIs, the pressed KPI's
  // trend and the table's top 50.
  const exports: PageExport = {
    name: fileStem('adnek', site.domain, area.id, tab, period.from, period.to),
    query: table,
    pdf: {
      siteId: site.id,
      request: () => ({
        title: `${area.label} · ${site.name}`,
        ...period,
        ...(filters.length ? { filters } : {}),
        ...(comparison ? { compare_from: comparison.from, compare_to: comparison.to } : {}),
        blocks: [
          { kind: 'kpis', metrics: area.kpis.slice(0, 8) },
          { kind: 'chart', metrics: [pressed ?? (metrics[0] as string)] },
          { kind: 'top', metrics: metrics.slice(0, 8), dimension: dim, limit: 50, title: tabLabel },
        ],
      }),
    },
  }

  // D18: the tabs are the card's heading; a lone tab names the table only when it adds something.
  const lone = area.tabs.length === 1 && tabLabel !== area.label ? tabLabel : undefined
  const metricLabel = lower(screenLabel(METRICS[metrics[0] as string]?.label ?? 'visitors', site))
  return (
    <>
      <SiteToolbar title={area.label} exports={exports} />
      <Stack>
        <MetricsPanel
          kpis={area.kpis}
          defaultMetric={area.headline.kind === 'count' ? area.headline.metric : undefined}
        />
        {/* D5: Locations = map `12`, then the table `12` (no side-by-side heights to match). */}
        {area.id === 'locations' && (
          <Suspense fallback={<Skeleton className="h-[30rem] w-full rounded-lg" />}>
            <LocationsMap kpis={area.kpis} />
          </Suspense>
        )}
        <Tabs
          value={tab}
          onValueChange={(item) =>
            setSearch({ tab: item === area.tabs[0]?.id ? undefined : item, sort: undefined })
          }
          activationMode="automatic"
        >
          <Card>
            <CardHeader>
              {area.tabs.length > 1 ? (
                <TabsList aria-label={t('{label} breakdown', { label: area.label })}>
                  {area.tabs.map((item) => (
                    <TabsTrigger key={item.id} value={item.id}>
                      {item.label}
                    </TabsTrigger>
                  ))}
                </TabsList>
              ) : (
                lone && <CardTitle>{lone}</CardTitle>
              )}
              <TableSearch
                value={text}
                onChange={setText}
                placeholder={t('Search {tabLabel}…', { tabLabel: lower(tabLabel) })}
                // Stays while a search is active, even when it narrows the rows below 10.
                rowCount={text || term ? Number.POSITIVE_INFINITY : all.length}
              />
            </CardHeader>
            <TabsContent value={tab} forceMount>
              <CardContent className="px-0 pb-0">
                <DataTable
                  caption={`${area.label}: ${tabLabel}`}
                  rows={rows}
                  rowId={(r) => String(r[dim] ?? '')}
                  loading={q.isPending}
                  error={q.isError ? q.error.message : undefined}
                  onRetry={() => q.refetch()}
                  columns={dimensionColumns(dim, metrics, false, site)}
                  share={{
                    value: (r) => Number(r[metrics[0] as string] ?? 0),
                    total: Math.max(1, Number(totalRow?.[metrics[0] as string] ?? 0)),
                  }}
                  shareBase={metricLabel}
                  totals={
                    totalRow && !term
                      ? {
                          ...(SCOPED_TOTAL[dim] && { [dim]: screenLabel(SCOPED_TOTAL[dim], site) }),
                          ...Object.fromEntries(
                            metrics.map((m) => [
                              m,
                              formatMetric(
                                toFraction(METRICS[m]?.unit ?? 'count', totalRow[m]),
                                METRICS[m]?.unit ?? 'count',
                                'table',
                              ),
                            ]),
                          ),
                        }
                      : undefined
                  }
                  sort={sort}
                  onSortChange={(s) =>
                    setSearch({
                      sort:
                        s.id === defaultSort && s.desc
                          ? undefined
                          : `${s.id}.${s.desc ? 'desc' : 'asc'}`,
                    })
                  }
                  stickyClassName="top-(--toolbar-h)"
                  rowActions={gestures.actions}
                  onRowActivate={gestures.onRowActivate}
                  onRowDetail={gestures.onRowDetail}
                  empty={
                    term ? (
                      <EmptyState title={t('Nothing matches “{term}”', { term })}>
                        {t('Try another search.')}
                      </EmptyState>
                    ) : area.id === 'users' ? (
                      <UserIdsEmpty siteId={site.id} />
                    ) : (
                      <NoDataEmpty area={area.id} />
                    )
                  }
                />
                {all.length > limit && (
                  <div className="flex justify-center border-t p-3">
                    <Button onClick={() => setMore({ paging, limit: limit + PAGE })}>
                      {t('Load {PAGE} more', { PAGE })}
                    </Button>
                  </div>
                )}
              </CardContent>
            </TabsContent>
            {area.tabs
              .filter((item) => item.id !== tab)
              .map((item) => (
                // Panels for the other triggers (aria-controls); empty until chosen.
                <TabsContent key={item.id} value={item.id} forceMount hidden />
              ))}
          </Card>
        </Tabs>
        <p className="sr-only" aria-live="polite">
          {q.isSuccess
            ? t('{count} {label} shown', { count: rows.length, label: lower(tabLabel) })
            : ''}
        </p>
      </Stack>
    </>
  )
}
