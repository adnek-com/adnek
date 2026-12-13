import { dimensionValueLabel } from '@/lib/format'
import { t } from '@/lib/i18n'
/**
 * Site network layout. Pure functions: the map places the org's sites on
 * a circle (largest first, from 12 o'clock), sizes them by visits and keeps only the strongest edges,
 * so it never turns into a hairball; the table keeps every edge.
 */

export interface NetNode {
  site_id: number
  name: string
  domain: string
  visits: number
  conversions: number
}

export interface NetEdge {
  from: number
  to: number
  visits: number
  conversions: number
  outlinks: number
  click_through_rate?: number | null
}

/** Edges drawn on the map at most; the rest is in the table. */
export const MAX_MAP_EDGES = 12
/** Sites placed on the map at most; the rest folds into 'Other websites'. */
export const MAX_MAP_NODES = 10
/** An edge below this share of the strongest one is left off the map. */
export const EDGE_THRESHOLD = 0.02

/** An edge's weight on the map: arrivals plus outlink clicks. */
export const weight = (e: NetEdge) => e.visits + e.outlinks

export interface PlacedNode extends NetNode {
  x: number
  y: number
  r: number
}

export interface PlacedEdge extends NetEdge {
  path: string
  width: number
  /** Where the arrow head sits (the edge's end, on the target's rim). */
  tip: { x: number; y: number; angle: number }
}

/**
 * Places nodes on a circle in a w × h box and draws the strongest edges as arcs. Two directions of
 * one pair bend to opposite sides (the arc always bends to the right of its direction), so A→B and
 * B→A never overlap.
 */
export function layoutNetwork(
  nodes: NetNode[],
  edges: NetEdge[],
  w: number,
  h: number,
): { nodes: PlacedNode[]; edges: PlacedEdge[]; hidden: number } {
  const real = nodes.filter((n) => n.site_id !== 0).sort((a, b) => b.visits - a.visits)
  const kept = real.slice(0, MAX_MAP_NODES)
  const folded = new Set(real.slice(MAX_MAP_NODES).map((n) => n.site_id))
  const other = nodes.find((n) => n.site_id === 0)
  const list: NetNode[] = [...kept]
  if (other || folded.size > 0)
    list.push({ site_id: 0, name: t('Other websites'), domain: '', visits: 0, conversions: 0 })
  const max = Math.max(1, ...list.map((n) => n.visits))
  const cx = w / 2
  const cy = h / 2
  // An ellipse that uses the card's width; room for two label lines above and below.
  const rx = Math.max(80, w / 2 - 110)
  const grow = Math.min(18, w / 28) // narrow cards get smaller nodes
  const ry = Math.max(40, h / 2 - 56)
  const placed: PlacedNode[] = list.map((n, i) => {
    const a = -Math.PI / 2 + (2 * Math.PI * i) / list.length
    const solo = list.length === 1
    return {
      ...n,
      x: solo ? cx : cx + rx * Math.cos(a),
      y: solo ? cy : cy + ry * Math.sin(a),
      // Area follows visits; 'Other websites' is a small neutral dot.
      r: n.site_id === 0 ? 5 : 6 + grow * Math.sqrt(n.visits / max),
    }
  })
  const at = new Map(placed.map((p) => [p.site_id, p]))
  // Folded sites count as 'Other websites'; merge their edges.
  const merged = new Map<string, NetEdge>()
  for (const e of edges) {
    const from = folded.has(e.from) ? 0 : e.from
    const to = folded.has(e.to) ? 0 : e.to
    if (from === to) continue
    const k = `${from}>${to}`
    const m = merged.get(k)
    merged.set(
      k,
      m
        ? {
            ...m,
            visits: m.visits + e.visits,
            conversions: m.conversions + e.conversions,
            outlinks: m.outlinks + e.outlinks,
            click_through_rate: null,
          }
        : { ...e, from, to },
    )
  }
  const sorted = [...merged.values()]
    .filter((e) => weight(e) > 0)
    .sort((a, b) => weight(b) - weight(a))
  const top = weight(sorted[0] ?? { visits: 0, outlinks: 0, from: 0, to: 0, conversions: 0 })
  const shown = sorted
    .filter((e) => weight(e) >= top * EDGE_THRESHOLD)
    .slice(0, MAX_MAP_EDGES)
    .filter((e) => at.has(e.from) && at.has(e.to))
  const placedEdges = shown.map((e) => {
    const a = at.get(e.from) as PlacedNode
    const b = at.get(e.to) as PlacedNode
    const dx = b.x - a.x
    const dy = b.y - a.y
    const len = Math.hypot(dx, dy) || 1
    // Control point: off the midpoint, to the right of the direction of travel.
    const bend = 0.18 * len
    const qx = (a.x + b.x) / 2 - (dy / len) * bend
    const qy = (a.y + b.y) / 2 + (dx / len) * bend
    // End on the target's rim (+3 px for the arrow head), along the curve's final tangent.
    const tx = b.x - qx
    const ty = b.y - qy
    const tl = Math.hypot(tx, ty) || 1
    const ex = b.x - (tx / tl) * (b.r + 3)
    const ey = b.y - (ty / tl) * (b.r + 3)
    const sx = a.x + ((qx - a.x) / (Math.hypot(qx - a.x, qy - a.y) || 1)) * a.r
    const sy = a.y + ((qy - a.y) / (Math.hypot(qx - a.x, qy - a.y) || 1)) * a.r
    const r1 = (n: number) => Math.round(n * 10) / 10
    return {
      ...e,
      path: `M${r1(sx)},${r1(sy)} Q${r1(qx)},${r1(qy)} ${r1(ex)},${r1(ey)}`,
      width: 1 + 5 * Math.sqrt(weight(e) / Math.max(1, top)),
      tip: { x: r1(ex), y: r1(ey), angle: (Math.atan2(ty, tx) * 180) / Math.PI },
    }
  })
  return { nodes: placed, edges: placedEdges, hidden: merged.size - placedEdges.length }
}

export interface SankeyRow {
  id: string
  label: string
  visits: number
  /** Own site (or 'Other websites') vs an external source. */
  own: boolean
}

/**
 * Sources of one site's visits: its channels with own_websites replaced by the sites it came from
 * (largest first, own sites before external sources). Channels below 1 % fold into "Other sources".
 */
export function sankeyRows(
  channels: { channel: string; visits: number }[],
  inbound: { label: string; id: string; visits: number }[],
): SankeyRow[] {
  const total = channels.reduce((s, c) => s + c.visits, 0)
  const own: SankeyRow[] = inbound
    .filter((i) => i.visits > 0)
    .sort((a, b) => b.visits - a.visits)
    .map((i) => ({ id: `site-${i.id}`, label: i.label, visits: i.visits, own: true }))
  const ext: SankeyRow[] = []
  let rest = 0
  for (const c of channels) {
    if (c.channel === 'own_websites' || c.visits <= 0) continue
    if (total > 0 && c.visits / total < 0.01) rest += c.visits
    else
      ext.push({
        id: `ch-${c.channel}`,
        // UX-14: channels as the Sources report and the ledger name them.
        label: dimensionValueLabel('channel', c.channel),
        visits: c.visits,
        own: false,
      })
  }
  ext.sort((a, b) => b.visits - a.visits)
  if (rest > 0) ext.push({ id: 'ch-other', label: t('Other sources'), visits: rest, own: false })
  return [...own, ...ext]
}
