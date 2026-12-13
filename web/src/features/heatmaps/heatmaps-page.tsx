import { Link, useSearch } from '@tanstack/react-router'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid, Stack } from '@/components/ui/card-grid'
import { Combobox } from '@/components/ui/combobox'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Skeleton } from '@/components/ui/skeleton'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { ApiError } from '@/lib/api/client'
import { formatCount, formatPercent, middleTruncate } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import {
  type Device,
  FRAME_WIDTH,
  frameSrc,
  type Heatmap,
  type HeatmapType,
  overlayMessage,
  useHeatmap,
} from './heatmaps-api'

export interface HeatmapsSearch {
  url?: string
  device?: 'tablet' | 'mobile'
  type?: 'move' | 'scroll'
}

/** How long the framed page has to answer the overlay handshake before the page counts as not framable. */
const HANDSHAKE_MS = 8000
/** Height of the framed viewport in CSS px (before scaling to the card). */
const FRAME_HEIGHT = 760
/** Rows of the two ranked tables: equal, so the cards line up. */
const ROWS = 10

/** A page URL as shown: without the scheme. */
const shortUrl = (u: string) => u.replace(/^https?:\/\//, '')

/**
 * Behavior › Heatmaps: clicks, mouse moves and scroll reach of one page and device class, drawn on
 * the live page in a frame (the tracker there renders it), with the most-clicked elements and the
 * scroll reach as tables, which also stand in when the page can't be framed. URL state: `url`,
 * `device`, `type`.
 */
export function HeatmapsPage() {
  const { site, base, period, setSearch } = useSite()
  const s = useSearch({ strict: false }) as HeatmapsSearch
  const device: Device = s.device ?? 'desktop'
  const type: HeatmapType = s.type ?? 'click'
  const q = useHeatmap(site.id, {
    ...(s.url ? { url: s.url } : {}),
    device,
    type,
    from: period.from,
    to: period.to,
    timezone: base.timezone,
  })
  const set = (patch: Partial<Record<keyof HeatmapsSearch, string | undefined>>) =>
    setSearch(patch as never)
  const data = q.data
  const options = useMemo(
    () =>
      (data?.pages ?? []).map((p) => ({
        value: p.url,
        label: shortUrl(p.url),
        hint: t('{count} page loads', { count: p.views }),
      })),
    [data?.pages],
  )

  let frame: React.ReactNode
  if (q.isPending) frame = <Skeleton className="h-96 w-full" />
  else if (q.isError)
    frame = (
      <EmptyState
        error
        title={t("The heatmap couldn't load.")}
        className="px-0"
        onRetry={() => q.refetch()}
        details={q.error instanceof Error ? q.error.message : undefined}
      >
        {q.error instanceof ApiError && q.error.status === 429
          ? t('Too many queries right now; try again in a few seconds.')
          : undefined}
      </EmptyState>
    )
  else if (!data?.pages.length) frame = <NoHeatmapData />
  // The page has loads on other device classes only: one line, not an unmarked page and two empty tables.
  else if (!data.views)
    frame = (
      <EmptyState
        title={t('No sampled page loads of this page on this device class')}
        className="px-0"
      />
    )
  else frame = <Overlay heatmap={data} device={device} />
  const shown = Boolean(data?.pages.length && data.views)

  return (
    <>
      <SiteToolbar title={t('Heatmaps')} compare={false} filters={false} />
      <Stack>
        <Card>
          <CardHeader>
            <div className="flex min-w-0 flex-1 basis-[min(18rem,100%)] items-center gap-2">
              <span id="heatmap-page-label" className="text-headline text-fg-muted">
                {t('Page')}
              </span>
              <Combobox
                label={t('Page')}
                value={data?.url || undefined}
                onValueChange={(v) => set({ url: v })}
                options={options}
                placeholder={q.isPending ? t('Loading pages…') : t('Choose a page')}
                searchPlaceholder={t('Search pages…')}
                emptyText={t('No page matches')}
                className="min-w-0 max-w-96 flex-1 shrink"
                aria-describedby="heatmap-page-label"
              />
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <SegmentedControl
                label={t('Device')}
                value={device}
                onValueChange={(v) => set({ device: v === 'desktop' ? undefined : v })}
                options={[
                  { value: 'desktop', label: t('Desktop') },
                  { value: 'tablet', label: t('Tablet') },
                  { value: 'mobile', label: t('Mobile') },
                ]}
              />
              <SegmentedControl
                label={t('Heatmap')}
                value={type}
                onValueChange={(v) => set({ type: v === 'click' ? undefined : v })}
                options={[
                  { value: 'click', label: t('Clicks') },
                  { value: 'move', label: t('Moves') },
                  { value: 'scroll', label: t('Scroll') },
                ]}
              />
            </div>
          </CardHeader>
          <CardContent>{frame}</CardContent>
          {data && shown && (
            <CardFooter className="text-callout font-normal text-fg-muted">
              {t(
                '{views} sampled page loads and {clicks} clicks on this device class. Desktop is 1024 px wide and more, tablet 768 to 1023 px, mobile less.',
                { views: formatCount(data.views), clicks: formatCount(data.clicks) },
              )}
            </CardFooter>
          )}
        </Card>
        {data && shown && (
          <CardGrid layout="6-6">
            <ElementsCard heatmap={data} busy={q.isPlaceholderData} />
            <ScrollCard heatmap={data} busy={q.isPlaceholderData} />
          </CardGrid>
        )}
      </Stack>
    </>
  )
}

function NoHeatmapData() {
  const { site } = useSite()
  return (
    <EmptyState title={t('No heatmap data in this period')} className="px-0">
      {tr(
        'Heatmaps record a sample of page loads once Heatmaps is on in {link} and the updated snippet is on {domain}.',
        {
          link: (
            <Link
              to="/settings/$pane"
              params={{ pane: 'features' }}
              className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('Settings › Features')}
            </Link>
          ),
          domain: site.domain,
        },
      )}
    </EmptyState>
  )
}

