import { ChevronRight } from 'lucide-react'
import { forwardRef, useLayoutEffect, useRef, useState } from 'react'
import { formatCount, formatPercent, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  type FlowRow,
  type FlowSection,
  ribbonPath,
  type Side,
  stackRibbons,
} from './transitions-model'

/** Share text; a step below 0.1 % never reads as "0 %". */
export const shareText = (f: number) => (f > 0 && f < 0.001 ? '<0.1%' : formatPercent(f))

/** Width below which the three columns stack into lists (§3.3). */
const WIDE_MIN = 760
const BAR_W = 6

export interface Highlight {
  side: Side
  row: FlowRow
}

/** Sentence for the status line (§4): exact numbers of the highlighted step. */
export function describeStep(h: Highlight, focus: string, total: number): string {
  const { row, side } = h
  const n =
    row.count === 1
      ? t('{count} pageview, {shareText} of {total}', {
          count: formatCount(row.count),
          shareText: shareText(row.share),
          total: formatCount(total),
        })
      : t('{count} pageviews, {shareText} of {total}', {
          count: formatCount(row.count),
          shareText: shareText(row.share),
          total: formatCount(total),
        })
  if (side === 'previous') {
    if (row.kind === 'entrance')
      return t('Entered on {focus} from {label}: {n}.', { focus, label: row.label, n })
    if (row.kind === 'site_search') return t('From internal search to {focus}: {n}.', { focus, n })
    return t('From {label} to {focus}: {n}.', { label: row.label, focus, n })
  }
  if (row.kind === 'exit') return t('Exited after {focus}: {n}.', { focus, n })
  if (row.kind === 'outlink') return t('From {focus} to other websites: {n}.', { focus, n })
  if (row.kind === 'download') return t('From {focus} to a download: {n}.', { focus, n })
  if (row.kind === 'site_search') return t('From {focus} to internal search: {n}.', { focus, n })
  return t('From {focus} to {label}: {n}.', { focus, label: row.label, n })
}

/**
 * The crossroads: Came from · focus · Went to with ribbons whose
 * width is the share, measured from the HTML rows. Below WIDE_MIN of its own width it stacks as
 * lists with share bars instead of ribbons.
 */
export const Flow = forwardRef<
  HTMLHeadingElement,
  {
    focus: string
    total: number
    previous: FlowSection[]
    next: FlowSection[]
    onFocusPage: (page: string, side: Side) => void
  }
