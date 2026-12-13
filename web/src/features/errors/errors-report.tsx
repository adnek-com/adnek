import { Link, useNavigate, useRouterState, useSearch } from '@tanstack/react-router'
import { Check, Copy, EyeOff, Link2, MoreHorizontal, RotateCcw } from 'lucide-react'
import { type FormEvent, useId, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button, IconButton } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { CodeBlock } from '@/components/ui/code-block'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { NavItem } from '@/components/ui/nav-item'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { useCrashGroup } from '@/features/app/app-api'
import { crashCounts } from '@/features/app/app-model'
import { errorText, useCan } from '@/features/iam/api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError, type Query, toRecords, useCatalog, useStats } from '@/lib/api/client'
import { copyText } from '@/lib/clipboard'
import { ymd } from '@/lib/dates'
import { isAppSite } from '@/lib/features'
import { serializeFilters } from '@/lib/filters'
import {
  dimensionValueLabel,
  formatDay,
  formatMetric,
  formatRelativeTime,
  MISSING,
} from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { parseSort, type SiteSearch } from '@/lib/search-params'
import { cn } from '@/lib/utils'
import { TopRows } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import {
  type ErrorFilters,
  type ErrorGroup,
  type ExceptionGroup,
  errorMarkdown,
  ignoreUntil,
  isNew,
  oneLine,
  type StateChange,
  sourceLabel,
  stateLabel,
  useErrorGroups,
  useSetErrorState,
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

/** Carries range, comparison and filter chips; drops per-page state. */
const carry = (s: Record<string, unknown>) => ({ ...s, sort: undefined, metric: undefined })

const count = (n: number | undefined) =>
  n === undefined ? MISSING : formatMetric(n, 'count', 'table')

/** "Dec 12, 2026 · 3 hr. ago" in the site's time zone. */
function seen(iso: string, timezone: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return MISSING
  return `${formatDay(ymd(d, timezone), 'medium')} · ${formatRelativeTime((Date.now() - d.getTime()) / 1000)}`
}

/** A group's state with an icon and a word (never colour alone); open, the norm, is a plain word. */
export function StateLabel({ state }: { state: string }) {
  if (state === 'regressed')
    return (
      <Badge variant="warning" className="inline-flex items-center gap-1">
        <RotateCcw aria-hidden="true" className="size-3" />
        {stateLabel(state)}
      </Badge>
    )
  const Icon = state === 'resolved' ? Check : state === 'ignored' ? EyeOff : undefined
  return (
    <span className="inline-flex items-center gap-1 text-fg-muted">
      {Icon && <Icon aria-hidden="true" className="size-3.5" />}
      {stateLabel(state)}
    </span>
  )
}

/** Behavior › Errors in the ledger, next to Performance (websites with the errors feature). */
export function ErrorsNavItem({ siteId, page }: { siteId: number; page: boolean }) {
  const current = useRouterState({
    select: (s) => /^\/sites\/\d+\/errors/.test(s.location.pathname),
  })
  return (
    <NavItem
      label={t('Errors')}
      current={current}
      page={page}
      description={t('Browser and server errors, grouped by cause')}
      render={(p) => (
        <Link
          to="/sites/$siteId/errors"
          params={{ siteId: String(siteId) }}
          search={carry as never}
          {...p}
        />
      )}
    />
  )
}

/** A breakdown card of the detail page (TopRows with the group filter). */
export function TopCard({
  title,
  dimension,
  metrics,
  filters = [],
  shareOf,
  labels,
}: {
  title: string
  dimension: string
  metrics: string[]
  filters?: NonNullable<Query['filters']>
  shareOf?: string
  labels?: Record<string, string>
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <div className="flex flex-1 flex-col pt-3">
        <TopRows
          dimension={dimension}
          metrics={metrics}
          extraFilters={filters}
          caption={title}
          shareOf={shareOf}
          labels={labels}
        />
      </div>
    </Card>
  )
}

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
}: {
  app: boolean
  filters: ErrorFilters
  onChange: (p: ErrorFilters) => void
}) {
  const wide = useMediaQuery('(min-width: 768px)')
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
  const wide = useMediaQuery('(min-width: 768px)')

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
            className: 'w-24 text-left max-lg:hidden',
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
      className: app ? 'max-md:hidden' : undefined,
    },
    {
      id: 'visitors',
      header: t('Affected visitors'),
      kind: 'metric',
      value: (g) => g.visitors,
      render: (g) => count(g.visitors),
      className: 'max-md:hidden',
    },
    {
      id: 'first_seen',
      header: t('First seen'),
      kind: 'metric',
      className: 'w-32 max-lg:hidden',
      value: (g) => Date.parse(g.first_seen),
      render: (g) => formatDay(ymd(new Date(g.first_seen), timezone), 'medium'),
    },
    {
      id: 'last_release',
      header: app ? t('Last version') : t('Last release'),
      kind: 'metric',
      className: 'w-36 text-left max-lg:hidden',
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
          <EmptyState
            size="page"
            title={t('No errors yet')}
            action={
              <Link
                to="/settings/$pane"
                params={{ pane: 'tracking' }}
                className="font-medium text-fg underline underline-offset-[3px]"
              >
                {t('Set up tracking')}
              </Link>
            }
          >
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
        <Card>
          <CardHeader>
            <CardTitle>{t('Error groups')}</CardTitle>
            <Filters app={app} filters={filters} onChange={setFilters} />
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
                  search: ((s: Record<string, unknown>) => ({ ...s, sort: undefined })) as never,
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
                        className="font-medium text-fg underline underline-offset-[3px]"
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

/**
 * One error group: KPIs and chart with the group filter, details and state, releases (versions in apps), pages
 * and browsers (websites), and the latest stack sample. Resolve, ignore and reopen need annotations:write.
 */
export function ErrorGroupPage({ fingerprint }: { fingerprint: string }) {
  const { site, base, period, timezone } = useSite()
  const app = isAppSite(site)
  const raw = useSearch({ strict: false }) as Record<string, unknown>
  const q = useCrashGroup(site.id, fingerprint)
  const g = q.data
  const wide = useMediaQuery('(min-width: 768px)')
  const filter = [{ dimension: 'exception_fingerprint', op: 'eq' as const, values: [fingerprint] }]
  // The group's unhandled and handled exceptions in the period.
  const totals = useStats({
    ...base,
    ...period,
    filters: [...(base.filters ?? []), ...filter],
    metrics: ['crashes', 'exceptions'],
  })
  const counts = totals.data ? crashCounts(toRecords(totals.data)[0]) : undefined
  // Affected visitors: the visitors who hit this error (exception_visitors, once the server has it), and
  // every breakdown's share of the group's errors, never of visits (a browser with 26 of 27 errors is 96 %).
  const catalog = useCatalog()
  const affected = catalog.data?.metrics.some((m) => m.id === 'exception_visitors')
    ? 'exception_visitors'
    : 'visitors'
  const affectedLabel = { [affected]: t('Affected visitors') }
  const breakdown = { filters: filter, shareOf: 'exceptions', labels: affectedLabel }
  const listName = app ? t('Crashes') : t('Errors')
  const back = {
    label: listName,
    link: {
      to: app ? '/sites/$siteId/app/crashes' : '/sites/$siteId/errors',
      params: { siteId: String(site.id) },
      search: { ...raw, sort: undefined },
    },
  }
  const groupName = app ? t('Crash group') : t('Error group')
  const title = g?.type || groupName
  if (q.isError && q.error instanceof ApiError && q.error.status === 404) {
    return (
      <>
        <SiteToolbar title={groupName} crumbs={[back, { label: fingerprint }]} />
        <EmptyState
          size="page"
          title={app ? t('Crash group not found') : t('Error group not found')}
          action={
            <Link
              to={back.link.to}
              params={back.link.params}
              className="font-medium text-fg underline underline-offset-[3px]"
            >
              {app ? t('All crash groups') : t('All error groups')}
            </Link>
          }
        >
          {t('No error with this fingerprint reached {name}.', { name: site.name })}
        </EmptyState>
      </>
    )
  }
  const seenIn = (iso: string, r: string) => (
    <>
      {seen(iso, timezone)}
      {r && (
        <>
          {' · '}
          <Release r={r} />
        </>
      )}
    </>
  )
  const facts: [string, React.ReactNode][] = g
    ? [
        [t('State'), <GroupState key="state" g={g} timezone={timezone} />],
        ...(app ? [] : [[t('Source'), sourceLabel(g.source)] as [string, string]]),
        [app ? t('Crashes') : t('Unhandled'), count(counts?.crashes)],
        [app ? t('Handled exceptions') : t('Handled'), count(counts?.handled)],
        [t('First seen'), seenIn(g.first_seen, g.first_release)],
        [t('Last seen'), seenIn(g.last_seen, g.last_release)],
        ...(g.env ? [[t('Environment'), g.env] as [string, string]] : []),
        ...(g.route
          ? [
              [
                t('Route'),
                <code key="route" className="font-mono">
                  {g.route}
                </code>,
              ] as [string, React.ReactNode],
            ]
          : []),
        [
          t('Fingerprint'),
          <code key="fp" className="font-mono">
            {g.fingerprint}
          </code>,
        ],
      ]
    : []
  const sample = app
    ? g?.app_version &&
      tr('Latest sample, version {version}', { version: <Release r={g.app_version} /> })
    : g?.release && tr('Latest sample, release {release}', { release: <Release r={g.release} /> })
  return (
    <>
      <SiteToolbar
        title={title}
        crumbs={[back, { label: title }]}
        actions={g && <GroupActions g={g} wide={wide} />}
        // Phones: Share moves into the group's ⋯ menu.
        share={wide}
        stack
      />
      <Stack>
        <MetricsPanel
          kpis={app ? ['crashes', 'exceptions', affected] : ['exceptions', 'crashes', affected]}
          labels={affectedLabel}
          extraFilters={filter}
        />
        {/*
          Details spans the row, its facts in two columns on wide pages: next to a one-release Releases card it
          left a tall empty card. Releases (versions) follow at full width, then pages and browsers side by side.
        */}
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
                title={
                  app ? t("This crash group couldn't load.") : t("This error group couldn't load.")
                }
                className="px-0"
                onRetry={() => q.refetch()}
                details={q.error.message}
              />
            ) : (
              // The clip hides the last row's hairline.
              <div className="overflow-hidden">
                <dl className="-mb-px grid grid-cols-1 gap-x-8 @min-[48rem]/page:grid-cols-2">
                  {g?.message && (
                    <div className="flex flex-col gap-0.5 border-b py-2 @min-[48rem]/page:col-span-2">
                      <dt className="text-callout text-fg-muted">{t('Message')}</dt>
                      <dd className="text-body break-words whitespace-pre-line text-fg">
                        {g.message}
                      </dd>
                    </div>
                  )}
                  {facts.map(([k, v], i) => (
                    <div
                      key={k}
                      className={cn(
                        'flex items-baseline justify-between gap-3 border-b py-2',
                        // An odd count: the last fact spans both columns, so no half row stays empty.
                        i === facts.length - 1 && i % 2 === 0 && '@min-[48rem]/page:col-span-2',
                      )}
                    >
                      <dt className="shrink-0 text-callout text-fg-muted">{k}</dt>
                      <dd className="min-w-0 text-right text-body break-words text-fg tabular-nums">
                        {v}
                      </dd>
                    </div>
                  ))}
                </dl>
              </div>
            )}
          </CardContent>
        </Card>
        <TopCard
          title={app ? t('Versions affected') : t('Releases')}
          dimension={app ? 'app_version' : 'exception_release'}
          metrics={['exceptions', 'crashes', affected]}
          {...breakdown}
        />
        {!app && (
          <CardGrid layout="6-6">
            <TopCard
              title={t('Pages')}
              dimension="page"
              metrics={['exceptions', affected]}
              {...breakdown}
            />
            <TopCard
              title={t('Browsers')}
              dimension="browser"
              metrics={['exceptions', affected]}
              {...breakdown}
            />
          </CardGrid>
        )}
        {/* A failed load already says so in Details. */}
        {!q.isError && (
          <Card>
            <CardHeader>
              <CardTitle>{t('Stack trace')}</CardTitle>
              {sample && <span className="text-callout text-fg-muted">{sample}</span>}
            </CardHeader>
            <CardContent>
              {q.isPending ? (
                <Skeleton className="h-60 w-full" />
              ) : g?.stack ? (
                <StackSample stack={g.stack} />
              ) : (
                <EmptyState
                  size="note"
                  title={t(
                    'No stack trace sent: handled exceptions without a stack show only their type and message.',
                  )}
                  className="min-h-0"
                />
              )}
            </CardContent>
          </Card>
        )}
      </Stack>
    </>
  )
}

