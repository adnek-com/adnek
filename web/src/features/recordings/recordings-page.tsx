import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { Play, ShieldCheck } from 'lucide-react'
import { Fragment, useMemo } from 'react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { useCan } from '@/features/iam/api'
import { usePrivacy } from '@/features/privacy/privacy-api'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import {
  clock,
  DeviceIcon,
  deviceText,
  fullTime,
  placeText,
  shortDay,
  sourceText,
} from '@/features/visits/visit-row'
import { ApiError } from '@/lib/api/client'
import { hasFeature } from '@/lib/features'
import { serializeFilters } from '@/lib/filters'
import { formatDuration, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { cn } from '@/lib/utils'
import { isNoAccess, PAGE_SIZE, type Recording, useRecordingPages } from './recordings-api'

export interface RecordingsSearch {
  /** Minimum length, seconds. */
  dur?: number
  /** Minimum distinct pages. */
  pages?: number
}

const LENGTHS = [0, 10, 30, 60, 180]
const PAGES = [0, 2, 3, 5]

/**
 * Behavior › Recordings: session recordings of consented visitors, newest first, one row per
 * recording with its visit. Visitor-level data: needs visits:read and the visitor log switch; every
 * view is audited by the API. Range, filters and segments select by the visit; `dur` and `pages` are
 * the minimums.
 */
export function RecordingsPage() {
  const { site, period, chips, filterError } = useSite()
  const wide = useMediaQuery('(min-width: 768px)')
  const s = useSearch({ strict: false }) as RecordingsSearch
  const navigate = useNavigate()
  const set = (p: RecordingsSearch) =>
    navigate({ to: '.', search: ((x: object) => ({ ...x, ...p })) as never, replace: true })
  const enabled = site.visitor_log_enabled && !filterError
  const pages = useRecordingPages(
    {
      siteId: site.id,
      from: period.from,
      to: period.to,
      filter: serializeFilters(chips) || undefined,
      minDuration: s.dur,
      minPages: s.pages,
    },
    enabled,
  )
  const rows = useMemo(() => pages.data?.pages.flatMap((p) => p.recordings) ?? [], [pages.data])
  const tz = site.timezone || 'UTC'

  let body: React.ReactNode
  if (filterError) {
    body = <EmptyState error title={t("These filters can't be applied.")} details={filterError} />
  } else if (pages.isPending) {
    body = (
      <div
        role="status"
        aria-label={t('Loading recordings')}
        className="flex flex-col gap-3 p-(--card-p)"
      >
        {[0, 1, 2, 3, 4].map((i) => (
          <Skeleton key={i} className="h-14 w-full" />
        ))}
      </div>
    )
  } else if (pages.error) {
    body = (
      <EmptyState
        error
        title={t("Recordings couldn't load.")}
        onRetry={() => pages.refetch()}
        details={pages.error instanceof Error ? pages.error.message : undefined}
      >
        {pages.error instanceof ApiError && pages.error.status === 429
          ? t('Too many queries right now; try again in a few seconds.')
          : undefined}
      </EmptyState>
    )
  } else if (rows.length === 0) {
    body = <NoRecordings on={hasFeature(site, 'recordings')} siteId={site.id} />
  } else {
    body = (
      <>
        <ol aria-label={t('Recordings, newest first')} className="@container">
          {rows.map((r, i) => {
            const day = shortDay(r.start, tz)
            const prev = rows[i - 1]
            return (
              <Fragment key={r.id}>
                {(!prev || shortDay(prev.start, tz) !== day) && (
                  <li
                    aria-hidden="true"
                    className={cn(
                      'border-b bg-subtle px-(--card-p) py-1.5 text-headline text-fg-muted',
                      i === 0 && 'rounded-t-lg',
                    )}
                  >
                    {day}
                  </li>
                )}
                <RecordingRow recording={r} siteId={site.id} tz={tz} />
              </Fragment>
            )
          })}
        </ol>
        <div className="flex justify-center border-t px-(--card-p) py-3">
          {pages.hasNextPage ? (
            <Button loading={pages.isFetchingNextPage} onClick={() => void pages.fetchNextPage()}>
              {t('Load {PAGE_SIZE} more', { PAGE_SIZE })}
            </Button>
          ) : (
            <p className="text-caption text-fg-muted">
              {rows.length === 1
                ? t('The only recording in this period')
                : t('All {length} recordings in this period', { length: rows.length })}
            </p>
          )}
        </div>
      </>
    )
  }

  const narrow = (className: string) => (wide ? className : 'min-w-0 flex-1')
  const filters = site.visitor_log_enabled && (
    <>
      <Select
        aria-label={t('Minimum length')}
        className={narrow('w-36')}
        value={String(s.dur ?? 0)}
        onValueChange={(v) => set({ dur: Number(v) || undefined })}
        options={LENGTHS.map((n) => ({
          value: String(n),
          label: n ? t('{length} or longer', { length: formatDuration(n) }) : t('Any length'),
        }))}
      />
      <Select
        aria-label={t('Minimum pages')}
        className={narrow('w-36')}
        value={String(s.pages ?? 0)}
        onValueChange={(v) => set({ pages: Number(v) || undefined })}
        options={PAGES.map((n) => ({
          value: String(n),
          label: n ? t('{count}+ pages', { count: n }) : t('Any pages'),
        }))}
      />
    </>
  )

  return (
    <>
      {/* Phones: the head row has no room beside the title, so the two list filters get a row of their own. */}
      <SiteToolbar
        title={t('Recordings')}
        compare={false}
        scope={site.visitor_log_enabled}
        share={false}
        actions={wide && filters}
      />
      {!wide && filters && <div className="mb-3 flex gap-2">{filters}</div>}
      {!site.visitor_log_enabled ? (
        <EmptyState size="page" title={t('The visits log is off')}>
          {t(
            'Recordings are visitor-level data. An admin can turn it on under Settings › General.',
          )}
        </EmptyState>
      ) : isNoAccess(pages.error) ? (
        <EmptyState size="page" title={t("Visitor-level data isn't included in your access")}>
          {t(
            'Recordings need the visitor data permission for this website. Ask an owner or admin of the organization to add it to your role.',
          )}
        </EmptyState>
      ) : (
        <>
          <p className="mb-3 flex items-center gap-1.5 text-caption text-fg-muted">
            <ShieldCheck aria-hidden="true" className="size-3.5 text-fg-subtle" />
            {t('Consented visits only, inputs masked. Every view is recorded in the audit log.')}
          </p>
          <Card>{body}</Card>
        </>
      )}
    </>
  )
}

/** The empty list: says why there is nothing, and where to switch the feature on. */
function NoRecordings({ on, siteId }: { on: boolean; siteId: number }) {
  const canManage = useCan('sites:manage')
  // A cookieless website ignores consent, so the feature alone records nothing (docs/tracking/recordings.md).
  const cookieless = usePrivacy(on ? siteId : undefined).data?.consent_mode === 'cookieless'
  if (on)
    return (
      <EmptyState title={t('No recordings in this period')}>
        {cookieless
          ? t(
              'Nothing is recorded: the consent mode is “Cookieless only”, which ignores consent, and recordings need consent. Choose another consent mode under Privacy to record.',
            )
          : t('Only visitors who consent are recorded, and only the sampled share of them.')}
      </EmptyState>
    )
  return (
    <EmptyState
      title={t('Session recordings are off')}
      link={
        canManage && (
          <Link
            to="/settings/$pane"
            params={{ pane: 'features' }}
            className="underline underline-offset-2"
          >
            {t('Turn on in Settings')}
          </Link>
        )
      }
    >
      {t('Turn on Recordings under Settings › Features, then update the snippet.')}
    </EmptyState>
  )
}

/** One recording: the whole row opens the player; its visit's source, place and device beside it. */
function RecordingRow({
  recording: r,
  siteId,
  tz,
}: {
  recording: Recording
  siteId: number
  tz: string
}) {
  const v = r.visit
  const first = r.paths[0] ?? ''
  const last = r.paths.length > 1 ? r.paths[r.paths.length - 1] : ''
  return (
    <li className="relative border-b last:border-b-0">
      <div className="grid grid-cols-[7rem_minmax(0,1fr)] gap-x-4 gap-y-1 px-(--card-p) py-2 hover:bg-muted/60 @4xl:grid-cols-[9rem_minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)]">
        <div className="row-span-2 flex flex-col @4xl:row-span-1">
          <Link
            to="/sites/$siteId/recordings/$recordingId"
            params={{ siteId: String(siteId), recordingId: r.id }}
            aria-label={t('Watch the recording at {clock}, {length}, {count} pages', {
              clock: clock(r.start, tz),
              length: formatDuration(r.duration),
              count: r.pages,
            })}
            className="flex items-center gap-1 self-start rounded-sm text-body font-medium text-fg after:absolute after:inset-0 after:content-[''] focus-visible:outline-offset-2"
          >
            <Play aria-hidden="true" className="size-3.5 shrink-0 text-fg-subtle" />
            <time dateTime={r.start} title={fullTime(r.start, tz)} className="tabular-nums">
              {clock(r.start, tz)}
            </time>
          </Link>
          <span className="pl-[1.125rem] text-caption text-fg-muted tabular-nums">
            {formatDuration(r.duration)} · {t('{count} pages', { count: r.pages })}
          </span>
        </div>
        <p className="min-w-0 text-body text-fg">
          <span title={first} className="inline-block max-w-full [overflow-wrap:anywhere]">
            {middleTruncate(first || t('(no page)'), 40)}
          </span>
          {last && (
            <>
              <span aria-hidden="true" className="px-1.5 text-fg-subtle">
                →
              </span>
              <span className="sr-only"> {t('to')} </span>
              <span title={last} className="inline-block max-w-full [overflow-wrap:anywhere]">
                {middleTruncate(last, 40)}
              </span>
            </>
          )}
        </p>
        {v ? (
          <>
            <div className="min-w-0 text-callout text-fg-muted @4xl:col-start-3 @4xl:row-start-1">
              <p className="truncate" title={sourceText(v)}>
                {sourceText(v)}
              </p>
              <p className="truncate">{placeText(v)}</p>
            </div>
            <p className="col-start-2 flex min-w-0 items-center gap-1.5 text-callout text-fg-muted @4xl:col-start-4 @4xl:row-start-1">
              <DeviceIcon type={v.device_type} />
              <span className="truncate">{deviceText(v)}</span>
            </p>
          </>
        ) : (
          <p className="col-start-2 text-callout text-fg-muted @4xl:col-span-2 @4xl:col-start-3 @4xl:row-start-1">
            {t('Its visit is no longer stored.')}
          </p>
        )}
      </div>
    </li>
  )
}
