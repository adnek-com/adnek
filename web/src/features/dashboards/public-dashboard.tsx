import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo } from 'react'
import { Logo } from '@/components/layout/app-shell'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { dimensionName, METRICS } from '@/lib/areas'
import { ymd } from '@/lib/dates'
import { chipLabel, parseFilters } from '@/lib/filters'
import { dimensionValueLabel, formatDayRange, formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { MetricInfo } from '@/lib/metrics'
import { DashboardGrid } from './dashboard-grid'
import { fetchPublicDashboard } from './dashboards-api'
import { periodLabel } from './share-dialog'
import { widgetTitle } from './widget-types'
import { WidgetBody, type WidgetEnv } from './widget-view'

/** Metric names without the catalog (it needs a credential): the UI's static labels. */
function staticInfo(id: string): MetricInfo {
  const goal = id.match(/^goal:\d+:(conversions|conversion_rate|revenue)$/)?.[1]
  const base = goal ?? id
  const m = METRICS[base]
  return {
    id,
    label: m?.label ?? base.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase()),
    unit: base === 'conversion_rate' ? 'percent' : (m?.unit ?? 'count'),
    good: base === 'bounce_rate' ? 'down' : 'up',
  }
}

/**
 * /share/d/:token (dashboards.md §8): the public read-only view. Minimal chrome, no session, the
 * period and filters frozen by the link, light/dark from the OS. Unknown, expired and revoked links
 * look the same.
 */
export function PublicDashboardPage({ token }: { token: string }) {
  const q = useQuery({
    queryKey: ['public-dashboard', token],
    queryFn: () => fetchPublicDashboard(token),
    refetchInterval: 60_000,
    retry: (n, e) => (e as { status?: number }).status !== 404 && n < 2,
  })
  const d = q.data
  useEffect(() => {
    document.title = d ? `${d.name} · ${d.site_name}` : t('Shared dashboard')
  }, [d])
  const env = useMemo<WidgetEnv | undefined>(
    () =>
      d && {
        period: d.period,
        comparison: d.comparison ?? undefined,
        // Anonymous: no coverage query; the server picks the period.
        comparability: d.comparison
          ? { previousFrom: d.comparison.from, previousTo: d.comparison.to }
          : undefined,
        timezone: d.timezone,
        today: ymd(new Date(), d.timezone),
        info: staticInfo,
      },
    [d],
  )
  const chips = useMemo(() => {
    try {
      return d?.filter ? parseFilters(d.filter) : []
    } catch {
      return []
    }
  }, [d?.filter])

  if (q.isPending)
    return (
      <main
        id="main"
        aria-busy="true"
        className="mx-auto flex max-w-(--frame-max) flex-col gap-4 p-4 md:p-6"
      >
        <Skeleton className="h-8 w-64" />
        <Skeleton className="h-40 rounded-lg" />
      </main>
    )
  if (q.isError || !d || !env)
    return (
      <main id="main" className="flex min-h-dvh items-center justify-center p-6">
        <EmptyState
          size="page"
          error={(q.error as { status?: number } | null)?.status !== 404}
          title={
            (q.error as { status?: number } | null)?.status === 404
              ? t('This link is no longer available')
              : t("Couldn't load this dashboard")
          }
        >
          {(q.error as { status?: number } | null)?.status === 404
            ? t('It may have expired or been revoked. Ask the person who shared it for a new link.')
            : t('Try again in a moment.')}
        </EmptyState>
      </main>
    )
  const compareText = d.comparison
    ? t(' · vs {from}', {
        from: formatDayRange(d.comparison.from, d.comparison.to, { withYear: true }),
      })
    : ''
  return (
    <div className="min-h-dvh bg-background">
      <header className="border-b">
        <div className="mx-auto flex max-w-(--frame-max) flex-wrap items-center gap-x-4 gap-y-1 px-4 py-3 md:px-6">
          <Logo />
          <div className="min-w-0 flex-1">
            <p className="truncate text-callout text-fg-muted">{d.site_name}</p>
            <h1 className="truncate text-title1 text-fg">{d.name}</h1>
          </div>
          <p className="text-callout text-fg-muted tabular-nums">
            <span className="font-medium text-fg">
              {periodLabel(d.period_key, d.period.from, d.period.to)}
            </span>
            {d.period_key === 'custom'
              ? ''
              : ` (${formatDayRange(d.period.from, d.period.to, { withYear: true })})`}
            {compareText}
          </p>
        </div>
      </header>
      <main id="main" className="mx-auto flex max-w-(--frame-max) flex-col gap-4 p-4 md:p-6">
        {chips.length > 0 && (
          <ul aria-label={t('Filters')} className="flex flex-wrap gap-2">
            {chips.map((c) => {
              const l = chipLabel(c, dimensionName(c.dimension), (v) =>
                dimensionValueLabel(c.dimension, v),
              )
              return (
                <li
                  key={`${c.dimension}${c.op}${c.values.join()}`}
                  className="inline-flex min-h-(--chip-h) items-center rounded-full border bg-subtle px-2.5 text-callout text-fg"
                >
                  {l.dimension} {l.operator} {l.values}
                </li>
              )
            })}
          </ul>
        )}
        {d.widgets.length === 0 ? (
          <EmptyState title={t('This dashboard is empty')} />
        ) : (
          <DashboardGrid
            widgets={d.widgets}
            editing={false}
            title={(w) => widgetTitle(w, (id) => staticInfo(id).label)}
            body={(w) => <WidgetBody widget={w} data={d.data[w.id]} env={env} />}
          />
        )}
        <footer className="flex flex-wrap justify-between gap-2 pt-2 text-caption text-fg-subtle">
          <span>
            {t('Updated {relativeTime} · {timezone}', {
              relativeTime: formatRelativeTime((Date.now() - Date.parse(d.generated_at)) / 1000),
              timezone: d.timezone,
            })}
          </span>
          <a
            href="https://github.com/adnek-com/adnek"
            target="_blank"
            rel="noopener noreferrer"
            className="hover:text-fg"
          >
            {t('Powered by adnek')}
          </a>
        </footer>
      </main>
    </div>
  )
}