/**
 * The live page in a frame, scaled to the card, with the heatmap drawn by the tracker inside it. The
 * frame gets data only after it answered the handshake from the origin the API checked against the
 * website's hosts (docs/tracking/heatmaps.md#security); without an answer in time the tables stand in.
 */
function Overlay({ heatmap, device }: { heatmap: Heatmap; device: Device }) {
  const src = frameSrc(heatmap.url, heatmap.frame_origin, window.location.origin)
  const origin = heatmap.frame_origin ?? ''
  const frame = useRef<HTMLIFrameElement>(null)
  const box = useRef<HTMLDivElement>(null)
  const [state, setState] = useState<'loading' | 'ready' | 'blocked'>('loading')
  const [scale, setScale] = useState(1)
  const width = FRAME_WIDTH[device]

  useEffect(() => {
    if (!src) return
    setState('loading')
    const onMessage = (e: MessageEvent) => {
      if (
        e.source === frame.current?.contentWindow &&
        e.origin === origin &&
        e.data?.adnek === 'heatmap-ready'
      )
        setState('ready')
    }
    addEventListener('message', onMessage)
    const timer = setTimeout(() => setState((v) => (v === 'loading' ? 'blocked' : v)), HANDSHAKE_MS)
    return () => {
      removeEventListener('message', onMessage)
      clearTimeout(timer)
    }
  }, [src, origin])

  const message = useMemo(() => overlayMessage(heatmap), [heatmap])
  useEffect(() => {
    if (state === 'ready') frame.current?.contentWindow?.postMessage(message, origin)
  }, [state, message, origin])

  useEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(([e]) => e && setScale(Math.min(1, e.contentRect.width / width)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [width])

  if (!src)
    return (
      <Banner>
        {t(
          'This page is not on the domain or an allowed host of the website, so it isn’t shown here. The tables below hold its data.',
        )}
      </Banner>
    )
  return (
    <div ref={box} className="flex flex-col gap-3">
      {state === 'blocked' && (
        <Banner>
          {t(
            'The page didn’t answer. It may not allow framing (X-Frame-Options or CSP frame-ancestors) or not load the current snippet. The tables below hold its data.',
          )}
        </Banner>
      )}
      <div
        hidden={state === 'blocked'}
        className="mx-auto overflow-hidden rounded-md border"
        style={{ width: width * scale, height: FRAME_HEIGHT * scale }}
      >
        <iframe
          ref={frame}
          key={src}
          src={src}
          title={t('Heatmap of {page}', { page: shortUrl(heatmap.url) })}
          sandbox="allow-scripts allow-same-origin"
          referrerPolicy="no-referrer"
          className="origin-top-left border-0"
          style={{ width, height: FRAME_HEIGHT, transform: `scale(${scale})` }}
        />
      </div>
    </div>
  )
}

type ElementRow = Heatmap['elements'][number]
type ReachRow = Heatmap['scroll'][number]

function ElementsCard({ heatmap, busy }: { heatmap: Heatmap; busy: boolean }) {
  return (
    <Card aria-busy={busy || undefined}>
      <CardHeader>
        <CardTitle>{t('Most-clicked elements')}</CardTitle>
      </CardHeader>
      <CardContent className="px-0 pb-0">
        <DataTable<ElementRow>
          caption={t('Most-clicked elements')}
          rows={heatmap.elements.slice(0, ROWS)}
          rowId={(r) => r.selector}
          share={{ value: (r) => r.clicks, total: heatmap.clicks }}
          shareBase={t('clicks')}
          sort={{ id: 'clicks', desc: true }}
          columns={[
            {
              id: 'selector',
              header: t('Element'),
              kind: 'dimension',
              sortable: false,
              value: (r) => r.selector,
              title: (r) => r.selector,
              render: (r) => <code>{middleTruncate(r.selector, 44)}</code>,
            },
            {
              id: 'clicks',
              header: t('Clicks'),
              kind: 'metric',
              sortable: false,
              value: (r) => r.clicks,
              render: (r) => formatCount(r.clicks),
            },
          ]}
          empty={<EmptyState title={t('No clicks on this device class')} />}
        />
      </CardContent>
    </Card>
  )
}

function ScrollCard({ heatmap, busy }: { heatmap: Heatmap; busy: boolean }) {
  return (
    <Card aria-busy={busy || undefined}>
      <CardHeader>
        <CardTitle>{t('Scroll reach')}</CardTitle>
      </CardHeader>
      <CardContent className="px-0 pb-0">
        <DataTable<ReachRow>
          caption={t('Scroll reach')}
          rows={heatmap.views ? heatmap.scroll : []}
          rowId={(r) => String(r.depth)}
          share={{ value: (r) => r.views, total: heatmap.views }}
          shareBase={t('page loads')}
          sort={{ id: 'depth', desc: false }}
          columns={[
            {
              id: 'depth',
              header: t('Page height'),
              kind: 'dimension',
              sortable: false,
              value: (r) => r.depth,
              render: (r) => t('Top {depth}', { depth: formatPercent(r.depth / 100) }),
            },
            {
              id: 'views',
              header: t('Page loads'),
              kind: 'metric',
              sortable: false,
              value: (r) => r.views,
              render: (r) => formatCount(r.views),
            },
          ]}
          empty={<EmptyState title={t('No page loads on this device class')} />}
        />
      </CardContent>
    </Card>
  )
}
