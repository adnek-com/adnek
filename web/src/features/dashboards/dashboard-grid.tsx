import { GripVertical, MoveDiagonal2 } from 'lucide-react'
import type * as React from 'react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { CardHeader, CardTitle } from '@/components/ui/card'
import { t } from '@/lib/i18n'
import { useMinWidth } from '@/lib/media'
import { cn } from '@/lib/utils'
import type { Widget } from './dashboards-api'
import { type Box, clampBox, keyStep, readingOrder, settle } from './grid'
import { WidgetBoundary } from './widget-view'

const ROW = 72 // px, --dash-row (dashboards.md §3)
const GAP = 16

interface Drag {
  id: string
  mode: 'move' | 'resize'
  start: Box
  px: number
  py: number
  layout: Widget[]
}

const describe = (title: string, b: Box) =>
  t('{title}, column {x}, row {y}, {w} wide, {h} tall', {
    title,
    x: b.x + 1,
    y: b.y + 1,
    w: b.w,
    h: b.h,
  })

/**
 * The dashboard grid (dashboards.md §3, §6): 12 columns of 72 px rows from 768 px, one column
 * below. In edit mode each widget has a move handle (pointer drag; arrows move, Shift+arrows
 * resize) and a resize corner; collisions settle (grid.ts). DOM order = reading order.
 */
const sameLayout = (a: Widget[], b: Widget[]) =>
  a.every((x) => {
    const y = b.find((i) => i.id === x.id)
    return y !== undefined && x.x === y.x && x.y === y.y && x.w === y.w && x.h === y.h
  })