/** Frames beyond this fold behind "Show all frames" (24rem of 20 px lines, less the scroll bar). */
const FOLD_LINES = 16

/** The latest stack sample: lines keep their breaks and scroll sideways in the block; long ones fold. */
function StackSample({ stack }: { stack: string }) {
  const id = useId()
  const [all, setAll] = useState(false)
  const long = stack.split('\n').length > FOLD_LINES
  return (
    <div className="flex flex-col items-start gap-2">
      <CodeBlock
        code={stack}
        label={t('Copy stack trace')}
        scrollLabel={t('Stack trace')}
        wrap={false}
        id={id}
        expanded={all}
        className="w-full"
      />
      {long && (
        <Button variant="link" aria-expanded={all} aria-controls={id} onClick={() => setAll(!all)}>
          {all ? t('Show fewer frames') : t('Show all frames')}
        </Button>
      )}
    </div>
  )
}

/** A release or app version, in one typeface wherever it shows. */
export function Release({ r }: { r: string }) {
  return <span className="font-mono text-callout">{r}</span>
}

/**
 * The state with its detail: "Resolved · in 2026.12.13", "Ignored · until Dec 20, 2026", "Regressed · last seen
 * in 2026.12.2 · resolved in 2026.12.1" (the API has the regressing event's release only as last_release).
 */
