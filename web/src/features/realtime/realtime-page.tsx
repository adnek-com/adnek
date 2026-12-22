import { Link, useNavigate } from '@tanstack/react-router'
import { ArrowUpRight, Download, FileText, MousePointerClick, Pause } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { Toolbar } from '@/components/layout/toolbar'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Chart, ChartCard, type ChartOption } from '@/components/ui/chart'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { tokensFor } from '@/lib/chart-theme'
import {
  countryName,
  dimensionValueLabel,
  formatCount,
  formatRelativeTime,
  middleTruncate,
} from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { useMoreContrast } from '@/lib/media'
import { usePageTitle } from '@/lib/page-title'
import {
  type Realtime,
  type RealtimeAction,
  STALE_MS,
  useNow,
  useRealtime,
  useThrottledAnnouncement,
} from '@/lib/realtime'
import { useIsDark } from '@/lib/theme'
import { cn } from '@/lib/utils'

type Row = Realtime['top_pages'][number]

/** §5.2 Realtime: hero "visitors now", per-minute columns, top pages/channels/countries, live feed. */
export function RealtimePage() {
  const { site } = useSite()
  usePageTitle(t('Realtime'), site.name)
  const live = useRealtime(site.id)
  const now = useNow(1000)
  const [openedAt] = useState(now)
  const s = live.snapshot
  const age = live.receivedAt ? now - live.receivedAt : now - openedAt
  const stale = age > STALE_MS
  const tz = site.timezone || 'UTC'

  const latest = s?.feed[0]
  const announcement = useThrottledAnnouncement(
    s
      ? t('{plural} in the last 5 minutes.{value}', {
          plural: t('{count} visitors', { count: s.visitors_now }),
          value: latest ? ` ${t('Latest: {action}.', { action: describeAction(latest) })}` : '',
        })
      : '',
  )

  if (live.status === 'error') {
    return (
      <>
        <Toolbar title={t('Realtime')} />
        <EmptyState
          error
          title={t("Realtime couldn't load")}
          onRetry={live.retry}
          details={live.error}
        />
      </>
    )
  }

  return (
    <>
      <Toolbar
        title={t('Realtime')}
        actions={<LiveStatus live={!stale && Boolean(s)} age={age} />}
      />
      <p className="sr-only" aria-live="polite">
        {announcement}
      </p>
      <Stack>
        {stale && (
          <Banner
            tone="warning"
            action={
              <Button size="sm" variant="ghost" onClick={live.retry}>
                {t('Retry now')}
              </Button>
            }
          >
            {typeof navigator !== 'undefined' && !navigator.onLine
              ? t("You're offline. ")
              : t('Live updates stopped. ')}
            {s
              ? t('Showing data from {generated_at}. Reconnecting…', {
                  generated_at: formatClock(s.generated_at, tz, true),
                })
              : t('Connecting…')}
          </Banner>
        )}
        {/* v3 §2.4 / D6: rows 4-8 · 4-4-4 · 12. At 0 visitors and no action in 30 minutes there is
            nothing to show: one state replaces the zero hero, the flat chart and the lists. */}
        {s && s.visitors_now === 0 && s.feed.length === 0 ? (
          <EmptyState size="page" title={t('No one on {name} right now', { name: site.name })}>
            {t('{lastVisit}Lists fill within seconds of the next visit.', {
              lastVisit: lastVisit(s.last_event_at ?? site.last_event_at, now),
            })}
          </EmptyState>
        ) : (
          <>
            <CardGrid layout="4-8">
              <Hero snapshot={s} stale={stale} />
              <MinuteChart snapshot={s} tz={tz} />
            </CardGrid>
            <CardGrid layout="4-4-4">
              <TopTable kind="page" rows={s?.top_pages} total={s?.visitors_now} />
              <TopTable kind="channel" rows={s?.top_channels} total={s?.visitors_now} />
              <TopTable kind="country" rows={s?.top_countries} total={s?.visitors_now} />
            </CardGrid>
            <Feed snapshot={s} now={now} tz={tz} />
          </>
        )}
      </Stack>
    </>
  )
}

/** "Last visit 12 min ago. " (with the trailing space), or nothing before the first visit. */
function lastVisit(at: string | null | undefined, now: number): string {
  if (!at) return ''
  // An abbreviation that ends the sentence keeps one period ("vor 24 Std.", not "vor 24 Std..").
  return t('Last visit {relativeTime}. ', {
    relativeTime: formatRelativeTime(Math.max(0, (now - Date.parse(at)) / 1000)),
  }).replace(/\.\. $/, '. ')
}