>(function Flow({ focus, total, previous, next, onFocusPage }, headingRef) {
  const box = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ w: 0, h: 0 })
  const [rows, setRows] = useState(new Map<string, { x: number; y: number; h: number }>())
  const [hl, setHl] = useState<Highlight | null>(null)
  const [announce, setAnnounce] = useState('')
  const [open, setOpen] = useState<Set<string>>(new Set())
  const wide = size.w >= WIDE_MIN

  // Measure the rows (layout effect: ribbons never lag a frame behind the rows).
  // biome-ignore lint/correctness/useExhaustiveDependencies: re-measure when the rows or expansion change.
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const measure = () => {
      const b = el.getBoundingClientRect()
      const m = new Map<string, { x: number; y: number; h: number }>()
      for (const r of el.querySelectorAll<HTMLElement>('[data-flow-row]')) {
        const rr = r.getBoundingClientRect()
        const prev = r.dataset.side === 'previous'
        m.set(`${r.dataset.side}|${r.dataset.flowRow}`, {
          x: (prev ? rr.right : rr.left) - b.left,
          y: rr.top - b.top + rr.height / 2,
          h: rr.height,
        })
      }
      setSize({ w: b.width, h: b.height })
      setRows(m)
    }
    measure()
    if (typeof ResizeObserver !== 'function') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [previous, next, open, wide])

  const toggle = (id: string) =>
    setOpen((s) => {
      const n = new Set(s)
      if (n.has(id)) n.delete(id)
      else n.add(id)
      return n
    })
  const highlight = (h: Highlight | null, fromKeyboard = false) => {
    setHl(h)
    if (fromKeyboard && h) setAnnounce(describeStep(h, focus, total))
  }

  const sideProps = {
    total,
    open,
    wide,
    highlighted: hl,
    onHighlight: highlight,
    onToggle: toggle,
    onFocusPage,
  }

  // Ribbon geometry: the focus bar is centred in the flow column; both sides stack to its height.
  const H = Math.min(320, Math.max(96, size.h * 0.5))
  const barTop = (size.h - H) / 2
  const barX = size.w / 2 - BAR_W / 2
  const ribbons = (side: Side, sections: FlowSection[]) => {
    const list = sections.flatMap((s) => s.rows)
    const stack = stackRibbons(list, barTop, H)
    return list.map((r) => {
      const at = rows.get(`${side}|${r.id}`)
      const s = stack.get(r.id)
      if (!at || !s) return null
      const t0 = Math.min(s.t, Math.max(2, at.h - 8))
      const d =
        side === 'previous'
          ? ribbonPath(at.x + 4, at.y - t0 / 2, t0, barX, s.y, s.t)
          : ribbonPath(barX + BAR_W, s.y, s.t, at.x - 4, at.y - t0 / 2, t0)
      const active = hl?.side === side && hl.row.id === r.id
      return (
        <path
          key={`${side}|${r.id}`}
          d={d}
          className="transition-[fill-opacity] duration-0 forced-colors:fill-[Canvas] forced-colors:stroke-[CanvasText]"
          style={{
            fill: active ? 'var(--series-1)' : 'var(--fg-subtle)',
            fillOpacity: active ? 0.45 : hl ? 0.1 : 0.2,
            stroke: active ? 'var(--series-1)' : 'none',
            strokeWidth: 1,
          }}
        />
      )
    })
  }

  const heading = (
    <h2
      ref={headingRef}
      tabIndex={-1}
      className="flex min-w-0 flex-col items-center text-center outline-none"
    >
      <span className="max-w-full truncate text-title2 text-fg" title={focus}>
        {middleTruncate(focus, 36)}
      </span>
      <span className="text-caption text-fg-subtle tabular-nums">
        {t('{count} pageviews', { count: total })}
      </span>
    </h2>
  )

  return (
    <div>
      <div
        ref={box}
        className={cn(
          'relative',
          wide
            ? 'grid grid-cols-[minmax(0,1fr)_minmax(9rem,0.9fr)_minmax(0,1fr)] py-4'
            : 'flex flex-col gap-4',
        )}
      >
        {wide && (
          <svg
            aria-hidden="true"
            className="pointer-events-none absolute inset-0 size-full overflow-visible"
            width={size.w}
            height={size.h}
          >
            {ribbons('previous', previous)}
            {ribbons('next', next)}
            <rect
              x={barX}
              y={barTop}
              width={BAR_W}
              height={H}
              rx={2}
              className="forced-colors:fill-[CanvasText]"
              style={{ fill: 'var(--series-1)' }}
            />
          </svg>
        )}
        <SideList side="previous" label={t('Came from')} sections={previous} {...sideProps} />
        {wide ? (
          <div className="relative">
            <div
              // m14: no fill, so the label never hides a ribbon passing behind it.
              className="absolute inset-x-2 px-2 py-1"
              style={{ top: Math.max(0, barTop - 56 - 52) }}
            >
              {heading}
            </div>
          </div>
        ) : (
          <div className="rounded-lg border border-l-4 border-l-series-1 px-3 py-2">{heading}</div>
        )}
        <SideList side="next" label={t('Went to')} sections={next} {...sideProps} />
      </div>
      <p aria-hidden="true" className="min-h-5 px-1 pt-2 text-callout text-fg-muted">
        {hl ? describeStep(hl, focus, total) : t('Point at a step to see its numbers.')}
      </p>
      <p aria-live="polite" className="sr-only">
        {announce}
      </p>
    </div>
  )
})

function SideList({
  side,
  label,
  sections,
  total,
  open,
  wide,
  highlighted,
  onHighlight,
  onToggle,
  onFocusPage,
}: {
  side: Side
  label: string
  sections: FlowSection[]
  total: number
  open: Set<string>
  wide: boolean
  highlighted: Highlight | null
  onHighlight: (h: Highlight | null, fromKeyboard?: boolean) => void
  onToggle: (id: string) => void
  onFocusPage: (page: string, side: Side) => void
}) {
  const id = `flow-${side}`
  // Share bars (stacked layout) are scaled to the side's largest step; the numbers stay exact.
  const scale = Math.max(...sections.flatMap((s) => s.rows.map((r) => r.share)), 0.0001)
  return (
    <section aria-labelledby={id} className="min-w-0">
      <h2 id={id} className="flex items-baseline justify-between px-2 pb-1">
        <span className="text-headline text-fg">{label}</span>
        <span className="text-caption text-fg-subtle tabular-nums">{formatCount(total)}</span>
      </h2>
      {sections.length === 0 && (
        <p className="px-2 text-callout text-fg-subtle">{t('Nothing yet.')}</p>
      )}
      {sections.map((s) => (
        <div key={s.id} className="mt-2">
          <p className="px-2 pb-0.5 text-caption text-fg-subtle">{s.label}</p>
          <ul aria-label={`${label}: ${s.label}`} className="flex flex-col gap-0.5">
            {s.rows.map((r) => (
              <StepRow
                key={r.id}
                side={side}
                row={r}
                expanded={open.has(`${side}|${r.id}`)}
                active={highlighted?.side === side && highlighted.row.id === r.id}
                bar={wide ? undefined : r.share / scale}
                onHighlight={onHighlight}
                onToggle={() => onToggle(`${side}|${r.id}`)}
                onFocusPage={onFocusPage}
              />
            ))}
          </ul>
        </div>
      ))}
    </section>
  )
}

