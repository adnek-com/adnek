import { useQuery } from '@tanstack/react-query'
import { useLayoutEffect, useRef, useState } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { CardGrid } from '@/components/ui/card-grid'
import { DataTable } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { ribbonPath } from '@/features/transitions/transitions-model'
import { api, toRecords, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { Period } from '@/lib/dates'
import { formatCount, formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { layoutNetwork, type NetEdge, type NetNode, sankeyRows } from './site-network-model'

/** Map box: the card's width (so labels keep their 12 px), 0.6 of it high within 260–320 px. */
const MAP_W = 560
const mapHeight = (w: number) => Math.round(Math.min(320, Math.max(260, w * 0.6)))

/** Traffic between an organization's websites or a group's members (GET /api/v1/own-website-traffic). */
export function useSiteNetwork(siteIds: number[], period: Period | undefined, timezone: string) {
  return useQuery({
    queryKey: ['own-website-traffic', siteIds, period, timezone],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/own-website-traffic', {
          params: {
            query: {
              site_ids: siteIds,
              from: period?.from as string,
              to: period?.to as string,
              timezone,
            },
          },
          querySerializer: { array: { style: 'form', explode: false } },
        }),
      ),
    enabled: siteIds.length >= 2 && period !== undefined,
    staleTime: 60_000,
  })
}

const nameOf = (nodes: NetNode[], id: number) =>
  nodes.find((n) => n.site_id === id)?.name ?? t('Other websites')

/** "Blog → Shop: 312 visits, 18 conversions, 40 outlink clicks, 6.2% of Blog's visits." */
export function describeEdge(nodes: NetNode[], e: NetEdge): string {
  const parts = [t('{count} visits', { count: e.visits })]
  if (e.conversions) parts.push(t('{count} converted', { count: e.conversions }))
  if (e.outlinks)
    parts.push(
      e.outlinks === 1
        ? t('{outlinks} outlink click', { outlinks: formatCount(e.outlinks) })
        : t('{outlinks} outlink clicks', { outlinks: formatCount(e.outlinks) }),
    )
  const rate =
    e.click_through_rate != null
      ? t(", {percent} of {nameOf}'s visits", {
          percent: formatPercent(e.click_through_rate / 100),
          nameOf: nameOf(nodes, e.from),
        })
      : ''
  return `${nameOf(nodes, e.from)} → ${nameOf(nodes, e.to)}: ${parts.join(', ')}${rate}.`
}

/**
 * the site network, level 1. Left: the map (or its table), nodes = sites
 * sized by visits, edges = visits by referrer plus outlink clicks, strongest only. Right: where the
 * visitors of one site come from, own sites against external sources. Calm by default: one accent
 * (the own network), everything else in neutral ink; hover or focus a site to see only its edges.
 */
export function SiteNetwork({
  siteIds,
  period,
  timezone,
}: {
  siteIds: number[]
  period?: Period
  timezone: string
}) {
  const net = useSiteNetwork(siteIds, period, timezone)
  const [view, setView] = useState<'map' | 'table'>('map')
  const nodes = (net.data?.nodes ?? []) as NetNode[]
  const edges = (net.data?.edges ?? []) as NetEdge[]
  const real = nodes.filter((n) => n.site_id !== 0)
  const [focusId, setFocusId] = useState<number>()
  // The sankey's site: the chosen one, else the one with the most arrivals from own sites.
  const inbound = (id: number) => edges.filter((e) => e.to === id).reduce((s, e) => s + e.visits, 0)
  const target =
    real.find((n) => n.site_id === focusId) ??
    [...real].sort((a, b) => inbound(b.site_id) - inbound(a.site_id))[0]
  if (siteIds.length < 2) return null
  return (
    <section aria-labelledby="site-network-title" className="mt-8 flex flex-col gap-3">
      <h2 id="site-network-title" className="text-title2 text-fg">
        {t('Traffic between own websites')}
      </h2>
      <CardGrid layout="6-6">
        <Card>
          <CardHeader>
            <CardTitle as="h3">{t('From website to website')}</CardTitle>
            <SegmentedControl
              label={t('Show as')}
              value={view}
              onValueChange={setView}
              options={[
                { value: 'map', label: t('Map') },
                { value: 'table', label: t('Table') },
              ]}
            />
          </CardHeader>
          <CardContent className="flex flex-1 flex-col">
            {net.isPending ? (
              <Skeleton className="h-64 rounded-md" />
            ) : net.isError ? (
              <EmptyState
                error
                className="px-0"
                title={t('Traffic between own websites couldn’t load')}
                onRetry={() => net.refetch()}
                details={net.error.message}
              />
            ) : edges.length === 0 ? (
              <p className="text-callout text-fg-muted">
                {t(
                  'No visits between your websites in this period. Links from one of your websites to another show up here.',
                )}
              </p>
            ) : view === 'map' ? (
              <NetworkMap nodes={nodes} edges={edges} />
            ) : (
              <NetworkTable nodes={nodes} edges={edges} />
            )}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle as="h3">{t('Where visitors come from')}</CardTitle>
            {real.length > 0 && target && (
              <Select
                aria-label={t('Website or app')}
                value={String(target.site_id)}
                onValueChange={(v) => setFocusId(Number(v))}
                options={real.map((n) => ({ value: String(n.site_id), label: n.name }))}
                className="w-48"
              />
            )}
          </CardHeader>
          <CardContent className="flex flex-1 flex-col">
            {net.isError ? (
              // UX-04: never an endless skeleton when the network failed.
              <EmptyState
                error
                className="px-0"
                title={t('Traffic between own websites couldn’t load')}
                onRetry={() => net.refetch()}
              />
            ) : target ? (
              <SourcesFlow
                site={target}
                nodes={nodes}
                edges={edges}
                period={period}
                timezone={timezone}
              />
            ) : (
              <Skeleton className="h-64 rounded-md" />
            )}
          </CardContent>
        </Card>
      </CardGrid>
    </section>
  )
}