function LiveStatus({ live, age }: { live: boolean; age: number }) {
  return (
    <span className="flex items-center gap-1.5 text-callout text-fg-muted">
      <span
        aria-hidden="true"
        className={cn(
          'size-1.5 rounded-full forced-colors:bg-[CanvasText]',
          live ? 'bg-success motion-safe:animate-pulse-soft' : 'bg-fg-subtle',
        )}
      />
      {live
        ? t('Live · updated {relativeTime}', {
            relativeTime: formatRelativeTime(Math.max(0, age / 1000)),
          })
        : t('Not live')}
    </span>
  )
}

function Hero({ snapshot: s, stale }: { snapshot?: Realtime; stale: boolean }) {
  return (
    <Card className="flex flex-col gap-1 p-(--card-p)">
      <h2 className="text-headline text-fg-muted">{t('Visitors now')}</h2>
      {s ? (
        <>
          <p className={cn('text-hero text-fg tabular-nums', stale && 'text-fg-muted')}>
            {formatCount(s.visitors_now, 'kpi')}
          </p>
          <p className="text-callout text-fg-muted">
            {t('In the last 5 minutes · {plural}', {
              plural: t('{count} visits', { count: s.visits_now }),
            })}
          </p>
          <p className="mt-auto pt-4 text-caption text-fg-subtle">
            {s.last_event_at
              ? t('Latest action {relativeTime}', {
                  relativeTime: formatRelativeTime(
                    Math.max(0, (Date.parse(s.generated_at) - Date.parse(s.last_event_at)) / 1000),
                  ),
                })
              : t('No actions in the last 30 minutes')}
          </p>
        </>
      ) : (
        <>
          <Skeleton className="my-0.5 h-12 w-24" />
          <Skeleton className="h-4 w-48" />
        </>
      )}
    </Card>
  )
}

const clockFormats = new Map<string, Intl.DateTimeFormat>()
/** "12:04" (or "12:04:31") in the site's time zone and the user's 12/24 h convention. */
function formatClock(iso: string, tz: string, seconds = false): string {
  const key = `${tz}|${seconds}`
  let f = clockFormats.get(key)
  if (!f) {
    f = new Intl.DateTimeFormat(currentLocale().locale, {
      hour: 'numeric',
      minute: '2-digit',
      ...(seconds ? { second: '2-digit' } : {}),
      timeZone: tz,
    })
    clockFormats.set(key, f)
  }
  return f.format(new Date(iso))
}

function MinuteChart({ snapshot: s, tz }: { snapshot?: Realtime; tz: string }) {
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const minutes = s?.minutes ?? []
  const labels = useMemo(() => minutes.map((m) => formatClock(m.minute, tz)), [minutes, tz])
  const option = useMemo<ChartOption | undefined>(() => {
    if (!minutes.length) return undefined
    const item = tokensFor(dark, contrast)
    const last = minutes.length - 1
    return {
      grid: { left: 8, right: 8, top: 12, bottom: 8 },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params) => {
          const p = Array.isArray(params) ? params[0] : params
          const i = p?.dataIndex ?? 0
          return `<div style="color:${item.fgMuted};margin-bottom:4px">${labels[i]}${i === last ? ` ${t('(so far)')}` : ''}</div><div style="font-weight:500;font-variant-numeric:tabular-nums">${t('{count} pageviews', { count: minutes[i]?.pageviews ?? 0 })}</div>`
        },
      },
      xAxis: { type: 'category', data: labels },
      yAxis: {
        type: 'value',
        minInterval: 1,
        axisLabel: { formatter: (v: number) => formatCount(v, 'axis') },
      },
      series: [
        {
          name: t('Pageviews'),
          type: 'bar',
          color: item.series[0],
          // §4.1: the current, still-running minute is a dashed outline.
          data: minutes.map((m, i) =>
            i === last
              ? {
                  value: m.pageviews,
                  itemStyle: {
                    color: 'transparent',
                    borderColor: item.series[0],
                    borderType: 'dashed',
                    borderWidth: 1.5,
                  },
                }
              : m.pageviews,
          ),
        },
      ],
    }
  }, [minutes, labels, dark, contrast])
  const total = minutes.reduce((a, m) => a + m.pageviews, 0)
  const peak = minutes.reduce((b, m, i) => (m.pageviews > (minutes[b]?.pageviews ?? 0) ? i : b), 0)
  const label = minutes.length
    ? t('Pageviews per minute, last 30 minutes: {plural}{value}.', {
        plural: t('{count} pageviews', { count: total }),
        value: total
          ? `, ${t('peak {count} at {time}', { count: minutes[peak]?.pageviews ?? 0, time: labels[peak] })}`
          : '',
      })
    : ''
  return (
    <ChartCard
      title={t('Pageviews per minute')}
      height="h-48"
      loading={!s}
      chart={
        option && (
          <Chart
            option={option}
            label={label}
            className="h-full"
            pointCount={minutes.length}
            describePoint={(i) =>
              `${labels[i]}: ${t('{count} pageviews', { count: minutes[i]?.pageviews ?? 0 })}`
            }
          />
        )
      }
      table={
        <DataTable
          caption={t('Pageviews per minute, last 30 minutes')}
          rows={minutes.map((m, i) => ({ ...m, label: labels[i] ?? '' }))}
          rowId={(r) => r.minute}
          columns={[
            {
              id: 'minute',
              header: t('Minute'),
              kind: 'dimension',
              sortable: false,
              value: (r) => r.minute,
              render: (r) => r.label,
            },
            {
              id: 'pageviews',
              header: t('Pageviews'),
              kind: 'metric',
              sortable: false,
              value: (r) => r.pageviews,
              render: (r) => formatCount(r.pageviews),
            },
          ]}
          sort={{ id: 'minute', desc: true }}
        />
      }
    />
  )
}