function StepRow({
  side,
  row,
  expanded,
  active,
  bar,
  onHighlight,
  onToggle,
  onFocusPage,
}: {
  side: Side
  row: FlowRow
  expanded: boolean
  active: boolean
  /** Stacked layout: bar length 0–1. */
  bar?: number
  onHighlight: (h: Highlight | null, fromKeyboard?: boolean) => void
  onToggle: () => void
  onFocusPage: (page: string, side: Side) => void
}) {
  const Icon = row.icon
  const expandable = row.items.length > 0
  const interactive = Boolean(row.page) || expandable
  const hover = {
    onMouseEnter: () => onHighlight({ side, row }),
    onMouseLeave: () => onHighlight(null),
  }
  const body = (
    <>
      {bar !== undefined && (
        <span
          aria-hidden="true"
          className="absolute bottom-0.5 left-8 h-0.5 rounded-full bg-series-1 forced-colors:bg-[CanvasText]"
          style={{ width: `calc((100% - 2.5rem) * ${Math.min(1, bar)})` }}
        />
      )}
      {/* §3: page rows carry no icon (the spacer keeps labels aligned with the channel rows). */}
      {row.page ? (
        <span aria-hidden="true" className="size-4 shrink-0" />
      ) : (
        <Icon aria-hidden="true" className="relative size-4 shrink-0 text-fg-subtle" />
      )}
      <span className="relative flex min-w-0 items-center gap-1">
        <span className="truncate" title={row.label}>
          {row.label}
        </span>
        {expandable && (
          <ChevronRight
            aria-hidden="true"
            className={cn('size-3.5 shrink-0 text-fg-subtle', expanded && 'rotate-90')}
          />
        )}
      </span>
      <span className="sr-only">, </span>
      <span className="relative text-fg tabular-nums">{formatCount(row.count)}</span>
      <span className="sr-only"> {t('pageviews,')} </span>
      <span className="relative w-12 text-right text-fg-subtle tabular-nums">
        {shareText(row.share)}
      </span>
      {row.page && <span className="sr-only">. {t('Make focus')}</span>}
    </>
  )
  const cls = cn(
    'relative grid min-h-9 w-full grid-cols-[1rem_minmax(0,1fr)_auto_auto] items-center gap-2 rounded-md px-2 text-left text-body pointer-coarse:min-h-11',
    active && 'bg-selected',
  )
  return (
    <li data-flow-row={row.id} data-side={side}>
      {interactive ? (
        <button
          type="button"
          className={cn(
            cls,
            'hover:bg-muted focus-visible:-outline-offset-2',
            active && 'hover:bg-selected',
          )}
          aria-expanded={expandable ? expanded : undefined}
          onClick={() => (row.page ? onFocusPage(row.page, side) : onToggle())}
          onFocus={() => onHighlight({ side, row }, true)}
          onBlur={() => onHighlight(null)}
          {...hover}
        >
          {body}
        </button>
      ) : (
        // Not actionable (others, reloads, exits, direct): the numbers are readable as text.
        <div className={cls} {...hover}>
          {body}
        </div>
      )}
      {expandable && expanded && (
        <ul aria-label={row.label} className="mb-1 ml-8 flex flex-col border-l pl-2">
          {row.items.map((it) => (
            <li
              key={it.value}
              className="grid min-h-8 grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-2 px-2 text-callout"
            >
              <span className="truncate text-fg-muted" title={it.value}>
                {middleTruncate(it.value, 40)}
              </span>
              <span className="text-fg tabular-nums">{formatCount(it.count)}</span>
              <span className="w-12 text-right text-fg-subtle tabular-nums">
                {shareText(it.share)}
              </span>
            </li>
          ))}
          {row.rest > 0 && (
            <li className="grid min-h-8 grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-2 px-2 text-callout">
              <span className="text-fg-subtle">{t('Others')}</span>
              <span className="text-fg tabular-nums">{formatCount(row.rest)}</span>
              <span className="w-12" />
            </li>
          )}
        </ul>
      )}
    </li>
  )
}