function GroupState({ g, timezone }: { g: ExceptionGroup; timezone: string }) {
  const rel = (r: string) => <Release r={r} />
  const details: [string, React.ReactNode][] = []
  if (g.state === 'regressed' && g.last_release)
    details.push(['last', tr('last seen in {release}', { release: rel(g.last_release) })])
  if (g.state === 'regressed' && g.resolved_in_release)
    details.push(['resolved', tr('resolved in {release}', { release: rel(g.resolved_in_release) })])
  if (g.state === 'resolved' && g.resolved_in_release)
    details.push(['resolved', tr('in {release}', { release: rel(g.resolved_in_release) })])
  if (g.state === 'ignored' && g.ignored_until)
    details.push([
      'until',
      t('until {date}', { date: formatDay(ymd(new Date(g.ignored_until), timezone), 'medium') }),
    ])
  return (
    <span className="inline-flex flex-wrap items-center justify-end gap-x-1.5">
      <StateLabel state={g.state} />
      {details.map(([k, d]) => (
        <span key={k} className="text-callout text-fg-muted">
          <span aria-hidden="true">· </span>
          {d}
        </span>
      ))}
    </span>
  )
}

type Opened = 'resolve' | 'ignore' | undefined

/**
 * Head-row actions: Copy as Markdown; Resolve… and Ignore… or Reopen with annotations:write. Phones keep one
 * action (Resolve… or Reopen) and put Share, Copy as Markdown and Ignore… into a ⋯ menu.
 */