function TopTable({
  kind,
  rows,
  total,
}: {
  kind: 'page' | 'channel' | 'country'
  rows?: Row[]
  total?: number
}) {
  const { site } = useSite()
  const navigate = useNavigate()
  const { title, area, header } = TOP[kind]
  const columns: DataTableColumn<Row>[] = [
    {
      id: 'value',
      header,
      kind: 'dimension',
      value: (r) => dimensionValueLabel(kind, r.value),
      render: (r) =>
        kind === 'page' ? middleTruncate(r.value) : dimensionValueLabel(kind, r.value),
      title: (r) => dimensionValueLabel(kind, r.value),
      muted: (r) => !r.value,
    },
    {
      id: 'visitors',
      header: t('Visitors'),
      kind: 'metric',
      value: (r) => r.visitors,
      render: (r) => formatCount(r.visitors),
    },
  ]
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
        <span className="text-caption text-fg-subtle">{t('Last 5 minutes')}</span>
      </CardHeader>
      <div className="pt-2">
        <DataTable
          caption={t('{title}, last 5 minutes', { title })}
          columns={columns}
          rows={rows ?? []}
          rowId={(r) => r.value}
          loading={!rows}
          loadingRows={5}
          share={{ value: (r) => r.visitors, total: Math.max(1, total ?? 0) }}
          onRowActivate={(r) =>
            navigate({
              to: '/sites/$siteId/$area/$dimension/$value',
              params: { siteId: String(site.id), area, dimension: kind, value: r.value },
            })
          }
          shareBase={t('visitors now')}
          empty={
            <EmptyState
              title={kind === 'page' ? t('No pageviews right now') : t('No visitors right now')}
            >
              {t('Rows appear within seconds of the next visit.')}
            </EmptyState>
          }
        />
      </div>
    </Card>
  )
}

const TOP = {
  page: { title: t('Top pages'), area: 'pages', header: t('Page') },
  channel: { title: t('Top channels'), area: 'sources', header: t('Channel') },
  country: { title: t('Top countries'), area: 'locations', header: t('Country') },
} as const

const ACTION_ICON = {
  pageview: FileText,
  event: MousePointerClick,
  outlink: ArrowUpRight,
  download: Download,
} as const

function describeAction(a: RealtimeAction): string {
  const where = [a.country ? countryName(a.country) : '', a.device_type].filter(Boolean).join(', ')
  const what =
    a.type === 'pageview'
      ? t('pageview of {path}', { path: a.path })
      : a.type === 'event'
        ? t('event {event_name} on {path}', { event_name: a.event_name, path: a.path })
        : t('{type} on {path}', { type: a.type, path: a.path })
  return where ? `${what}, ${where}` : what
}

/**
 * Live feed (design-system §7, hig #26): new actions stop moving while the pointer is over the list,
 * focus is inside it, or Pause is pressed; the count of waiting actions is shown instead.
 */
