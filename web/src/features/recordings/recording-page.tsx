import { Link } from '@tanstack/react-router'
import { Pause, Play } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import type { Replayer } from 'rrweb'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid } from '@/components/ui/card-grid'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import {
  clock,
  DeviceIcon,
  deviceText,
  fullTime,
  offset,
  placeText,
  sourceText,
} from '@/features/visits/visit-row'
import { pseudonym } from '@/features/visits/visits-api'
import { ApiError } from '@/lib/api/client'
import { ymd } from '@/lib/dates'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  isNoAccess,
  META,
  type PageChange,
  pageChanges,
  type RecordedEvent,
  type Recording,
  useRecording,
  useRecordingEvents,
} from './recordings-api'

type Speed = '1' | '2' | '4' | '8'
const SPEEDS: Speed[] = ['1', '2', '4', '8']

/**
 * Behavior › Recordings › one recording: the rrweb player (skips inactivity by default, speed,
 * timeline with the page loads) beside the pages and the visit. The recorded events come from the
 * session-only events endpoint; masked text and inputs stay masked in the replay.
 */
export function RecordingPage({ recordingId }: { recordingId: string }) {
  const { site } = useSite()
  const tz = site.timezone || 'UTC'
  const meta = useRecording(site.id, recordingId)
  const events = useRecordingEvents(site.id, recordingId)
  const [seek, setSeek] = useState<{ at: number }>()
  const title = meta.data
    ? t('Recording at {clock}', { clock: clock(meta.data.start, tz) })
    : t('Recording')
  const crumbs = [
    {
      label: t('Recordings'),
      link: { to: '/sites/$siteId/recordings', params: { siteId: String(site.id) } },
    },
    { label: title },
  ]
  const toolbar = <SiteToolbar title={title} crumbs={crumbs} scope={false} share={false} />
  const err = meta.error ?? events.error
  if (err) {
    const gone = err instanceof ApiError && err.status === 404
    return (
      <>
        {toolbar}
        {isNoAccess(err) ? (
          <EmptyState size="page" title={t("Visitor-level data isn't included in your access")} />
        ) : gone ? (
          <EmptyState size="page" title={t('Recording not found')}>
            {t('It was deleted, has expired or belongs to another website.')}
          </EmptyState>
        ) : (
          <EmptyState
            error
            title={t("This recording couldn't load.")}
            onRetry={() => {
              void meta.refetch()
              void events.refetch()
            }}
          />
        )}
      </>
    )
  }
  return (
    <>
      {toolbar}
      <CardGrid layout="8-4">
        <Card>
          <CardContent className="pt-(--card-p)">
            {events.data ? (
              <Player events={events.data} seek={seek} />
            ) : (
              <Skeleton className="aspect-video w-full" />
            )}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>{t('Pages')}</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            {events.data ? (
              <Pages pages={pageChanges(events.data)} onSeek={(at) => setSeek({ at })} />
            ) : (
              <Skeleton className="h-24 w-full" />
            )}
            {meta.data && <VisitFacts recording={meta.data} siteId={site.id} tz={tz} />}
          </CardContent>
        </Card>
      </CardGrid>
    </>
  )
}

/** The page loads in order; each jumps the player there. */
function Pages({ pages, onSeek }: { pages: PageChange[]; onSeek: (at: number) => void }) {
  return (
    <ol className="flex flex-col">
      {pages.map((p, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: page loads have no id; the order is fixed.
        <li key={i}>
          <button
            type="button"
            onClick={() => onSeek(p.at)}
            className="grid w-full grid-cols-[3rem_minmax(0,1fr)] items-baseline gap-x-3 rounded-sm py-1.5 text-left hover:bg-muted"
          >
            <span className="text-caption text-fg-subtle tabular-nums">
              {offset(Math.floor(p.at / 1000))}
            </span>
            <span className="truncate text-body text-fg" title={p.path}>
              {p.path || t('(no path)')}
            </span>
          </button>
        </li>
      ))}
    </ol>
  )
}

/** The visit of the recording, as in the visits log, with a link to the visitor's profile. */
function VisitFacts({
  recording,
  siteId,
  tz,
}: {
  recording: Recording
  siteId: number
  tz: string
}) {
  const v = recording.visit
  if (!v) return <p className="text-callout text-fg-muted">{t('Its visit is no longer stored.')}</p>
  const day = ymd(new Date(v.start), tz)
  return (
    <section
      aria-label={t('Visit')}
      className="flex flex-col gap-1 border-t pt-3 text-callout text-fg-muted"
    >
      <time dateTime={v.start} className="text-body text-fg">
        {fullTime(v.start, tz)}
      </time>
      <p className="truncate" title={sourceText(v)}>
        {sourceText(v)}
      </p>
      <p className="truncate">{placeText(v)}</p>
      <p className="flex min-w-0 items-center gap-1.5">
        <DeviceIcon type={v.device_type} />
        <span className="truncate">{deviceText(v)}</span>
      </p>
      <Link
        to="/sites/$siteId/visits"
        params={{ siteId: String(siteId) }}
        search={{ from: day, to: day, visitor: v.visitor_id } as never}
        className="self-start font-mono text-caption underline decoration-border-input underline-offset-[3px] hover:text-fg"
      >
        {t('Visitor {pseudonym}', { pseudonym: pseudonym(v.visitor_id) })}
      </Link>
    </section>
  )
}

