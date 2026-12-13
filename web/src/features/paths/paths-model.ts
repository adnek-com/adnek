import { ribbonPath } from '@/features/transitions/transitions-model'
import type { paths } from '@/lib/api/schema.gen'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
type Op = paths['/api/v1/sites/{id}/paths']['post']
export type PathsQuery = Json<Op['requestBody']>
export type Paths = Json<Op['responses']['200']>
export type PathStep = Paths['steps'][number]

/** Steps the page offers (the API takes 2–10). */
export const STEP_OPTIONS = [2, 3, 4, 5, 6, 7, 8, 10]
export const DEFAULT_STEPS = 5

/** Sankey geometry, px. */
export const NODE_W = 8
const GAP = 12
/** Vertical room per node at least, so two label lines never collide. */
const MIN_SLOT = 34
/** Height that step 1 (all paths) fills; later steps are shorter by their drop-off. */
const SCALE_H = 280
/** Column header (step name and figures). */
export const HEAD_H = 40
/** Room for the labels right of the last column, and the narrowest column distance. */
const LABEL_W = 160
const COL_MIN = 176

export interface PlacedNode {
  key: string
  step: number
  page: string
  other: boolean
  visits: number
  dropOff: number
  x: number
  y: number
  h: number
}

export interface PlacedLink {
  key: string
  from: string
  to: string
  visits: number
  d: string
}

export interface PathsLayout {
  width: number
  height: number
  /** x of each step's column, step 1 first. */
  cols: number[]
  nodes: PlacedNode[]
  links: PlacedLink[]
}

export const nodeKey = (step: number, page: string, other?: boolean) =>
  `${step}:${other ? '\u0000' : page}`

/**
 * Places the steps as Sankey columns in a box at least `width` wide (wider with many steps; the
 * card scrolls). Forward paths run left to right; backward ones (end page) right to left, so the
 * end page sits on the right. Node height and ribbon thickness follow visits on one scale (step 1
 * fills SCALE_H); the part of a node no ribbon leaves is its drop-off. Ribbons stack at each node in
 * the order of the node they connect to, which keeps crossings low.
 */
export function layoutPaths(steps: PathStep[], backward: boolean, width: number): PathsLayout {
  const n = steps.length
  const w = Math.max(width, (n - 1) * COL_MIN + NODE_W + LABEL_W)
  const span = n > 1 ? (w - NODE_W - LABEL_W) / (n - 1) : 0
  const colOf = (i: number) => (backward ? n - 1 - i : i)
  const cols = steps.map((_, i) => Math.round(colOf(i) * span))
  const k = SCALE_H / Math.max(1, steps[0]?.visits ?? 1)
  const nodes: PlacedNode[] = []
  const at = new Map<string, PlacedNode & { index: number }>()
  let height = HEAD_H
  steps.forEach((s, i) => {
    let y = HEAD_H
    s.nodes.forEach((nd, index) => {
      const h = Math.max(2, nd.visits * k)
      const p = {
        key: nodeKey(s.step, nd.page, nd.other),
        step: s.step,
        page: nd.page,
        other: Boolean(nd.other),
        visits: nd.visits,
        dropOff: nd.drop_off,
        x: cols[i] as number,
        y,
        h,
      }
      nodes.push(p)
      at.set(p.key, { ...p, index })
      y += Math.max(h, MIN_SLOT) + GAP
    })
    height = Math.max(height, y - GAP)
  })
  const links: PlacedLink[] = []
  steps.forEach((s, i) => {
    const next = steps[i + 1]
    if (!next) return
    type End = PlacedNode & { index: number }
    const list: { visits: number; a: End; b: End; offA: number; offB: number }[] = []
    for (const l of s.links) {
      const a = at.get(nodeKey(s.step, l.from, l.from === ''))
      const b = at.get(nodeKey(next.step, l.to, l.to === ''))
      if (a && b) list.push({ visits: l.visits, a, b, offA: 0, offB: 0 })
    }
    // Offsets of each ribbon at its source (in target order) and at its target (in source order).
    const cursor = new Map<string, number>()
    for (const e of [...list].sort((p, q) => p.a.index - q.a.index || p.b.index - q.b.index)) {
      e.offA = cursor.get(e.a.key) ?? 0
      cursor.set(e.a.key, e.offA + e.visits * k)
    }
    cursor.clear()
    for (const e of [...list].sort((p, q) => p.b.index - q.b.index || p.a.index - q.a.index)) {
      e.offB = cursor.get(e.b.key) ?? 0
      cursor.set(e.b.key, e.offB + e.visits * k)
    }
    for (const { visits, a, b, offA, offB } of list) {
      const t = visits * k
      links.push({
        key: `${a.key}>${b.key}`,
        from: a.key,
        to: b.key,
        visits,
        d: backward
          ? ribbonPath(b.x + NODE_W, b.y + offB, t, a.x, a.y + offA, t)
          : ribbonPath(a.x + NODE_W, a.y + offA, t, b.x, b.y + offB, t),
      })
    }
  })
  return { width: w, height: Math.ceil(height), cols, nodes, links }
}

/** Table view: one row per node, step by step. */
export function pathRows(steps: PathStep[]) {
  return steps.flatMap((s) =>
    s.nodes.map((nd) => ({
      id: nodeKey(s.step, nd.page, nd.other),
      step: s.step,
      page: nd.page,
      other: Boolean(nd.other),
      visits: nd.visits,
      dropOff: nd.drop_off,
      rate: nd.visits > 0 ? nd.drop_off / nd.visits : 0,
    })),
  )
}
