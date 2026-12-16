import { Info } from 'lucide-react'
import * as React from 'react'
import { type Delta as DeltaValue, deltaSpoken } from '@/lib/compare'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { Delta } from './delta'
import { Popover, PopoverContent, PopoverTrigger } from './popover'
import { Skeleton } from './skeleton'

const Pressable = React.createContext(true)

/**
 * §4.6 KPI strip: one grouped control in a single card, equal columns divided by hairlines.
 * Each item is a toggle button (aria-pressed); exactly one is pressed and drives the chart.
 * `pressable={false}` (dashboard widgets, D13): plain figures, no toggle and no pressed bar.
 * v3: values share one baseline and the strip is 106 px tall; a label too long for its tile (German at
 * 390 px) takes a second line instead of an ellipsis, and its row grows by that line.
 * The delta has its own row under the value at every width (B24): on the value line it overlapped
 * wide values in narrow tiles ("€10,895" + "+19%" at 375 px). The sparkline joins it from 1280.
 * Without a comparison there is no delta row (only the sparkline's, from 1280): show what applies.
 */
export function KpiStrip({
  label = t('Key metrics'),
  pressable = true,
  children,
  className,
}: {
  label?: string
  pressable?: boolean
  children: React.ReactNode
  className?: string
}) {
  // Columns follow the item count, so no row ends in a hole: one row from 1280; 768–1279 up to 5
  // in a row, else 3 + 3 (6) or 4 + 4 (8); phones 2 per row, but one row of three for 3 (three
  // short figures, not 312 px of stacked tiles), one column for 1, and the last spanning both for 5 or 7.
  const n = React.Children.toArray(children).length
  const mid = n <= 5 ? n : n % 3 === 0 ? 3 : 4
  const odd = n % 2 === 1
  return (
    <Pressable.Provider value={pressable}>
      {/* biome-ignore lint/a11y/useSemanticElements: a labelled group of toggle buttons, not a fieldset. */}
      <div
        role="group"
        aria-label={label}
        className={cn(
          'grid overflow-hidden rounded-lg border bg-card md:grid-cols-[repeat(var(--kpi-mid),minmax(0,1fr))] xl:grid-cols-[repeat(var(--kpi-n),minmax(0,1fr))]',
          n === 1 ? 'grid-cols-1' : n === 3 ? 'grid-cols-3' : 'grid-cols-2',
          odd && n > 3 && 'max-md:[&>:last-child]:col-span-2',
          // Hairline separators: each item draws 1 px right/bottom; the container clips the outer edges.
          '[&>*]:shadow-[1px_0_0_var(--border),0_1px_0_var(--border)]',
          className,
        )}
        style={{ '--kpi-n': Math.max(n, 1), '--kpi-mid': Math.max(mid, 1) } as React.CSSProperties}
      >
        {children}
      </div>
    </Pressable.Provider>
  )
}

/** Native tooltip with the full label, only while it is cut off (past its second line). */
function titleIfTruncated(e: React.PointerEvent<HTMLElement>, label: string) {
  const el = e.currentTarget
  el.title = el.scrollWidth > el.clientWidth || el.scrollHeight > el.clientHeight ? label : ''
}