/** The rrweb replayer, scaled to the card's width, with its controls. */
function Player({ events, seek }: { events: RecordedEvent[]; seek?: { at: number } }) {
  const box = useRef<HTMLDivElement>(null)
  const stage = useRef<HTMLDivElement>(null)
  const [player, setPlayer] = useState<Replayer>()
  const [playing, setPlaying] = useState(false)
  const [time, setTime] = useState(0)
  const [speed, setSpeed] = useState<Speed>('1')
  const [skip, setSkip] = useState(true)
  const [scale, setScale] = useState(1)
  const total = Math.max(0, (events.at(-1)?.timestamp ?? 0) - (events[0]?.timestamp ?? 0))
  const size = useMemo(() => {
    const m = events.find((e) => e.type === META && e.data?.width)
    return { w: m?.data?.width ?? 1280, h: m?.data?.height ?? 800 }
  }, [events])
  const pages = useMemo(() => pageChanges(events), [events])

  useEffect(() => {
    let r: Replayer | undefined
    let cancelled = false
    void Promise.all([import('rrweb'), import('rrweb/dist/style.css')]).then(([{ Replayer }]) => {
      if (cancelled || !stage.current) return
      r = new Replayer(events as never, {
        root: stage.current,
        skipInactive: true,
        mouseTail: false,
        showWarning: false,
        triggerFocus: false,
      })
      r.on('finish', () => setPlaying(false))
      r.pause(0)
      setPlayer(r)
    })
    return () => {
      cancelled = true
      r?.destroy()
    }
  }, [events])

  // Fit the card's width and most of the window's height, never enlarged: a phone recording would
  // otherwise grow to twice its size and push the controls below the fold.
  useEffect(() => {
    const el = box.current
    if (!el) return
    const fit = () =>
      setScale(Math.min(1, el.clientWidth / size.w, (window.innerHeight * 0.6) / size.h))
    const o = new ResizeObserver(fit)
    o.observe(el)
    addEventListener('resize', fit)
    return () => {
      o.disconnect()
      removeEventListener('resize', fit)
    }
  }, [size.w, size.h])

  useEffect(() => {
    if (!playing || !player) return
    const id = setInterval(() => setTime(player.getCurrentTime()), 200)
    return () => clearInterval(id)
  }, [playing, player])

  useEffect(
    () => player?.setConfig({ speed: Number(speed), skipInactive: skip }),
    [player, speed, skip],
  )

  const go = (at: number) => {
    setTime(at)
    if (playing) player?.play(at)
    else player?.pause(at)
  }
  // biome-ignore lint/correctness/useExhaustiveDependencies: runs for a new seek request only.
  useEffect(() => {
    if (seek) go(seek.at)
  }, [seek])

  const toggle = () => {
    setPlaying(!playing)
    if (playing) player?.pause()
    else player?.play(time >= total ? 0 : time)
  }

  return (
    <div className="flex flex-col gap-3">
      <div
        ref={box}
        className="flex w-full justify-center overflow-hidden rounded-md border bg-subtle"
      >
        <div className="overflow-hidden" style={{ width: size.w * scale, height: size.h * scale }}>
          <div
            ref={stage}
            aria-label={t('Recording')}
            role="img"
            style={{
              width: size.w,
              height: size.h,
              transform: `scale(${scale})`,
              transformOrigin: '0 0',
            }}
          />
        </div>
      </div>
      <div className="relative pb-2">
        <input
          type="range"
          min={0}
          max={total}
          step={100}
          value={Math.min(time, total)}
          onChange={(e) => go(Number(e.target.value))}
          aria-label={t('Position')}
          aria-valuetext={`${offset(Math.floor(time / 1000))} / ${offset(Math.floor(total / 1000))}`}
          className="w-full accent-fg"
        />
        {pages.slice(1).map((p, i) => (
          <span
            // biome-ignore lint/suspicious/noArrayIndexKey: page loads have no id; the order is fixed.
            key={i}
            aria-hidden="true"
            className="absolute bottom-0 h-1.5 w-px bg-fg-muted"
            style={{ left: `${total ? (p.at / total) * 100 : 0}%` }}
          />
        ))}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button
          size="sm"
          onClick={toggle}
          disabled={!player}
          aria-label={playing ? t('Pause') : t('Play')}
        >
          {playing ? <Pause aria-hidden="true" /> : <Play aria-hidden="true" />}
        </Button>
        <span className="text-callout text-fg-muted tabular-nums">
          {offset(Math.floor(Math.min(time, total) / 1000))} / {offset(Math.floor(total / 1000))}
        </span>
        <span className="flex-1" />
        <Button
          size="sm"
          aria-pressed={skip}
          onClick={() => setSkip((s) => !s)}
          className={cn('aria-pressed:bg-selected')}
        >
          {t('Skip inactivity')}
        </Button>
        <SegmentedControl
          label={t('Speed')}
          value={speed}
          onValueChange={setSpeed}
          options={SPEEDS.map((s) => ({ value: s, label: `${s}×` }))}
        />
      </div>
    </div>
  )
}
