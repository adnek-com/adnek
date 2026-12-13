import { Link } from '@tanstack/react-router'
import {
  ArrowUpRight,
  Bot,
  ChevronRight,
  Circle,
  Download,
  FileText,
  HelpCircle,
  Monitor,
  MousePointerClick,
  Package,
  Play,
  Search,
  ShoppingCart,
  Smartphone,
  Tablet,
  Target,
} from 'lucide-react'
import { useId, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { dimensionValueLabel, formatDuration, formatMoney, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { cn } from '@/lib/utils'
import { pseudonym, useVisit, type Visit, type VisitAction } from './visits-api'

const formats = new Map<string, Intl.DateTimeFormat>()
function fmt(tz: string, o: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `${tz}|${JSON.stringify(o)}`
  let f = formats.get(key)
  if (!f) {
    f = new Intl.DateTimeFormat(currentLocale().locale, { ...o, timeZone: tz })
    formats.set(key, f)
  }
  return f
}
/** "14:02" in the site time zone and the user's 12/24 h convention. */
export const clock = (iso: string, tz: string) =>
  fmt(tz, { hour: 'numeric', minute: '2-digit' }).format(new Date(iso))
/** "Tue, Dec 8" */
export const shortDay = (iso: string, tz: string) =>
  fmt(tz, { weekday: 'short', month: 'short', day: 'numeric' }).format(new Date(iso))
/** Full date and time for titles and screen readers. */
export const fullTime = (iso: string, tz: string) =>
  fmt(tz, { dateStyle: 'full', timeStyle: 'medium' }).format(new Date(iso))

export const money = (n: number, currency: string): string => formatMoney(n, currency)

/** "0:42" / "1:02:05" since the visit start. */
export function offset(s: number): string {
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = String(s % 60).padStart(2, '0')
  return h ? `${h}:${String(m).padStart(2, '0')}:${sec}` : `${m}:${sec}`
}

const DEVICE_ICON = { desktop: Monitor, mobile: Smartphone, tablet: Tablet, bot: Bot } as const
export function DeviceIcon({ type }: { type: string }) {
  const Icon = DEVICE_ICON[type as keyof typeof DEVICE_ICON] ?? HelpCircle
  return <Icon aria-hidden="true" className="size-3.5 shrink-0 text-fg-subtle" />
}

/** "Search · google.com", "Campaign · spring (newsletter)", "Direct / none". */
export function sourceText(v: Visit): string {
  const channel = dimensionValueLabel('channel', v.channel)
  if (v.utm_campaign || v.utm_source) {
    const via = [v.utm_source, v.utm_medium].filter(Boolean).join(' / ')
    return `${channel} · ${v.utm_campaign || via}${v.utm_campaign && via ? ` (${via})` : ''}`
  }
  return v.referrer_host ? `${channel} · ${v.referrer_host}` : channel
}

/** "Berlin, Germany" (text only, no flags); "Unknown location". */
export function placeText(p: { city: string; region: string; country: string }): string {
  const country = p.country ? dimensionValueLabel('country', p.country) : ''
  const region = p.region ? dimensionValueLabel('region', p.region) : ''
  const parts = [p.city, p.city ? '' : region, country].filter(Boolean)
  return parts.length ? parts.join(', ') : t('Unknown location')
}

/** "Desktop · Firefox · Linux" (families only, never the user agent). */
export function deviceText(p: { device_type: string; browser: string; os: string }): string {
  // "Other" families say nothing; the device type stays (it is never empty in the row).
  return [dimensionValueLabel('device_type', p.device_type), p.browser, p.os]
    .filter((x) => x && x !== 'Other')
    .join(' · ')
}

function summary(v: Visit, tz: string): string {
  return [
    t('Visit at {clock}, {shortDay}', {
      clock: clock(v.start, tz),
      shortDay: shortDay(v.start, tz),
    }),
    formatDuration(v.duration),
    t('{count} actions', { count: v.actions }),
    t('from {source}', { source: sourceText(v) }),
    placeText(v),
    v.goals.length ? t('{count} goals', { count: v.goals.length }) : '',
  ]
    .filter(Boolean)
    .join(', ')
}

/**
 * One visit of the visits log: the time cell is the disclosure
 * button (stretched over the row); the visitor pseudonym is a separate button above it.
 */
export function VisitRow({
  visit: v,
  siteId,
  tz,
  currency,
  onVisitor,
  showDay = true,
}: {
  visit: Visit
  siteId: number
  tz: string
  currency: string
  /** Opens the visitor profile; omitted inside the profile itself. */
  onVisitor?: (key: string, from: HTMLElement) => void
  /** The log shows the day as a group row instead (two-line rows, §3). */
  showDay?: boolean
}) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const entry = v.entry_page || t('(no page)')
  const exit = v.exit_page && v.exit_page !== v.entry_page ? v.exit_page : ''
  return (
    <li data-visit-id={v.id} className="relative border-b last:border-b-0">
      <div className="grid grid-cols-[7rem_minmax(0,1fr)] gap-x-4 gap-y-1 px-(--card-p) py-2 hover:bg-muted/60 @4xl:grid-cols-[9rem_minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)]">
        <div className="row-span-2 flex flex-col @4xl:row-span-1">
          <button
            type="button"
            aria-expanded={open}
            aria-controls={`${id}-actions`}
            aria-label={`${summary(v, tz)}. ${open ? t('Hide actions') : t('Show actions')}`}
            onClick={() => setOpen((o) => !o)}
            className="flex items-center gap-1 self-start rounded-sm text-left text-body font-medium text-fg after:absolute after:inset-0 after:content-[''] focus-visible:outline-offset-2"
          >
            <ChevronRight
              aria-hidden="true"
              className={cn('size-3.5 shrink-0 text-fg-subtle', open && 'rotate-90')}
            />
            <time dateTime={v.start} title={fullTime(v.start, tz)} className="tabular-nums">
              {clock(v.start, tz)}
            </time>
          </button>
          {showDay && (
            <span className="pl-[1.125rem] text-caption text-fg-muted">
              {shortDay(v.start, tz)}
            </span>
          )}
          <span className="pl-[1.125rem] text-caption text-fg-muted tabular-nums">
            {formatDuration(v.duration)} · {t('{count} actions', { count: v.actions })}
          </span>
        </div>
        <p className="min-w-0 text-body text-fg">
          <span title={entry} className="inline-block max-w-full [overflow-wrap:anywhere]">
            {middleTruncate(entry, 40)}
          </span>
          {exit && (
            <>
              <span aria-hidden="true" className="px-1.5 text-fg-subtle">
                →
              </span>
              <span className="sr-only"> {t('to')} </span>
              <span title={exit} className="inline-block max-w-full [overflow-wrap:anywhere]">
                {middleTruncate(exit, 40)}
              </span>
            </>
          )}
        </p>
        <div className="min-w-0 text-callout text-fg-muted @4xl:col-start-3 @4xl:row-start-1">
          <p className="truncate" title={sourceText(v)}>
            {sourceText(v)}
          </p>
          <p className="truncate">{placeText(v)}</p>
        </div>
        <div className="col-start-2 flex min-w-0 flex-col items-start gap-1 text-callout text-fg-muted @4xl:col-start-4 @4xl:row-start-1">
          <p className="flex max-w-full min-w-0 items-center gap-1.5">
            <DeviceIcon type={v.device_type} />
            <span className="truncate">{deviceText(v)}</span>
          </p>
          <div className="flex flex-wrap items-center gap-1.5">
            {v.goals.length > 0 && (
              <Badge title={v.goals.map((g) => g.name).join(', ')}>
                <Target aria-hidden="true" />
                {t('{count} goals', { count: v.goals.length })}
                {v.goal_revenue != null ? ` · ${money(v.goal_revenue, currency)}` : ''}
              </Badge>
            )}
            {v.orders > 0 && (
              <Badge>
                <ShoppingCart aria-hidden="true" />
                {t('{count} orders', { count: v.orders })} · {money(v.order_revenue, currency)}
              </Badge>
            )}
            {onVisitor && (
              <button
                type="button"
                onClick={(e) => onVisitor(v.visitor_id, e.currentTarget)}
                aria-label={t('Visitor {pseudonym}, open profile', {
                  pseudonym: pseudonym(v.visitor_id),
                })}
                className="hit-area relative z-[1] rounded-sm font-mono text-caption text-fg-muted underline decoration-border-input underline-offset-[3px] hover:text-fg hover:decoration-fg"
              >
                {t('Visitor {pseudonym}', { pseudonym: pseudonym(v.visitor_id) })}
              </button>
            )}
          </div>
        </div>
      </div>
      {open && (
        <Timeline id={`${id}-actions`} visit={v} siteId={siteId} tz={tz} currency={currency} />
      )}
    </li>
  )
}

const ACTION = {
  pageview: { icon: FileText, label: t('Pageview') },
  event: { icon: MousePointerClick, label: t('Event') },
  outlink: { icon: ArrowUpRight, label: t('Outlink') },
  download: { icon: Download, label: t('Download') },
  product_view: { icon: Package, label: t('Product view') },
  cart_update: { icon: ShoppingCart, label: t('Cart update') },
  order: { icon: ShoppingCart, label: t('Order') },
  // Tracking extensions; passive events never reach the log.
  search: { icon: Search, label: t('Internal search') },
  content_interaction: { icon: MousePointerClick, label: t('Content click') },
} as const

function actionKind(a: VisitAction) {
  if (a.type === 'pageview' && a.search) return { icon: Search, label: t('Internal search') }
  return (
    ACTION[a.type as keyof typeof ACTION] ?? {
      icon: Circle,
      label: a.type.replaceAll('_', ' '),
    }
  )
}

/** What the action was, then the muted second line (untrusted text, rendered as text only). */
function actionText(a: VisitAction, currency: string): [string, string] {
  switch (a.type) {
    case 'pageview':
      return a.search ? [`“${a.search}”`, a.path] : [a.path || t('(no path)'), a.title]
    case 'search':
      return [`“${a.search}”`, a.path]
    case 'event':
      return [
        a.name,
        [a.value ? t('value {value}', { value: a.value }) : '', a.path].filter(Boolean).join(' · '),
      ]
    case 'outlink':
    case 'download':
      return [a.name, t('from {source}', { source: a.path })]
    case 'order':
    case 'cart_update':
      return [money(a.revenue, currency), a.path]
  }
  return [a.name || a.path, a.name ? a.path : '']
}

function Timeline({
  id,
  visit,
  siteId,
  tz,
  currency,
}: {
  id: string
  visit: Visit
  siteId: number
  tz: string
  currency: string
}) {
  const q = useVisit(siteId, visit.id, true)
  const label = t('Actions of the visit at {clock}', { clock: clock(visit.start, tz) })
  return (
    <section
      id={id}
      aria-label={label}
      aria-busy={q.isPending || undefined}
      className="relative z-[1] border-t bg-subtle px-(--card-p) py-3 @4xl:pl-[calc(var(--card-p)+9rem+1rem)]"
    >
      {q.isPending ? (
        <div className="flex flex-col gap-2">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-9 w-full" />
          ))}
        </div>
      ) : q.isError ? (
        <p role="alert" className="flex flex-wrap items-center gap-3 text-callout text-fg-muted">
          {t("Couldn't load the actions of this visit.")}
          <Button size="sm" variant="ghost" onClick={() => q.refetch()}>
            {t('Try again')}
          </Button>
        </p>
      ) : (
        <>
          <ol className="flex flex-col">
            {q.data.action_list.map((a, i) => {
              const k = actionKind(a)
              const [main, sub] = actionText(a, currency)
              return (
                <li
                  // biome-ignore lint/suspicious/noArrayIndexKey: actions have no id; the order is fixed.
                  key={i}
                  className="grid grid-cols-[3rem_1rem_minmax(0,1fr)_auto] items-baseline gap-x-3 py-1.5"
                >
                  <time
                    dateTime={a.ts}
                    title={fullTime(a.ts, tz)}
                    className="text-caption text-fg-subtle tabular-nums"
                  >
                    {offset(a.offset)}
                  </time>
                  <k.icon aria-hidden="true" className="size-4 translate-y-0.5 text-fg-subtle" />
                  <div className="min-w-0">
                    <p className="text-body break-words text-fg">
                      <span className="text-fg-muted">{k.label}: </span>
                      <span title={main}>{middleTruncate(main, 80)}</span>
                    </p>
                    {sub && (
                      <p className="text-caption break-words text-fg-muted" title={sub}>
                        {middleTruncate(sub, 96)}
                      </p>
                    )}
                    {a.goals.length > 0 && (
                      <p className="mt-1 flex flex-wrap gap-1.5">
                        {a.goals.map((g) => (
                          <Badge key={g.id}>
                            <Target aria-hidden="true" />
                            {t('Goal: {name}', { name: g.name })}
                          </Badge>
                        ))}
                      </p>
                    )}
                  </div>
                  <span className="text-caption text-fg-subtle tabular-nums">
                    {a.duration != null && (
                      <>
                        <span className="sr-only">{t('followed by')} </span>
                        {formatDuration(a.duration)}
                      </>
                    )}
                  </span>
                </li>
              )
            })}
          </ol>
          {q.data.recording_ids.map((id, i) => (
            <Link
              key={id}
              to="/sites/$siteId/recordings/$recordingId"
              params={{ siteId: String(siteId), recordingId: id }}
              className="mt-2 flex w-fit items-center gap-1.5 rounded-sm text-callout font-medium text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              <Play aria-hidden="true" className="size-3.5 text-fg-subtle" />
              {q.data.recording_ids.length > 1
                ? t('Watch recording {n}', { n: i + 1 })
                : t('Watch the recording')}
            </Link>
          ))}
          {q.data.truncated && (
            <p className="pt-2 text-caption text-fg-muted">
              {t('Showing the first 1,000 actions of this visit.')}
            </p>
          )}
        </>
      )}
    </section>
  )
}