export function KpiItem({
  label,
  value,
  exactValue,
  delta,
  comparisonLabel,
  previousText,
  description,
  details,
  sparkline,
  pressed,
  onPress,
  loading = false,
}: {
  label: string
  /** Formatted value (compact where needed). */
  value: string
  /** Full value for screen readers and the tooltip when `value` is compact. */
  exactValue?: string
  delta?: DeltaValue
  comparisonLabel: string
  previousText?: string
  /** Catalog description shown in the ⓘ popover. */
  description?: string
  /** Catalog `details` (method notes), shown under the description. */
  details?: string
  sparkline?: number[]
  /** Ignored in a `pressable={false}` strip. */
  pressed?: boolean
  onPress?: () => void
  loading?: boolean
}) {
  const pressable = React.useContext(Pressable)
  const isPressed = pressable && Boolean(pressed)
  const spokenDelta = delta ? `, ${deltaSpoken(delta, comparisonLabel)}` : ''
  const exact = exactValue && exactValue !== value ? ` (${exactValue})` : ''
  // The delta row exists only with a comparison (a delta, or one still loading); else only the
  // sparkline's row from 1280, and nothing below that. A flat line says nothing: no sparkline.
  const deltaRow = Boolean(delta) || (loading && Boolean(comparisonLabel))
  const spark = !loading && sparkline && sparkline.some((v) => v !== sparkline[0])
  return (
    <div className="group/kpi relative min-w-0 bg-card">
      <Tile
        pressable={pressable}
        pressed={isPressed}
        // WCAG 2.5.3 Label in Name: the name starts with the visible "label value".
        aria-label={
          loading ? t('{label}, loading', { label }) : `${label} ${value}${exact}${spokenDelta}`
        }
        onClick={onPress}
        className={cn(
          'flex h-full w-full min-w-0 flex-col items-start gap-1 px-(--card-p) pt-3.5 pb-3 text-left',
          pressable && 'hover:bg-muted focus-visible:-outline-offset-2',
          // Pressed: a 2 px ink bar. Selection is ink, teal is for data only (D9, D11).
          'before:absolute before:inset-x-0 before:top-0 before:h-0.5 before:bg-transparent aria-pressed:before:bg-primary',
        )}
      >
        {/* Up to two lines (a German label in a phone's half-width tile). Tiles in a row share one
            height, and the value sits at the foot of the label block (mt-auto), so a row's values
            keep one baseline (B23) whether their labels take one line or two. */}
        <span
          onPointerEnter={(e) => titleIfTruncated(e, label)}
          className={cn(
            'line-clamp-2 w-full pr-6 text-callout font-medium',
            isPressed ? 'text-fg' : 'text-fg-muted',
          )}
        >
          {label}
        </span>{' '}
        {loading ? (
          <span className="mt-auto flex h-8 items-center">
            <Skeleton className="h-7 w-24" />
          </span>
        ) : (
          // Bottom-aligned with leading 1 so the larger pressed value keeps the row's baseline.
          <span className="mt-auto flex h-8 items-end pb-1">
            <span
              title={exactValue && exactValue !== value ? exactValue : undefined}
              className={cn(
                'leading-none tabular-nums text-fg',
                isPressed ? 'text-kpi-display max-md:text-kpi' : 'text-kpi',
              )}
            >
              {value}
            </span>
          </span>
        )}
        {/* The delta (and from 1280 the sparkline) row, at every width (B24): never on the value line.
            From 1280 it is reserved even when empty (a flat or missing sparkline), so a tile without
            one keeps the row's value baseline instead of dropping its value to the foot. */}
        <span
          className={cn(
            'min-h-5 w-full items-center justify-between gap-2',
            deltaRow ? 'flex' : 'hidden xl:flex',
          )}
          aria-hidden="true"
        >
          {loading ? <Skeleton className="h-4 w-14" /> : <span />}
          {spark && sparkline && <Sparkline values={sparkline} />}
        </span>
      </Tile>
      {/* The delta and ⓘ are separate focus targets so their tooltip/popover is reachable; a "–"
          delta is not (its reason is already in the tile's name, and a row would gain a tab stop each). */}
      {!loading && delta && (
        <span className="absolute bottom-3 left-4">
          <Delta
            delta={delta}
            comparisonLabel={comparisonLabel}
            previousText={previousText}
            focusable={delta.kind !== 'none'}
          />
        </span>
      )}
      {description && (
        <Popover>
          <PopoverTrigger
            aria-label={t('About {label}', { label })}
            className={cn(
              'hit-area absolute top-3 right-3 inline-flex size-5 items-center justify-center rounded-sm text-fg-subtle hover:text-fg',
              // A row of eight ⓘ is chrome: with a mouse it shows on the tile's hover or focus; on touch always.
              'pointer-fine:opacity-0 pointer-fine:group-focus-within/kpi:opacity-100 pointer-fine:group-hover/kpi:opacity-100 data-[state=open]:opacity-100',
            )}
          >
            <Info aria-hidden="true" className="size-3.5" />
          </PopoverTrigger>
          <PopoverContent
            aria-label={t('About {label}', { label })}
            className="max-w-80 text-callout"
          >
            <p className="font-medium text-fg">{label}</p>
            <p className="mt-1 text-fg">{description}</p>
            {details && <p className="mt-2 text-fg-muted">{details}</p>}
          </PopoverContent>
        </Popover>
      )}
    </div>
  )
}

/** 48 × 16 trend in the "Other" gray; last point in series-1 teal. Decorative (aria-hidden). */
export function Sparkline({
  values,
  width = 48,
  className,
}: {
  values: number[]
  width?: number
  className?: string
}) {
  const w = width
  const h = 16
  const min = Math.min(...values)
  const max = Math.max(...values)
  const span = max - min || 1
  const pts = values.map((v, i) => [
    (i / (values.length - 1)) * (w - 4) + 2,
    h - 2 - ((v - min) / span) * (h - 4),
  ])
  const last = pts[pts.length - 1] as number[]
  return (
    <svg
      aria-hidden="true"
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      className={cn('hidden shrink-0 overflow-visible xl:block', className)}
    >
      <polyline
        points={pts.map((p) => p.join(',')).join(' ')}
        fill="none"
        stroke="var(--other)"
        strokeWidth={1.5}
        strokeLinejoin="round"
        strokeLinecap="round"
      />
      <circle cx={last[0]} cy={last[1]} r={2} fill="var(--series-1)" />
    </svg>
  )
}

function Tile({
  pressable,
  pressed,
  ...props
}: React.ComponentProps<'button'> & { pressable: boolean; pressed: boolean }) {
  if (!pressable) {
    const { onClick: _onClick, 'aria-label': _name, ...rest } = props
    return <div {...(rest as React.ComponentProps<'div'>)} />
  }
  return <button type="button" aria-pressed={pressed} {...props} />
}
