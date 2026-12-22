import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Stack } from '@/components/ui/card-grid'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { DialogHeader, DialogTitle, Sheet, SheetContent } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { errorText } from '@/features/iam/api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { SetupTrackingLink } from '@/features/settings/setup-tracking-link'
import { toRecords, useCatalog, useStats } from '@/lib/api/client'
import { ymd } from '@/lib/dates'
import { isAppSite } from '@/lib/features'
import { serializeFilters } from '@/lib/filters'
import { dimensionValueLabel, formatDay, MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMinWidth } from '@/lib/media'
import { parseSort, type SiteSearch } from '@/lib/search-params'
import { MetricsPanel } from '../report/metrics-panel'
import { count, Release, StateLabel } from './error-state'
import {
  type ErrorFilters,
  type ErrorGroup,
  isNew,
  oneLine,
  sourceLabel,
  useErrorGroups,
  validateErrorFilters,
} from './errors-api'

/**
 * The error groups report, one component for both kinds (errors.md §10, D9): apps keep App › Crashes and say
 * "Crashes"/"Crash-free"; websites have Errors next to Performance and say "Unhandled"/"Error-free".
 */
const APP_KPIS = ['crash_free_visitors', 'crashes', 'exceptions', 'visitors']
const WEB_KPIS = ['exceptions', 'crashes', 'crash_free_visits', 'exception_visitors']

/**
 * UX-12: German KPI labels never truncate; the ⓘ keeps the catalog name. Websites' Errors / Unhandled /
 * Error-free visits come from errorMetricLabel (every KPI strip and table of a website).
 */
const kpiLabels = (app: boolean): Record<string, string> | undefined =>
  app ? { crash_free_visitors: t('Crash-free visitors|short') } : undefined

/** Sort ids of the earlier App › Crashes table → the columns of this one. */
const SORT_ALIASES: Record<string, string> = { crashes: 'unhandled', exceptions: 'events' }

/** The values of an exception dimension in the period (release and environment filter options). */
function useDimensionValues(dimension: string, selected?: string): string[] {
  const { base, period } = useSite()
  const q = useStats({
    ...base,
    ...period,
    metrics: ['exceptions'],
    dimensions: [dimension],
    sort: [{ field: 'exceptions', desc: true }],
    limit: 50,
  })
  const values = q.data
    ? toRecords(q.data)
        .map((r) => String(r[dimension] ?? ''))
        .filter(Boolean)
    : []
  return selected && !values.includes(selected) ? [selected, ...values] : values
}

/**
 * The list filters in the card header: source (websites), state, release, environment. Phones get one
 * "Group filters (n)" button (apart from the toolbar's report Filters) that opens them, labelled and full
 * width, in a bottom sheet.
 */
function Filters({
  app,
  filters,
  onChange,
  wide,
}: {
  app: boolean
  filters: ErrorFilters
  onChange: (p: ErrorFilters) => void
  wide: boolean
}) {
  const [open, setOpen] = useState(false)
  const releases = useDimensionValues('exception_release', filters.release)
  const envs = useDimensionValues('exception_env', filters.env)
  const sources = [
    { value: 'any', label: t('All sources') },
    { value: 'browser', label: t('Browser') },
    { value: 'server', label: t('Server') },
  ]
  const selects = [
    {
      key: 'state',
      label: t('State'),
      value: filters.state ?? 'default',
      onChange: (v: string) => onChange({ state: v === 'default' ? undefined : v }),
      options: [
        { value: 'default', label: t('All but ignored') },
        { value: 'open', label: t('Open|state') },
        { value: 'regressed', label: t('Regressed') },
        { value: 'resolved', label: t('Resolved') },
        { value: 'ignored', label: t('Ignored') },
        { value: 'all', label: t('All states') },
      ],
    },
    ...(releases.length > 0
      ? [
          {
            key: 'release',
            label: app ? t('Version') : t('Release'),
            value: filters.release ?? 'any',
            onChange: (v: string) => onChange({ release: v === 'any' ? undefined : v }),
            options: [
              { value: 'any', label: app ? t('All versions') : t('All releases') },
              ...releases.map((r) => ({ value: r, label: r, className: 'font-mono text-callout' })),
            ],
          },
        ]
      : []),
    ...(envs.length > 0
      ? [
          {
            key: 'env',
            label: t('Environment'),
            value: filters.env ?? 'any',
            onChange: (v: string) => onChange({ env: v === 'any' ? undefined : v }),
            options: [
              { value: 'any', label: t('All environments') },
              ...envs.map((e) => ({ value: e, label: e })),
            ],
          },
        ]
      : []),
  ]
  if (!wide) {
    const n = Object.keys(filters).length
    return (
      <>
        <Button size="sm" aria-haspopup="dialog" onClick={() => setOpen(true)}>
          {n ? t('Group filters ({count})', { count: n }) : t('Group filters')}
        </Button>
        <Sheet open={open} onOpenChange={setOpen}>
          <SheetContent side="bottom" aria-describedby={undefined}>
            <DialogHeader>
              <DialogTitle>{t('Group filters')}</DialogTitle>
            </DialogHeader>
            {!app && (
              <Field label={t('Source')}>
                <Select
                  value={filters.source ?? 'any'}
                  onValueChange={(v) => onChange({ source: v === 'any' ? undefined : v })}
                  options={sources}
                />
              </Field>
            )}
            {selects.map((s) => (
              <Field key={s.key} label={s.label}>
                <Select value={s.value} onValueChange={s.onChange} options={s.options} />
              </Field>
            ))}
          </SheetContent>
        </Sheet>
      </>
    )
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      {!app && (
        <SegmentedControl
          label={t('Source')}
          value={filters.source ?? 'any'}
          onValueChange={(v) => onChange({ source: v === 'any' ? undefined : v })}
          options={sources}
        />
      )}
      {selects.map((s) => (
        <div key={s.key} className="w-44">
          <Select
            aria-label={s.label}
            value={s.value}
            onValueChange={s.onChange}
            options={s.options}
          />
        </div>
      ))}
    </div>
  )
}

