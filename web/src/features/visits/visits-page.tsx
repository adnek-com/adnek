import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { RefreshCw, ShieldCheck } from 'lucide-react'
import { Fragment, useEffect, useMemo, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { Skeleton } from '@/components/ui/skeleton'
import { Tooltip } from '@/components/ui/tooltip'
import { useCan } from '@/features/iam/api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError } from '@/lib/api/client'
import { serializeFilters } from '@/lib/filters'
import { formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useNow } from '@/lib/realtime'
import { cn } from '@/lib/utils'
import { shortDay, VisitRow } from './visit-row'
import { UserPanel, VisitorPanel } from './visitor-panel'
import {
  isNoAccess,
  mergeVisits,
  PAGE_SIZE,
  useVisitPages,
  useVisitsHead,
  type VisitsScope,
} from './visits-api'

/**
 * Behavior › Visits log: one row per visit, newest first, with the
 * action timeline on demand and the visitor profile in a side panel. Visitor-level data: the page
 * needs visits:read and the site's visitor log switch; every view is audited by the API.
 */
export function VisitsPage() {
  const { site, period, today } = useSite()
  // §3: "Auto-refresh" is a page action, so it sits in the head row (not in a card header).
  const [live, setLive] = useState(false)
  const [status, setStatus] = useState<LiveState>()
  const canLive = period.to >= today
  return (
    <>
      <SiteToolbar
        title={t('Visits log')}
        compare={false}
        scope={site.visitor_log_enabled}
        share={site.visitor_log_enabled}
        actions={
          site.visitor_log_enabled && (
            <>
              <LiveStatus state={status} />
              <LiveToggle live={live} canLive={canLive} onToggle={() => setLive((l) => !l)} />
            </>
          )
        }
      />
      {site.visitor_log_enabled ? <VisitsLog live={live} onStatus={setStatus} /> : <LogOff />}
    </>
  )
}

function LogOff() {
  const canManage = useCan('sites:manage')
  return (
    <EmptyState
      size="page"
      title={t('The visits log is off')}
      action={
        canManage && (
          <Button asChild>
            <Link to="/settings/$pane" params={{ pane: 'general' }}>
              {t('Turn on in Settings')}
            </Link>
          </Button>
        )
      }
    >
      {canManage
        ? t(
            'Visitor-level data is switched off under Settings › General. Reports with totals are not affected.',
          )
        : t(
            'Visitor-level data is switched off. An admin can turn it on under Settings › General.',
          )}
    </EmptyState>
  )
}

/** Undefined: not live; a number: polling, last answered then (0 = not yet). */
type LiveState = 'paused' | number | undefined

/** "Live · updated 3 s ago". Its own component: only this line ticks, not the whole log. */
function LiveStatus({ state }: { state: LiveState }) {
  const now = useNow(1000)
  return (
    <span role="status" className="text-caption text-fg-muted tabular-nums">
      {state === undefined
        ? ''
        : state === 'paused'
          ? t('Paused while you read')
          : state
            ? t('Live · updated {relativeTime}', {
                relativeTime: formatRelativeTime(Math.max(0, (now - state) / 1000)),
              })
            : t('Live · connecting…')}
    </span>
  )
}

function VisitsLog({
  live,
  onStatus,
}: {
  live: boolean
  /** The auto-refresh state for the head row. */
  onStatus: (s: LiveState) => void
}) {
  const { site, period, chips, filterError, today } = useSite()
  const navigate = useNavigate()
  const { visitor: visitorKey, user: userId } = useSearch({ strict: false }) as {
    visitor?: string
    user?: string
  }
  const tz = site.timezone || 'UTC'
  const currency = site.currency || 'EUR'
  const filter = serializeFilters(chips) || undefined
  const scope: VisitsScope = { siteId: site.id, from: period.from, to: period.to, filter }

  const [hover, setHover] = useState(false)
  const [focus, setFocus] = useState(false)
  const canLive = period.to >= today
  const polling = live && canLive && !hover && !focus && !filterError
  const pages = useVisitPages(scope, !filterError)
  const head = useVisitsHead(scope, polling)

  const paged = useMemo(() => pages.data?.pages.flatMap((p) => p.visits) ?? [], [pages.data])
  const rows = useMemo(
    () => mergeVisits(live && canLive ? head.data?.visits : undefined, paged),
    [live, canLive, head.data, paged],
  )

  // Live: announce new visits once per poll (never move focus).
  const seen = useRef(new Set<string>())
  const [announcement, setAnnouncement] = useState('')
  useEffect(() => {
    const fresh = rows.filter((v) => !seen.current.has(v.id)).length
    if (live && seen.current.size && fresh)
      setAnnouncement(
        fresh > 1 ? t('{fresh} new visits', { fresh }) : t('{fresh} new visit', { fresh }),
      )
    for (const v of rows) seen.current.add(v.id)
  }, [rows, live])

  // Load more: focus the first new row once it arrives (§5 Paging).
  const list = useRef<HTMLOListElement>(null)
  const focusFrom = useRef<number | null>(null)
  useEffect(() => {
    const i = focusFrom.current
    if (i === null || rows.length <= i) return
    focusFrom.current = null
    list.current?.querySelectorAll<HTMLButtonElement>('li > div button[aria-expanded]')[i]?.focus()
  }, [rows])

  const [returnTo, setReturnTo] = useState<HTMLElement | null>(null)
  const openVisitor = (key: string, from: HTMLElement) => {
    setReturnTo(from)
    navigate({
      to: '.',
      search: (s: object) => ({ ...s, visitor: key }),
      resetScroll: false,
    })
  }
  const closeVisitor = () =>
    navigate({
      to: '.',
      search: (s: object) => ({ ...s, visitor: undefined, user: undefined }),
      resetScroll: false,
    })

  const status: LiveState = !live || !canLive ? undefined : !polling ? 'paused' : head.dataUpdatedAt
  useEffect(() => onStatus(status), [status, onStatus])

  const err = pages.error
  if (isNoAccess(err)) return <NoAccess />

  let body: React.ReactNode
  if (filterError) {
    body = <EmptyState error title={t("These filters can't be applied")} details={filterError} />
  } else if (pages.isPending) {
    body = (
      // The shape of the visit rows (time · duration | path), so nothing moves when they land.
      <div role="status" aria-label={t('Loading visits')}>
        {[0, 1, 2, 3, 4, 5].map((i) => (
          <div
            key={i}
            className="grid grid-cols-[7rem_minmax(0,1fr)] items-center gap-x-4 gap-y-2 border-b px-(--card-p) py-2.5 last:border-b-0"
          >
            <Skeleton className="h-4 w-14" />
            <Skeleton className="h-4 w-3/4" />
            <Skeleton className="h-3 w-20" />
            <Skeleton className="h-3 w-1/2" />
          </div>
        ))}
      </div>
    )
  } else if (err) {
    body = (
      <EmptyState
        error
        title={t("Visits couldn't load")}
        onRetry={() => pages.refetch()}
        details={err instanceof Error ? err.message : undefined}
      >
        {err instanceof ApiError && err.status === 429
          ? t('Too many queries right now; try again in a few seconds.')
          : undefined}
      </EmptyState>
    )
  } else if (rows.length === 0) {
    body = (
      <EmptyState title={t('No visits in this period')}>
        {t('Widen the date range or remove filters.')}
      </EmptyState>
    )
  } else {
    const busy = pages.isPlaceholderData
    body = (
      <>
        {/* biome-ignore lint/a11y/noStaticElementInteractions: hover/focus only pause the live poll. */}
        <div
          aria-busy={busy || undefined}
          className="refetching @container"
          onMouseEnter={() => setHover(true)}
          onMouseLeave={() => setHover(false)}
          onFocus={() => setFocus(true)}
          onBlur={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget)) setFocus(false)
          }}
        >
          <ol ref={list} aria-label={t('Visits, newest first')}>
            {rows.map((v, i) => {
              // §3: the day is a sticky group row, so each visit needs only two lines.
              const day = shortDay(v.start, tz)
              const prev = rows[i - 1]
              return (
                <Fragment key={v.id}>
                  {(!prev || shortDay(prev.start, tz) !== day) && (
                    <li
                      aria-hidden="true"
                      className={cn(
                        'sticky top-(--toolbar-h) z-[2] border-b bg-subtle px-(--card-p) py-1.5 text-headline text-fg-muted',
                        i === 0 && 'rounded-t-lg',
                      )}
                    >
                      {day}
                    </li>
                  )}
                  <VisitRow
                    visit={v}
                    siteId={site.id}
                    tz={tz}
                    currency={currency}
                    onVisitor={openVisitor}
                    showDay={false}
                  />
                </Fragment>
              )
            })}
          </ol>
        </div>
        <div className="flex justify-center border-t px-(--card-p) py-3">
          {pages.hasNextPage ? (
            // B35: a centred secondary button, as on Orders.
            <Button
              loading={pages.isFetchingNextPage}
              onClick={() => {
                focusFrom.current = rows.length
                void pages.fetchNextPage()
              }}
            >
              {t('Load {PAGE_SIZE} more', { PAGE_SIZE })}
            </Button>
          ) : (
            <p className="text-caption text-fg-muted">
              {t('All {count} visits in this period', { count: rows.length })}
            </p>
          )}
        </div>
      </>
    )
  }

  return (
    <>
      <p className="mb-3 flex items-center gap-1.5 text-caption text-fg-muted">
        <ShieldCheck aria-hidden="true" className="size-3.5 text-fg-subtle" />
        {t('Visitor-level data, pseudonymous. Every view is recorded in the audit log.')}
      </p>
      {/* No card title: it would repeat the h1 (§3). */}
      <Card>
        <p className="sr-only" aria-live="polite" aria-atomic="true">
          {announcement}
        </p>
        {body}
      </Card>
      {visitorKey && (
        <VisitorPanel
          siteId={site.id}
          visitorKey={visitorKey}
          tz={tz}
          currency={currency}
          returnTo={returnTo}
          onClose={closeVisitor}
        />
      )}
      {userId && !visitorKey && (
        <UserPanel
          siteId={site.id}
          userId={userId}
          tz={tz}
          currency={currency}
          returnTo={returnTo}
          onClose={closeVisitor}
        />
      )}
    </>
  )
}

function LiveToggle({
  live,
  canLive,
  onToggle,
}: {
  live: boolean
  canLive: boolean
  onToggle: () => void
}) {
  const button = (
    // Ghost like Share beside it: one button style per head row; pressed = the selected fill.
    <Button
      size="sm"
      variant="ghost"
      aria-pressed={live && canLive}
      aria-disabled={!canLive || undefined}
      onClick={() => canLive && onToggle()}
      className="aria-disabled:opacity-50 aria-pressed:bg-selected aria-pressed:text-fg"
    >
      <RefreshCw aria-hidden="true" />
      {t('Auto-refresh')}
    </Button>
  )
  return canLive ? (
    button
  ) : (
    <Tooltip content={t('Auto-refresh needs a date range that includes today')}>{button}</Tooltip>
  )
}

function NoAccess() {
  return (
    <EmptyState size="page" title={t("Visitor-level data isn't included in your access")}>
      {t(
        'The visits log needs the visitor data permission for this website or app. Ask an owner or admin of the organization to add it to your role.',
      )}
    </EmptyState>
  )
}
