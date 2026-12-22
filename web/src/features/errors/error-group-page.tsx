import { Link, useSearch } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { CodeBlock } from '@/components/ui/code-block'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useCrashGroup } from '@/features/app/app-api'
import { crashCounts } from '@/features/app/app-model'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError, type Query, toRecords, useCatalog, useStats } from '@/lib/api/client'
import { ymd } from '@/lib/dates'
import { isAppSite } from '@/lib/features'
import { formatDay, formatRelativeTime, MISSING } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { cn } from '@/lib/utils'
import { TopRows } from '../report/breakdown'
import { MetricsPanel } from '../report/metrics-panel'
import { count, Release, StateLabel } from './error-state'
import { type ExceptionGroup, sourceLabel } from './errors-api'
import { GroupActions } from './group-actions'

/** "Dec 12, 2026 · 3 hr. ago" in the site's time zone. */
function seen(iso: string, timezone: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return MISSING
  return `${formatDay(ymd(d, timezone), 'medium')} · ${formatRelativeTime((Date.now() - d.getTime()) / 1000)}`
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
            <Link to={back.link.to} params={back.link.params} className="link text-fg">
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