/** Wording of a map whose numbers are not visits (site groups' person flows). */
export interface MapText {
  edge: (nodes: NetNode[], e: NetEdge) => string
  node: (n: NetNode, arrivals: number) => string
  value: (n: NetNode) => string
}

export function NetworkMap({
  nodes,
  edges,
  text,
}: {
  nodes: NetNode[]
  edges: NetEdge[]
  text?: MapText
}) {
  const box = useRef<HTMLDivElement>(null)
  const [w, setW] = useState(MAP_W)
  useLayoutEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver !== 'function') return
    const ro = new ResizeObserver(() => setW(Math.max(280, Math.round(el.clientWidth))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const h = mapHeight(w)
  const map = layoutNetwork(nodes, edges, w, h)
  const [hl, setHl] = useState<{ node?: number; edge?: string }>({})
  const edgeKey = (e: NetEdge) => `${e.from}>${e.to}`
  const active = (e: NetEdge) =>
    hl.edge
      ? hl.edge === edgeKey(e)
      : hl.node !== undefined && (e.from === hl.node || e.to === hl.node)
  const any = hl.edge !== undefined || hl.node !== undefined
  const shownEdge = map.edges.find((e) => edgeKey(e) === hl.edge)
  const shownNode = map.nodes.find((n) => n.site_id === hl.node)
  const arrivals = shownNode
    ? edges.filter((e) => e.to === shownNode.site_id).reduce((s, e) => s + e.visits, 0)
    : 0
  const status = shownEdge
    ? (text?.edge ?? describeEdge)(nodes, shownEdge)
    : shownNode && text
      ? text.node(shownNode, arrivals)
      : shownNode
        ? t('{name}: {visits} visits, {value}.', {
            name: shownNode.name,
            visits: formatCount(shownNode.visits),
            value: arrivals
              ? t('{count} from your other websites', { count: arrivals })
              : t('none from your other websites'),
          })
        : map.edges.length === 1
          ? t(
              '{length} strongest connection{value}. Hover or focus a website to see its traffic.',
              {
                length: map.edges.length,
                value:
                  map.hidden > 0
                    ? `; ${t('{count} more in the table', { count: map.hidden })}`
                    : '',
              },
            )
          : t(
              '{length} strongest connections{value}. Hover or focus a website to see its traffic.',
              {
                length: map.edges.length,
                value:
                  map.hidden > 0
                    ? `; ${t('{count} more in the table', { count: map.hidden })}`
                    : '',
              },
            )
  return (
    <div ref={box} className="flex flex-col gap-2">
      <svg
        viewBox={`0 0 ${w} ${h}`}
        className="h-auto w-full overflow-visible"
        aria-label={t(
          'Map of the traffic between your websites; the table view lists every connection',
        )}
        onMouseLeave={() => setHl({})}
      >
        <g>
          {map.edges.map((e) => {
            const on = active(e)
            return (
              <g key={edgeKey(e)}>
                <path
                  d={e.path}
                  fill="none"
                  strokeLinecap="round"
                  className="forced-colors:stroke-[CanvasText]"
                  style={{
                    stroke: on ? 'var(--series-1)' : 'var(--fg-subtle)',
                    strokeOpacity: on ? 0.9 : any ? 0.12 : 0.45,
                    strokeWidth: e.width,
                  }}
                />
                <path
                  d="M-6,-3.5 L0,0 L-6,3.5 Z"
                  transform={`translate(${e.tip.x},${e.tip.y}) rotate(${e.tip.angle})`}
                  style={{
                    fill: on ? 'var(--series-1)' : 'var(--fg-subtle)',
                    fillOpacity: on ? 0.9 : any ? 0.12 : 0.6,
                  }}
                />
                {/* Hit target wider than the mark (dataviz: no pinpoint hover). Mouse only: keyboard
                    users reach the same text through the site nodes and the table view. */}
                {/* biome-ignore lint/a11y/noStaticElementInteractions: mouse-only hover enhancement. */}
                <path
                  d={e.path}
                  fill="none"
                  stroke="transparent"
                  strokeWidth={14}
                  onMouseEnter={() => setHl({ edge: edgeKey(e) })}
                />
              </g>
            )
          })}
        </g>
        {map.nodes.map((n) => {
          const on = hl.node === n.site_id
          const below = n.y >= h / 2
          return (
            // biome-ignore lint/a11y/useSemanticElements: an SVG node; a <button> can't live in <svg>.
            <g
              key={n.site_id}
              role="button"
              tabIndex={0}
              aria-label={
                text
                  ? `${n.name}, ${text.value(n)}`
                  : t('{name}, {visits} visits', {
                      name: n.name,
                      visits: formatCount(n.visits),
                    })
              }
              onMouseEnter={() => setHl({ node: n.site_id })}
              onFocus={() => setHl({ node: n.site_id })}
              onBlur={() => setHl({})}
              className="cursor-default outline-none [&:focus-visible>circle]:stroke-(--focus-ring) [&:focus-visible>circle]:[stroke-width:3]"
            >
              <circle cx={n.x} cy={n.y} r={n.r + 6} fill="transparent" stroke="transparent" />
              <circle
                cx={n.x}
                cy={n.y}
                r={n.r}
                className="forced-colors:fill-[Canvas] forced-colors:stroke-[CanvasText]"
                style={{
                  fill: on
                    ? 'var(--series-1)'
                    : n.site_id === 0
                      ? 'var(--muted)'
                      : 'var(--selected)',
                  stroke: on ? 'var(--series-1)' : 'var(--border-strong)',
                  strokeWidth: 1,
                }}
              />
              <text
                x={n.x}
                y={below ? n.y + n.r + 16 : n.y - n.r - 22}
                textAnchor="middle"
                className="fill-fg text-caption font-medium"
              >
                {n.name}
              </text>
              {n.site_id !== 0 && (
                <text
                  x={n.x}
                  y={below ? n.y + n.r + 30 : n.y - n.r - 8}
                  textAnchor="middle"
                  className="fill-fg-muted text-caption tabular-nums"
                >
                  {text
                    ? text.value(n)
                    : t('{visits} visits', { visits: formatCount(n.visits, 'compact') })}
                </text>
              )}
            </g>
          )
        })}
      </svg>
      <p aria-live="polite" className="min-h-10 text-callout text-fg-muted">
        {status}
      </p>
    </div>
  )
}

function NetworkTable({ nodes, edges }: { nodes: NetNode[]; edges: NetEdge[] }) {
  type Row = NetEdge & { id: string; fromName: string; toName: string }
  const rows: Row[] = edges.map((e) => ({
    ...e,
    id: `${e.from}>${e.to}`,
    fromName: nameOf(nodes, e.from),
    toName: nameOf(nodes, e.to),
  }))
  return (
    <DataTable<Row>
      caption={t(
        'Traffic between your websites: visits by referrer, their conversions, outlink clicks',
      )}
      rows={rows}
      rowId={(r) => r.id}
      columns={[
        { id: 'from', header: t('From'), kind: 'dimension', value: (r) => r.fromName },
        { id: 'to', header: t('To'), kind: 'dimension', value: (r) => r.toName },
        {
          id: 'visits',
          header: t('Visits'),
          kind: 'metric',
          value: (r) => r.visits,
          render: (r) => formatCount(r.visits),
        },
        {
          id: 'conversions',
          header: t('Converted'),
          kind: 'metric',
          value: (r) => r.conversions,
          render: (r) => formatCount(r.conversions),
        },
        {
          id: 'outlinks',
          header: t('Outlinks'),
          kind: 'metric',
          value: (r) => r.outlinks,
          className: 'max-md:hidden',
          render: (r) => formatCount(r.outlinks),
        },
        {
          id: 'rate',
          header: t('Click-through'),
          kind: 'metric',
          value: (r) => r.click_through_rate ?? -1,
          className: 'max-lg:hidden',
          render: (r) =>
            r.click_through_rate == null ? '–' : formatPercent(r.click_through_rate / 100),
        },
      ]}
      sort={{ id: 'visits', desc: true }}
    />
  )
}

const ROW_H = 32
const RIBBON_W = 200

/**
 * A one-level Sankey into one site: each source a ribbon whose thickness is its share of the
 * site's visits. Own sites in the accent, external sources in neutral ink; names and numbers in
 * text, so colour is never the only carrier.
 */
function SourcesFlow({
  site,
  nodes,
  edges,
  period,
  timezone,
}: {
  site: NetNode
  nodes: NetNode[]
  edges: NetEdge[]
  period?: Period
  timezone: string
}) {
  const channels = useQuery({
    queryKey: keys.query('network-sources', site.site_id, period, timezone),
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/query', {
          body: {
            site_ids: [site.site_id],
            from: period?.from as string,
            to: period?.to as string,
            timezone,
            metrics: ['visits'],
            dimensions: ['channel'],
          },
        }),
      ),
    enabled: period !== undefined,
    staleTime: 60_000,
  })
  if (channels.isError)
    return (
      <EmptyState
        error
        className="px-0"
        title={t("Visitor sources couldn't load")}
        onRetry={() => channels.refetch()}
        details={channels.error.message}
      />
    )
  if (!channels.data) return <Skeleton className="h-64 rounded-md" />
  const rows = sankeyRows(
    toRecords(channels.data).map((r) => ({
      channel: String(r.channel ?? ''),
      visits: Number(r.visits ?? 0),
    })),
    edges
      .filter((e) => e.to === site.site_id)
      .map((e) => ({ id: String(e.from), label: nameOf(nodes, e.from), visits: e.visits })),
  ).slice(0, 9)
  const total = rows.reduce((s, r) => s + r.visits, 0)
  if (total === 0)
    return (
      <p className="text-callout text-fg-muted">
        {t('No visits to {name} in this period.', { name: site.name })}
      </p>
    )
  const h = rows.length * ROW_H
  let y = 0
  const stack = rows.map((r) => {
    const item = (r.visits / total) * h
    const s = { y, t: item }
    y += item
    return s
  })
  const ownShare = rows.filter((r) => r.own).reduce((s, r) => s + r.visits, 0) / total
  return (
    <figure className="flex flex-col gap-3">
      <div className="grid grid-cols-[minmax(0,14rem)_minmax(2rem,1fr)_auto] items-stretch">
        <ul className="flex flex-col">
          {rows.map((r) => (
            <li
              key={r.id}
              className="flex h-8 items-center justify-between gap-3 pr-2 text-callout"
            >
              <span className="flex min-w-0 items-center gap-1.5">
                <span
                  className={cn(
                    'size-2 shrink-0 rounded-full',
                    r.own ? 'bg-(--series-1)' : 'bg-fg-subtle',
                  )}
                />
                <span className="truncate text-fg">{r.label}</span>
              </span>
              <span className="text-fg-muted tabular-nums">{formatCount(r.visits)}</span>
            </li>
          ))}
        </ul>
        <svg
          viewBox={`0 0 ${RIBBON_W} ${h}`}
          preserveAspectRatio="none"
          aria-hidden="true"
          className="h-full w-full"
          style={{ height: h }}
        >
          {rows.map((r, i) => {
            const s = stack[i] as { y: number; t: number }
            const t0 = Math.min(Math.max(s.t, 2), ROW_H - 10)
            return (
              <path
                key={r.id}
                d={ribbonPath(0, i * ROW_H + (ROW_H - t0) / 2, t0, RIBBON_W, s.y, s.t)}
                className="forced-colors:fill-[CanvasText]"
                style={{
                  fill: r.own ? 'var(--series-1)' : 'var(--fg-subtle)',
                  fillOpacity: r.own ? 0.45 : 0.2,
                }}
              />
            )
          })}
        </svg>
        <div className="flex items-stretch gap-2 pl-0.5" style={{ height: h }}>
          <span aria-hidden="true" className="w-1.5 rounded-xs bg-fg-muted" />
          <span className="flex flex-col justify-center text-callout">
            <span className="font-medium text-fg">{site.name}</span>
            <span className="text-fg-muted tabular-nums">
              {t('{total} visits', { total: formatCount(total) })}
            </span>
          </span>
        </div>
      </div>
      <figcaption className="flex flex-wrap items-center gap-x-4 gap-y-1 text-callout text-fg-muted">
        <span className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className="size-2 rounded-full bg-(--series-1)" />
          {t('Own websites · {ownShare}', { ownShare: formatPercent(ownShare) })}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className="size-2 rounded-full bg-fg-subtle" />
          {t('External sources')}
        </span>
      </figcaption>
    </figure>
  )
}