/**
 * App › Crashes and Errors: the KPIs, then the error groups of the period (listErrorGroups) with source, state,
 * release and environment as URL state. `noData` replaces everything before the first event.
 */
export function ErrorGroupsPage({ noData }: { noData?: React.ReactNode }) {
  const { site, period, search, setSearch, timezone, chips } = useSite()
  const app = isAppSite(site)
  const navigate = useNavigate()
  const raw = useSearch({ strict: false }) as Record<string, unknown>
  const filters = validateErrorFilters(raw)
  const filtered = Object.keys(filters).length > 0
  // The toolbar's filters and segment narrow the list like the KPIs; a visitor-level filter without
  // visits:read answers 403 visitor_data, shown in the table like any failed load.
  const groups = useErrorGroups(
    site.id,
    period,
    filters,
    serializeFilters(chips),
    Boolean(site.first_event_at),
  )
  const catalog = useCatalog()
  // exception_visitors is newer than some servers: the KPI shows once the catalog has it.
  const kpis = app
    ? APP_KPIS
    : WEB_KPIS.filter(
        (m) => m !== 'exception_visitors' || catalog.data?.metrics.some((x) => x.id === m) === true,
      )
  // Apps sort by crashes, websites by events (the captions say so); the column ids of the old App › Crashes
  // (sort=crashes.desc, exceptions.asc) still work.
  const defaultSort = { id: app ? 'unhandled' : 'events', desc: true }
  const parsed = parseSort(search.sort)
  const sort = parsed ? { ...parsed, id: SORT_ALIASES[parsed.id] ?? parsed.id } : defaultSort
  const setFilters = (p: ErrorFilters) => setSearch(p as Partial<SiteSearch>)
  const title = app ? t('Crashes') : t('Errors')
  // The DataTable's breakpoint: below it the groups are list rows.
  const [measure, wide] = useMinWidth<HTMLDivElement>(48)

  const columns: DataTableColumn<ErrorGroup>[] = [
    {
      id: 'type',
      header: app ? t('Error group') : t('Error'),
      kind: 'dimension',
      value: (g) => g.type,
      title: (g) => (g.message ? `${g.type}: ${oneLine(g.message)}` : g.type),
      render: (g) => (
        <span className="flex min-w-0 flex-col">
          <span className="flex min-w-0 items-center gap-2">
            <span className="truncate">{dimensionValueLabel('exception_type', g.type)}</span>
            {isNew(g.first_seen) && (
              <span className="shrink-0 text-callout font-normal text-fg-muted">{t('New')}</span>
            )}
            {/* List rows: the state ends the type line, so the message and the figures get the
                full width (a state beside them cut the release). */}
            {!wide && (
              <span className="ml-auto shrink-0 text-callout font-normal">
                <StateLabel state={g.state} />
              </span>
            )}
          </span>
          <span className="truncate text-callout font-normal text-fg-muted">
            {g.message ? oneLine(g.message) : <span className="font-mono">{g.fingerprint}</span>}
          </span>
        </span>
      ),
    },
    ...(app
      ? []
      : [
          {
            id: 'source',
            header: t('Source'),
            kind: 'metric',
            className: 'w-24 text-left @max-4xl/page:hidden',
            value: (g) => g.source,
            render: (g) => sourceLabel(g.source),
          } satisfies DataTableColumn<ErrorGroup>,
        ]),
    ...(app
      ? [
          {
            id: 'unhandled',
            header: t('Crashes'),
            kind: 'metric',
            value: (g) => g.unhandled,
            render: (g) => count(g.unhandled),
          } satisfies DataTableColumn<ErrorGroup>,
        ]
      : []),
    {
      id: 'events',
      header: app ? t('Exceptions') : t('Events'),
      kind: 'metric',
      value: (g) => g.events,
      render: (g) => count(g.events),
      className: app ? '@max-3xl/page:hidden' : undefined,
    },
    {
      id: 'visitors',
      header: t('Affected visitors'),
      kind: 'metric',
      value: (g) => g.visitors,
      render: (g) => count(g.visitors),
      className: '@max-3xl/page:hidden',
    },
    {
      id: 'first_seen',
      header: t('First seen'),
      kind: 'metric',
      className: 'w-32 @max-4xl/page:hidden',
      value: (g) => Date.parse(g.first_seen),
      render: (g) => formatDay(ymd(new Date(g.first_seen), timezone), 'medium'),
    },
    {
      id: 'last_release',
      header: app ? t('Last version') : t('Last release'),
      kind: 'metric',
      className: 'w-36 text-left @max-4xl/page:hidden',
      value: (g) => g.last_release,
      title: (g) => g.last_release,
      render: (g) =>
        g.last_release ? (
          <span className="truncate font-mono text-callout">{g.last_release}</span>
        ) : (
          <span className="text-fg-subtle">
            {MISSING}
            <span className="sr-only">{t('No release sent')}</span>
          </span>
        ),
    },
    {
      id: 'state',
      header: t('State'),
      kind: 'metric',
      className: 'w-32 text-left',
      value: (g) => ['regressed', 'open', 'resolved', 'ignored'].indexOf(g.state),
      render: (g) => <StateLabel state={g.state} />,
    },
  ]

  if (!site.first_event_at) {
    return (
      <>
        <SiteToolbar title={title} />
        {noData ?? (
          <EmptyState size="page" title={t('No errors yet')} action={<SetupTrackingLink />}>
            {t('Errors your website reports show up here, grouped by cause.')}
          </EmptyState>
        )}
      </>
    )
  }
  return (
    <>
      <SiteToolbar title={title} />
      <Stack>
        <MetricsPanel kpis={kpis} labels={kpiLabels(app)} />
        <Card ref={measure}>
          <CardHeader>
            <CardTitle>{t('Error groups')}</CardTitle>
            <Filters app={app} filters={filters} onChange={setFilters} wide={wide} />
          </CardHeader>
          <CardContent className="px-0 pb-0">
            <DataTable
              caption={app ? t('Error groups by crashes') : t('Error groups by events')}
              rows={groups.data ?? []}
              rowId={(g) => g.fingerprint}
              rowHeight="double"
              loading={groups.isPending}
              error={groups.isError ? errorText(groups.error) : undefined}
              onRetry={() => void groups.refetch()}
              columns={columns}
              sort={sort}
              onSortChange={(s) =>
                setSearch({
                  sort:
                    s.id === defaultSort.id && s.desc
                      ? undefined
                      : `${s.id}.${s.desc ? 'desc' : 'asc'}`,
                })
              }
              chevron
              onRowActivate={(g) =>
                navigate({
                  to: app
                    ? '/sites/$siteId/app/crashes/$fingerprint'
                    : '/sites/$siteId/errors/$fingerprint',
                  params: { siteId: String(site.id), fingerprint: g.fingerprint },
                  search: (s: Record<string, unknown>) => ({ ...s, sort: undefined }),
                })
              }
              listRow={{
                // The type cell already has the message (and the state): the last line has the figures.
                // It wraps between figures instead of cutting the release.
                secondary: (g) => (
                  <span className="whitespace-normal">
                    <span className="whitespace-nowrap">
                      {app
                        ? t('{count} crashes', { count: g.unhandled })
                        : t('{count} events', { count: g.events })}
                    </span>
                    {' · '}
                    <span className="whitespace-nowrap">
                      {t('{count} visitors', { count: g.visitors })}
                    </span>
                    {g.last_release && (
                      <>
                        {' · '}
                        <span className="wrap-anywhere">
                          <Release r={g.last_release} />
                        </span>
                      </>
                    )}
                  </span>
                ),
              }}
              stickyClassName="top-(--toolbar-h)"
              empty={
                filtered ? (
                  <EmptyState title={t('No error groups match')}>
                    {t('Change or clear the filters.')}
                  </EmptyState>
                ) : app ? (
                  <EmptyState title={t('No crashes in this period')}>
                    {t('Errors the app reports show up here, grouped by cause.')}
                  </EmptyState>
                ) : (
                  <EmptyState
                    title={t('No errors in this period')}
                    link={
                      <Link
                        to="/settings/$pane"
                        params={{ pane: 'tracking' }}
                        className="link text-fg"
                      >
                        {t('Error tracking setup')}
                      </Link>
                    }
                  >
                    {t('Errors your website reports show up here, grouped by cause.')}
                  </EmptyState>
                )
              }
            />
          </CardContent>
        </Card>
      </Stack>
    </>
  )
}