export function DashboardGrid({
  widgets,
  editing,
  title,
  body,
  menu,
  onLayout,
  onConfigure,
  onRemove,
}: {
  widgets: Widget[]
  editing: boolean
  title: (w: Widget) => string
  body: (w: Widget) => React.ReactNode
  /** The ⋯ menu of a widget in edit mode. */
  menu?: (w: Widget) => React.ReactNode
  onLayout?: (next: Widget[], announcement: string) => void
  onConfigure?: (w: Widget) => void
  onRemove?: (w: Widget) => void
}) {
  // Container rule: the 12-column grid needs the room, not the viewport.
  const [measure, wide] = useMinWidth<HTMLDivElement>(48)
  const gridRef = useRef<HTMLDivElement>(null)
  const [drag, setDrag] = useState<Drag>()
  const [said, setSaid] = useState('')
  const refocus = useRef<string>(undefined)
  // A pointer drag ends with a click on the handle; it must not open Configure.
  const dragged = useRef(false)
  const shown = drag?.layout ?? widgets

  useEffect(() => {
    if (!refocus.current) return
    document.getElementById(`dw-${refocus.current}`)?.focus()
    refocus.current = undefined
  })

  const setGrid = useCallback(
    (el: HTMLDivElement | null) => {
      gridRef.current = el
      measure(el)
    },
    [measure],
  )
  const announce = (s: string) => setSaid(s)

  function onKey(e: React.KeyboardEvent, w: Widget, resizeOnly = false) {
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault()
      onRemove?.(w)
      return
    }
    if (!e.key.startsWith('Arrow')) return
    e.preventDefault()
    const resize = resizeOnly || e.shiftKey
    const next = keyStep(widgets, w.id, e.key, resize)
    if (!next) {
      announce(
        resize
          ? t("{title} can't change size further that way", { title: title(w) })
          : t("{title} can't move further that way", { title: title(w) }),
      )
      return
    }
    const b = next.find((x) => x.id === w.id) as Widget
    refocus.current = `${resizeOnly ? 'resize' : 'handle'}-${w.id}`
    onLayout?.(next, describe(title(w), b))
    announce(describe(title(w), b))
  }

  function startDrag(e: React.PointerEvent, w: Widget, mode: Drag['mode']) {
    if (!wide || e.button !== 0) return
    e.preventDefault()
    setDrag({ id: w.id, mode, start: w, px: e.clientX, py: e.clientY, layout: widgets })
  }

  function moveDrag(e: { clientX: number; clientY: number }) {
    const el = gridRef.current
    if (!drag || !el) return
    const colW = (el.clientWidth - GAP * 11) / 12
    const dx = Math.round((e.clientX - drag.px) / (colW + GAP))
    const dy = Math.round((e.clientY - drag.py) / (ROW + GAP))
    const s = drag.start
    const box =
      drag.mode === 'move'
        ? clampBox({ ...s, x: s.x + dx, y: s.y + dy })
        : clampBox({ ...s, w: s.w + dx, h: s.h + dy })
    const layout = settle(
      widgets.map((x) => (x.id === drag.id ? { ...x, ...box } : x)),
      { id: drag.id, dir: drag.mode === 'move' && dy > 0 ? 'down' : 'up' },
    )
    // Most moves stay in the same cell: nothing to re-render then.
    if (!sameLayout(layout, drag.layout)) setDrag({ ...drag, layout })
  }

  function endDrag(commit: boolean) {
    if (!drag) return
    const w = drag.layout.find((x) => x.id === drag.id) as Widget
    const moved =
      w.x !== drag.start.x || w.y !== drag.start.y || w.w !== drag.start.w || w.h !== drag.start.h
    dragged.current = moved
    setTimeout(() => {
      dragged.current = false // the click after a drag lands now, or never
    }, 0)
    if (commit && moved) {
      onLayout?.(drag.layout, describe(title(w), w))
      announce(describe(title(w), w))
    }
    setDrag(undefined)
  }

  // Window listeners, not pointer capture: the dragged card moves in the DOM (reading order),
  // which would release a capture on its handle mid-drag.
  const live = useRef({ moveDrag, endDrag })
  live.current = { moveDrag, endDrag }
  const dragging = drag !== undefined
  useEffect(() => {
    if (!dragging) return
    const move = (e: PointerEvent) => live.current.moveDrag(e)
    const up = () => live.current.endDrag(true)
    const cancel = () => live.current.endDrag(false)
    const esc = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      e.stopPropagation()
      cancel()
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
    window.addEventListener('pointercancel', cancel)
    window.addEventListener('keydown', esc, true)
    return () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      window.removeEventListener('pointercancel', cancel)
      window.removeEventListener('keydown', esc, true)
    }
  }, [dragging])

  const dragHandlers = (w: Widget, mode: Drag['mode']) => ({
    onPointerDown: (e: React.PointerEvent) => startDrag(e, w, mode),
  })

  return (
    <>
      <p id="dw-help" className="sr-only">
        {t(
          'Arrow keys move the widget, Shift plus arrow keys change its size, Enter configures it, Delete removes it.',
        )}
      </p>
      <div
        ref={setGrid}
        className={cn(
          wide ? 'grid grid-cols-12 gap-4' : 'flex flex-col gap-4',
          drag && 'cursor-grabbing select-none',
        )}
        style={wide ? { gridAutoRows: `${ROW}px` } : undefined}
      >
        {readingOrder(shown).map((w) => {
          const item = title(w)
          const dragging = drag?.id === w.id
          const height = w.h * ROW + (w.h - 1) * GAP
          const fixed = w.type === 'timeseries' || w.type === 'map'
          return (
            <section
              key={w.id}
              aria-labelledby={`dw-title-${w.id}`}
              className={cn(
                'relative flex min-w-0 flex-col rounded-lg border bg-card',
                wide && 'min-h-0 overflow-hidden',
                editing && 'border-dashed border-border-strong',
                dragging && 'z-10 border-solid border-ring shadow-floating',
              )}
              style={
                wide
                  ? { gridColumn: `${w.x + 1} / span ${w.w}`, gridRow: `${w.y + 1} / span ${w.h}` }
                  : fixed
                    ? { height }
                    : { minHeight: Math.min(height, 160) }
              }
            >
              {/* D13: the report card anatomy (CardHeader + CardTitle), no widget-only title style. */}
              <CardHeader className="shrink-0 flex-nowrap gap-1 pt-2 pr-2">
                {editing && (
                  <button
                    id={`dw-handle-${w.id}`}
                    type="button"
                    aria-label={t('Move {name}', { name: item })}
                    aria-describedby="dw-help"
                    onKeyDown={(e) => onKey(e, w)}
                    onClick={() => {
                      if (dragged.current) dragged.current = false
                      else onConfigure?.(w)
                    }}
                    {...dragHandlers(w, 'move')}
                    className="hit-area -ml-2 inline-flex size-7 shrink-0 cursor-grab touch-none items-center justify-center rounded-md text-fg-muted hover:bg-muted hover:text-fg active:cursor-grabbing"
                  >
                    <GripVertical aria-hidden="true" className="size-4" />
                  </button>
                )}
                <CardTitle id={`dw-title-${w.id}`} className="min-w-0 flex-1 truncate">
                  {item}
                </CardTitle>
                {editing && menu?.(w)}
              </CardHeader>
              <div
                className={cn(
                  'flex min-h-0 flex-1 flex-col',
                  // The KPI strip is the body edge to edge (its hairlines meet the card border).
                  w.type === 'kpi' ? 'pt-2' : 'px-(--card-p) pt-2 pb-(--card-p)',
                )}
              >
                <WidgetBoundary>{body(w)}</WidgetBoundary>
              </div>
              {editing && wide && (
                <button
                  type="button"
                  aria-label={t('Resize {name}', { name: item })}
                  aria-describedby="dw-help"
                  id={`dw-resize-${w.id}`}
                  onKeyDown={(e) => onKey(e, w, true)}
                  {...dragHandlers(w, 'resize')}
                  className="absolute right-0.5 bottom-0.5 inline-flex size-7 cursor-se-resize touch-none items-center justify-center rounded-md text-fg-subtle hover:bg-muted hover:text-fg"
                >
                  <MoveDiagonal2 aria-hidden="true" className="size-3.5" />
                </button>
              )}
            </section>
          )
        })}
      </div>
      <p aria-live="polite" className="sr-only">
        {said}
      </p>
    </>
  )
}
