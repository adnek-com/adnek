import { BarChart, type BarSeriesOption, LineChart, type LineSeriesOption } from 'echarts/charts'
import {
  GridComponent,
  type GridComponentOption,
  LegendComponent,
  type LegendComponentOption,
  MarkAreaComponent,
  type MarkAreaComponentOption,
  MarkLineComponent,
  type MarkLineComponentOption,
  TooltipComponent,
  type TooltipComponentOption,
} from 'echarts/components'
import { type ComposeOption, type ECharts, init, use } from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import type * as React from 'react'
import { useEffect, useRef, useState } from 'react'
import { registerChartThemes, themeName } from '@/lib/chart-theme'
import { t } from '@/lib/i18n'
import { useMoreContrast, useReducedMotion } from '@/lib/media'
import { useIsDark } from '@/lib/theme'
import { cn } from '@/lib/utils'
import { Card, CardHeader, CardTitle } from './card'
import { EmptyState } from './empty-state'
import { SegmentedControl } from './segmented-control'
import { Skeleton } from './skeleton'

// Tree-shaken ECharts: register only what we render.
use([
  LineChart,
  BarChart,
  GridComponent,
  TooltipComponent,
  LegendComponent,
  MarkLineComponent,
  MarkAreaComponent,
  CanvasRenderer,
])
registerChartThemes()

/** Whether the chart box can be drawn into. */
const hasArea = (e: HTMLElement | null) => !!e && e.clientWidth > 0 && e.clientHeight > 0

export type ChartOption = ComposeOption<
  | LineSeriesOption
  | BarSeriesOption
  | GridComponentOption
  | TooltipComponentOption
  | LegendComponentOption
  | MarkLineComponentOption
  | MarkAreaComponentOption
>

/**
 * Canvas chart with the ECharts lifecycle (init, theme switch, resize, dispose).
 * - Animates on first render only (and never under reduced motion); updates are instant.
 * - Accessible: `label` is the summary built from period aggregates (T6). The plot is one tab
 *   stop: ← → move the crosshair, Home/End jump, Enter calls onPointActivate; values are
 *   announced through a polite live region (`describePoint`).
 */