function Feed({ snapshot: s, now, tz }: { snapshot?: Realtime; now: number; tz: string }) {
  const { site } = useSite()
  const [pressed, setPressed] = useState(false)
  const [hover, setHover] = useState(false)
  const [focus, setFocus] = useState(false)
  const paused = pressed || hover || focus
  const [frozen, setFrozen] = useState<RealtimeAction[] | null>(null)
  const feed = s?.feed
  useEffect(() => {
    if (!paused) setFrozen(null)
    else if (feed) setFrozen((f) => f ?? feed)
  }, [paused, feed])
  const shown = (paused && frozen) || feed || []
  const newest = frozen?.[0] ? Date.parse(frozen[0].ts) : 0
  const waiting =
    paused && frozen && feed ? feed.filter((a) => Date.parse(a.ts) > newest).length : 0
  // Several actions can share a timestamp; the index keeps keys unique within one snapshot.
  const keyOf = (a: RealtimeAction, i: number) =>
    `${a.ts}|${a.type}|${a.path}|${a.event_name}|${shown.slice(0, i).filter((b) => b.ts === a.ts).length}`

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Latest actions')}</CardTitle>
        <div className="flex items-center gap-3">
          <span className="text-caption text-fg-subtle tabular-nums">
            {paused
              ? `${t('Paused')}${waiting ? ` · ${t('{count} new actions', { count: waiting })}` : ''}`
              : t('Last 30 minutes')}
          </span>
          <Button
            size="sm"
            aria-pressed={pressed}
            onClick={() => setPressed((p) => !p)}
            className="aria-pressed:bg-selected"
          >
            <Pause aria-hidden="true" />
            {t('Pause')}
          </Button>
        </div>
      </CardHeader>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: hover/focus only pause the feed. */}
      <div
        className="px-(--card-p) pt-2 pb-(--card-p)"
        onMouseEnter={() => setHover(true)}
        onMouseLeave={() => setHover(false)}
        onFocus={() => setFocus(true)}
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) setFocus(false)
        }}
      >
        {!s ? (
          <div className="flex flex-col gap-3">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-10 w-full" />
            ))}
          </div>
        ) : shown.length === 0 ? (
          <EmptyState title={t('No activity in the last 30 minutes')} className="px-0">
            {t('New pageviews and events show up here within seconds.')}
          </EmptyState>
        ) : (
          <ol aria-label={t('Latest actions, newest first')} className="flex flex-col">
            {shown.map((a, i) => {
              const Icon = ACTION_ICON[a.type]
              const primary =
                a.type === 'event'
                  ? a.event_name
                  : a.type === 'pageview'
                    ? a.path
                    : a.type === 'outlink'
                      ? t('Outlink from {path}', { path: a.path })
                      : t('Download from {path}', { path: a.path })
              const meta = [
                a.type === 'event' ? a.path : a.title,
                a.country ? countryName(a.country) : '',
                a.device_type ? dimensionValueLabel('device_type', a.device_type) : '',
                dimensionValueLabel('channel', a.channel),
              ].filter(Boolean)
              return (
                <li
                  key={keyOf(a, i)}
                  className="grid grid-cols-[1rem_minmax(0,1fr)_auto] items-baseline gap-x-3 border-b py-2 last:border-b-0"
                >
                  <Icon
                    aria-hidden="true"
                    className="size-4 translate-y-0.5 self-start text-fg-subtle"
                  />
                  <div className="min-w-0">
                    <p className="break-words text-body text-fg">
                      <span className="sr-only">{a.type}: </span>
                      {a.type === 'pageview' && a.path ? (
                        <Link
                          to="/sites/$siteId/$area/$dimension/$value"
                          params={{
                            siteId: String(site.id),
                            area: 'pages',
                            dimension: 'page',
                            value: a.path,
                          }}
                          title={a.path}
                          className="hover:underline"
                        >
                          {middleTruncate(primary, 64)}
                        </Link>
                      ) : (
                        middleTruncate(primary, 64)
                      )}
                    </p>
                    <p className="break-words text-caption text-fg-muted">{meta.join(' · ')}</p>
                  </div>
                  <time
                    dateTime={a.ts}
                    title={formatClock(a.ts, tz, true)}
                    className="text-caption text-fg-subtle tabular-nums"
                  >
                    {formatRelativeTime(Math.max(0, (now - Date.parse(a.ts)) / 1000))}
                  </time>
                </li>
              )
            })}
          </ol>
        )}
      </div>
    </Card>
  )
}
