import { useLayoutEffect, useRef, useState } from 'react'
import { formatCount, formatPercent, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { layoutPaths, NODE_W, type PathStep, type PlacedLink, type PlacedNode } from './paths-model'

/**
 * Behavior › Paths chart: one column per step, nodes sized by visits, neutral ribbons to the next
 * step (design-system §4.1: Sankey, neutral links, teal for the highlighted path). Hover or focus a
 * node to see its ribbons in the accent; the line below names its figures. Same ribbon geometry as
 * Transitions and the site network's sources flow (ribbonPath). The table view lists every node.
 */
export function PathsSankey({
  steps,
  backward,
  stepLabel,
  pageLabel,
}: {
  steps: PathStep[]
  backward: boolean
  stepLabel: (step: number) => string
  pageLabel: (n: { page: string; other: boolean }) => string
}) {
  const box = useRef<HTMLDivElement>(null)
  const [w, setW] = useState(900)
  useLayoutEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver !== 'function') return
    const ro = new ResizeObserver(() => setW(Math.max(320, Math.round(el.clientWidth))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const [hl, setHl] = useState<string>()
  const l = layoutPaths(steps, backward, w)
  const shown = l.nodes.find((n) => n.key === hl)
  const ended = backward ? t('entered here') : t('left here')
  const describe = (n: PlacedNode) =>
    t('{step} · {page}: {visits} visits, {dropOff} {ended} ({rate}).', {
      step: stepLabel(n.step),
      page: pageLabel(n),
      visits: formatCount(n.visits),
      dropOff: formatCount(n.dropOff),
      ended,
      rate: formatPercent(n.visits ? n.dropOff / n.visits : 0),
    })
  const on = (x: PlacedLink) => hl !== undefined && (x.from === hl || x.to === hl)

  // One tab stop for the chart; arrows move within a step (up, down) and across steps (left, right).
  const refs = useRef(new Map<string, SVGGElement>())
  const [active, setActive] = useState<string>()
  const tabStop = l.nodes.some((n) => n.key === active) ? active : l.nodes[0]?.key
  const columns = [...new Set(l.nodes.map((n) => n.x))]
    .sort((a, b) => a - b)
    .map((x) => l.nodes.filter((n) => n.x === x).sort((a, b) => a.y - b.y))
  function onKey(e: React.KeyboardEvent, n: PlacedNode) {
    const c = columns.findIndex((col) => col.includes(n))
    const row = columns[c]?.indexOf(n) ?? 0
    const move: Record<string, [number, number]> = {
      ArrowUp: [c, row - 1],
      ArrowDown: [c, row + 1],
      ArrowLeft: [c - 1, row],
      ArrowRight: [c + 1, row],
    }
    const to = move[e.key]
    if (!to) return
    e.preventDefault()
    const col = columns[to[0]]
    const next = col?.[Math.max(0, Math.min(to[1], col.length - 1))]
    if (next) refs.current.get(next.key)?.focus()
  }
  return (
    <figure className="flex flex-col gap-2">
      <div ref={box} className="overflow-x-auto">
        {/* biome-ignore lint/a11y/useSemanticElements: an SVG group; <fieldset> cannot wrap svg content. */}
        <svg
          width={l.width}
          height={l.height + 8}
          viewBox={`0 0 ${l.width} ${l.height + 8}`}
          className="block overflow-visible"
          role="group"
          aria-label={t('Paths chart; the table view lists every page per step')}
          onMouseLeave={() => setHl(undefined)}
        >
          {steps.map((s, i) => (
            <g key={s.step}>
              <text x={l.cols[i]} y={14} className="fill-fg text-caption font-medium">
                {stepLabel(s.step)}
              </text>
              <text x={l.cols[i]} y={30} className="fill-fg-muted text-caption tabular-nums">
                {t('{visits} · {rate} {ended}', {
                  visits: formatCount(s.visits),
                  rate: formatPercent(s.visits ? s.drop_off / s.visits : 0),
                  ended,
                })}
              </text>
            </g>
          ))}
          <g>
            {l.links.map((x) => (
              <path
                key={x.key}
                d={x.d}
                className="forced-colors:fill-[CanvasText]"
                style={{
                  fill: on(x) ? 'var(--series-1)' : 'var(--fg-subtle)',
                  fillOpacity: on(x) ? 0.45 : hl ? 0.08 : 0.2,
                }}
              />
            ))}
          </g>
          {l.nodes.map((n) => {
            const ty = n.y + Math.max(0, (n.h - 28) / 2)
            return (
              // biome-ignore lint/a11y/noInteractiveElementToNoninteractiveRole: a figure to read, focusable for its ribbons.
              <g
                key={n.key}
                ref={(el) => {
                  if (el) refs.current.set(n.key, el)
                  else refs.current.delete(n.key)
                }}
                role="img"
                tabIndex={n.key === tabStop ? 0 : -1}
                aria-label={describe(n)}
                onKeyDown={(e) => onKey(e, n)}
                onMouseEnter={() => setHl(n.key)}
                onFocus={() => {
                  setActive(n.key)
                  setHl(n.key)
                }}
                onBlur={() => setHl(undefined)}
                className="cursor-default outline-none [&:focus-visible>rect]:stroke-(--focus-ring) [&:focus-visible>rect]:[stroke-width:3]"
              >
                <rect
                  x={n.x}
                  y={n.y}
                  width={NODE_W}
                  height={n.h}
                  rx={1}
                  className="forced-colors:fill-[CanvasText]"
                  style={{
                    fill:
                      hl === n.key
                        ? 'var(--series-1)'
                        : n.other
                          ? 'var(--fg-subtle)'
                          : 'var(--fg-muted)',
                  }}
                />
                {/* Labels sit on the ribbons; a halo in the card colour keeps them legible. */}
                <text
                  x={n.x + NODE_W + 6}
                  y={ty + 12}
                  className="fill-fg text-caption"
                  style={{ paintOrder: 'stroke', stroke: 'var(--card)', strokeWidth: 3 }}
                >
                  <title>{pageLabel(n)}</title>
                  {middleTruncate(pageLabel(n), 24)}
                </text>
                <text
                  x={n.x + NODE_W + 6}
                  y={ty + 26}
                  className="fill-fg-muted text-caption tabular-nums"
                  style={{ paintOrder: 'stroke', stroke: 'var(--card)', strokeWidth: 3 }}
                >
                  {formatCount(n.visits)}
                </text>
              </g>
            )
          })}
        </svg>
      </div>
      <p aria-live="polite" className="min-h-6 text-callout text-fg-muted">
        {shown ? describe(shown) : t('Hover or focus a page to highlight its paths.')}
      </p>
    </figure>
  )
}