export function Chart({
  option,
  label,
  pointCount = 0,
  describePoint,
  onPointActivate,
  className,
}: {
  option: ChartOption
  label: string
  pointCount?: number
  describePoint?: (index: number) => string
  onPointActivate?: (index: number) => void
  className?: string
}) {
  const el = useRef<HTMLDivElement>(null)
  const chart = useRef<ECharts | null>(null)
  const rendered = useRef(false)
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const reducedMotion = useReducedMotion()
  const theme = themeName(dark, contrast)
  const [cursor, setCursor] = useState<number | null>(null)
  const [announce, setAnnounce] = useState('')
  const activateRef = useRef(onPointActivate)
  activateRef.current = onPointActivate

  // biome-ignore lint/correctness/useExhaustiveDependencies: init once; theme changes use setTheme below.
  useEffect(() => {
    if (!el.current) return
    const c = init(el.current, theme)
    chart.current = c
    c.on('click', (p) => {
      if (typeof p.dataIndex === 'number') activateRef.current?.(p.dataIndex)
    })
    const box = el.current
    const ro = new ResizeObserver(() => {
      if (!hasArea(box)) return
      c.resize()
      flush()
    })
    ro.observe(box)
    return () => {
      ro.disconnect()
      c.dispose()
      chart.current = null
      rendered.current = false
    }
  }, [])

  useEffect(() => {
    chart.current?.setTheme(theme)
  }, [theme])

  // ECharts' map (geo) view throws on a 0-wide or 0-high rect, which a container passes through
  // while the layout reflows (window resize, full-page capture, a collapsing grid). The option
  // waits until the box has an area again; the ResizeObserver flushes it.
  const pending = useRef<ChartOption | null>(null)
  function flush() {
    const c = chart.current
    if (!c || !pending.current || !hasArea(el.current)) return
    c.setOption(pending.current, { notMerge: true })
    pending.current = null
    rendered.current = true
  }
  // biome-ignore lint/correctness/useExhaustiveDependencies: flush only reads refs.
  useEffect(() => {
    pending.current = { ...option, animation: !rendered.current && !reducedMotion }
    flush()
  }, [option, reducedMotion])

  function move(i: number) {
    if (pointCount === 0) return
    const n = Math.min(Math.max(i, 0), pointCount - 1)
    setCursor(n)
    chart.current?.dispatchAction({ type: 'showTip', seriesIndex: 0, dataIndex: n })
    if (describePoint) setAnnounce(describePoint(n))
  }

  function onKeyDown(e: React.KeyboardEvent) {
    const keys: Record<string, () => void> = {
      ArrowRight: () => move((cursor ?? -1) + 1),
      ArrowLeft: () => move((cursor ?? pointCount) - 1),
      Home: () => move(0),
      End: () => move(pointCount - 1),
      Enter: () => cursor !== null && onPointActivate?.(cursor),
      Escape: () => {
        chart.current?.dispatchAction({ type: 'hideTip' })
        setCursor(null)
      },
    }
    const fn = keys[e.key]
    if (fn) {
      e.preventDefault()
      fn()
    }
  }

  return (
    <div className={cn('relative w-full', className)}>
      <div
        ref={el}
        role="img"
        aria-label={label}
        aria-roledescription={t('chart')}
        tabIndex={pointCount > 0 ? 0 : undefined}
        onKeyDown={onKeyDown}
        onBlur={() => {
          chart.current?.dispatchAction({ type: 'hideTip' })
          setCursor(null)
        }}
        className="size-full rounded-md [forced-color-adjust:none]"
      />
      <p aria-live="polite" className="sr-only">
        {announce}
      </p>
    </div>
  )
}

/**
 * §6 Chart container: Card with title (+ ⓘ slot), legend/controls, a "Show as table" toggle and a
 * fixed-height body. Loading, empty and error states keep the same height.
 */
export function ChartCard({
  title,
  info,
  controls,
  height = 'h-60 max-md:h-50',
  loading = false,
  error,
  onRetry,
  empty,
  chart,
  table,
  className,
}: {
  title: string
  info?: React.ReactNode
  controls?: React.ReactNode
  /** Tailwind height classes for the plot area. */
  height?: string
  loading?: boolean
  error?: string
  onRetry?: () => void
  /** Rendered instead of the chart when there is no data. */
  empty?: React.ReactNode
  chart: React.ReactNode
  /** Same data as a DataTable; enables the "Show as table" toggle. */
  table?: React.ReactNode
  className?: string
}) {
  const [view, setView] = useState<'chart' | 'table'>('chart')
  return (
    <Card className={className}>
      <CardHeader>
        <div className="flex items-center gap-1.5">
          <CardTitle>{title}</CardTitle>
          {info}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {controls}
          {table && (
            <SegmentedControl
              label={t('View')}
              value={view}
              onValueChange={setView}
              options={[
                { value: 'chart', label: t('Chart') },
                { value: 'table', label: t('Table') },
              ]}
            />
          )}
        </div>
      </CardHeader>
      <div className="px-(--card-p) pt-3 pb-(--card-p)">
        {loading ? (
          <Skeleton className={cn('w-full rounded-lg', height)} />
        ) : error ? (
          <EmptyState
            error
            title={t("{title} couldn't load", { title })}
            className={cn('px-0', height)}
            onRetry={onRetry}
            details={error}
          />
        ) : empty ? (
          // The body already has the card inset; the empty state's own inset would indent it twice.
          <div className={cn(height, '*:px-0')}>{empty}</div>
        ) : view === 'table' && table ? (
          table
        ) : (
          <div className={height}>{chart}</div>
        )}
      </div>
    </Card>
  )
}