function GroupActions({ g, wide }: { g: ExceptionGroup; wide: boolean }) {
  const { site, timezone } = useSite()
  const app = isAppSite(site)
  const canTriage = useCan('annotations:write')
  const set = useSetErrorState(site.id, g.fingerprint)
  const [open, setOpen] = useState<Opened>()
  const closed = g.state === 'resolved' || g.state === 'ignored'
  const copyMarkdown = () =>
    void copyText(errorMarkdown(g, window.location.href, timezone, app), t('Markdown'))
  const ignore = canTriage && !closed
  // A failed attempt's error belongs to that attempt: closing or reopening the dialog clears it.
  const show = (m: Opened) => {
    set.reset()
    setOpen(m)
  }
  const primary =
    canTriage &&
    (closed ? (
      <Button
        loading={set.isPending}
        onClick={() =>
          set.mutate(
            { state: 'open' },
            {
              onSuccess: () =>
                toast({
                  title: app ? t('Crash group reopened') : t('Error group reopened'),
                  tone: 'success',
                }),
              onError: (e) =>
                toast({
                  title: t('Couldn’t reopen'),
                  description: errorText(e),
                  tone: 'error',
                }),
            },
          )
        }
      >
        {t('Reopen')}
      </Button>
    ) : (
      <Button variant="primary" aria-haspopup="dialog" onClick={() => show('resolve')}>
        {t('Resolve…')}
      </Button>
    ))
  return (
    <>
      {wide ? (
        <>
          <Button variant="ghost" onClick={copyMarkdown}>
            <Copy aria-hidden="true" />
            {t('Copy as Markdown')}
          </Button>
          {ignore && (
            <Button aria-haspopup="dialog" onClick={() => show('ignore')}>
              {t('Ignore…')}
            </Button>
          )}
          {primary}
        </>
      ) : (
        <>
          {primary}
          <Menu modal={false}>
            <MenuTrigger asChild>
              <IconButton label={t('More actions')} variant="ghost">
                <MoreHorizontal aria-hidden="true" />
              </IconButton>
            </MenuTrigger>
            <MenuContent align="start">
              <MenuItem onSelect={() => void copyText(window.location.href, t('Link'))}>
                <Link2 aria-hidden="true" />
                {t('Copy link')}
              </MenuItem>
              <MenuItem onSelect={copyMarkdown}>
                <Copy aria-hidden="true" />
                {t('Copy as Markdown')}
              </MenuItem>
              {ignore && (
                <MenuItem onSelect={() => show('ignore')}>
                  <EyeOff aria-hidden="true" />
                  {t('Ignore…')}
                </MenuItem>
              )}
            </MenuContent>
          </Menu>
        </>
      )}
      {open && (
        <StateDialog
          app={app}
          mode={open}
          g={g}
          onClose={() => show(undefined)}
          onSubmit={(body, done) =>
            set.mutate(body, {
              onSuccess: () => {
                toast({ title: done, tone: 'success' })
                setOpen(undefined)
              },
            })
          }
          pending={set.isPending}
          error={set.error ? errorText(set.error) : undefined}
        />
      )}
    </>
  )
}

type IgnoreMode = 'forever' | 'time' | 'count'

/** The API's limit for ignore_count. */
const MAX_IGNORE_COUNT = 1_000_000

/** Resolve (optionally in a release) or ignore (forever, for a time, until n more events). */
function StateDialog({
  app,
  mode,
  g,
  onClose,
  onSubmit,
  pending,
  error,
}: {
  app: boolean
  mode: 'resolve' | 'ignore'
  g: ExceptionGroup
  onClose: () => void
  onSubmit: (body: StateChange, done: string) => void
  pending: boolean
  error?: string
}) {
  const id = useId()
  const [release, setRelease] = useState('')
  const [how, setHow] = useState<IgnoreMode>('forever')
  const [days, setDays] = useState('7')
  const [more, setMore] = useState('100')
  const [tried, setTried] = useState(false)
  const n = Number(more)
  const moreError =
    how === 'count' && !(Number.isInteger(n) && n >= 1 && n <= MAX_IGNORE_COUNT)
      ? t('Enter a whole number from 1 to {max}.', { max: MAX_IGNORE_COUNT })
      : undefined

  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (mode === 'resolve') {
      const r = release.trim()
      onSubmit(
        { state: 'resolved', ...(r ? { resolved_in_release: r } : {}) },
        r
          ? t('Resolved in {release}', { release: r })
          : app
            ? t('Crash group resolved')
            : t('Error group resolved'),
      )
      return
    }
    if (moreError) return
    onSubmit(
      {
        state: 'ignored',
        ...(how === 'time' ? { ignored_until: ignoreUntil(Number(days)) } : {}),
        ...(how === 'count' ? { ignore_count: Number(more) } : {}),
      },
      app ? t('Crash group ignored') : t('Error group ignored'),
    )
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md">
        <form onSubmit={submit} noValidate className="flex flex-col gap-5">
          <DialogHeader>
            <DialogTitle>
              {mode === 'resolve'
                ? t('Resolve “{type}”?', { type: g.type })
                : t('Ignore “{type}”?', { type: g.type })}
            </DialogTitle>
            <DialogDescription>
              {mode === 'resolve'
                ? t(
                    'If it happens again, the group shows as regressed and can alert. With a release, only events from a later release count.',
                  )
                : t(
                    'Ignored groups still count in the figures, but leave the default list and never alert.',
                  )}
            </DialogDescription>
          </DialogHeader>
          {error && (
            <p role="alert" className="text-callout text-danger">
              {error}
            </p>
          )}
          {mode === 'resolve' ? (
            <Field
              label={t('In release')}
              helper={t('Optional. The release that contains the fix.')}
            >
              <Input
                value={release}
                maxLength={64}
                autoComplete="off"
                spellCheck={false}
                autoFocus
                placeholder={
                  g.last_release ? t('e.g. {example}', { example: g.last_release }) : undefined
                }
                className="font-mono"
                onChange={(e) => setRelease(e.target.value)}
              />
            </Field>
          ) : (
            <div className="flex flex-col gap-3">
              <SegmentedControl<IgnoreMode>
                label={t('Ignore')}
                value={how}
                onValueChange={setHow}
                options={[
                  { value: 'forever', label: t('Forever') },
                  { value: 'time', label: t('For a time') },
                  { value: 'count', label: t('After more events') },
                ]}
                className="self-start"
              />
              {how === 'time' && (
                <Field label={t('For')}>
                  <Select
                    id={`${id}-days`}
                    value={days}
                    onValueChange={setDays}
                    options={[1, 7, 30, 90].map((d) => ({
                      value: String(d),
                      label: t('{count} days', { count: d }),
                    }))}
                  />
                </Field>
              )}
              {how === 'count' && (
                <Field
                  label={t('More events')}
                  helper={t('The group opens again after this many more events.')}
                  error={tried ? moreError : undefined}
                >
                  <Input
                    value={more}
                    inputMode="numeric"
                    autoComplete="off"
                    className="tabular-nums"
                    onChange={(e) => setMore(e.target.value)}
                  />
                </Field>
              )}
            </div>
          )}
          <DialogFooter>
            <Button type="button" onClick={onClose}>
              {t('Cancel')}
            </Button>
            <Button type="submit" variant="primary" loading={pending}>
              {mode === 'resolve' ? t('Resolve') : t('Ignore')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
